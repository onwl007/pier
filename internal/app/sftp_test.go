package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

func TestFilesAndEditor(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(remote, "release"), 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(local, "config.toml")
	if err := os.WriteFile(src, []byte("initial\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			ch, requests, err := nc.Accept()
			if err != nil {
				return
			}
			go func() {
				defer ch.Close()
				for req := range requests {
					if req.Type == "subsystem" {
						var arg struct{ Name string }
						if ssh.Unmarshal(req.Payload, &arg) != nil || arg.Name != "sftp" {
							req.Reply(false, nil)
							continue
						}
						server, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(remote))
						req.Reply(err == nil, nil)
						if err == nil {
							server.Serve()
							server.Close()
						}
						return
					}
					req.Reply(true, nil)
				}
			}()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", "")
	known := filepath.Join(t.TempDir(), "known_hosts")
	old := sshx.KnownHostsPath
	sshx.KnownHostsPath = func() string { return known }
	defer func() { sshx.KnownHostsPath = old }()
	session, err := sshx.Connect(t.Context(), sshx.Target{Address: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, ConfirmHostKey: func(context.Context, sshx.HostKey) bool { return true }}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	a, tt := newTestApp(t)
	posted := make(chan func(), 64)
	a.postFn = func(f func()) { posted <- f }
	tab := a.newTab()
	tab.host = store.Host{Address: "localhost"}
	a.attach(tab, session)
	defer tab.close()
	tt.Frame()
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(check func() bool) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for !check() {
			select {
			case fn := <-posted:
				fn()
				tt.Frame()
			case <-timer.C:
				t.Fatalf("file operation timed out, %q", tt.Texts())
			}
		}
	}
	idle := func() { t.Helper(); wait(func() bool { return tab.files != nil && tab.files.cancel == nil }) }
	click("SFTP")
	idle()
	click("Local directory")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(local)
	tt.Key(0, ui.KeyEnter)
	idle()
	click("Remote release/")
	idle()
	click("Local config.toml")
	click("Upload →")
	idle()
	dest := filepath.Join(remote, "release", "config.toml")
	checkFile := func(file, want string) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatalf("%s: %q %v", file, data, err)
		}
	}
	checkFile(dest, "initial\r\n")
	click("Remote config.toml")
	click("Edit remote file")
	idle()
	if tab.files.edit == nil {
		t.Fatal(tab.files.err)
	}
	tab.files.edit.state.Buffer.Set("changed\r\n")
	tt.Frame()
	click("Save file")
	idle()
	checkFile(dest, "changed\r\n")
	tab.files.edit.state.Buffer.Set("stale")
	os.WriteFile(dest, []byte("external"), 0600)
	tt.Frame()
	click("Save file")
	idle()
	checkFile(dest, "external")
	if !strings.Contains(tab.files.err, "changed") {
		t.Fatal(tab.files.err)
	}
	click("Close editor")
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "editor.png"))
	}
	click("Discard")
	click("← Download")
	idle()
	if !tab.files.conflict {
		t.Fatal("existing local file was not protected")
	}
	click("Replace")
	idle()
	checkFile(src, "external")
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "sftp.png"))
	}
	click("Terminal")
	clip := filepath.Join(local, "from-paste.txt")
	os.WriteFile(clip, []byte("clipboard"), 0600)
	data, err := transfer.FileData(clip)
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(data)
	tt.Key(ui.Cmd, ui.KeyV)
	wait(func() bool { return tab.files.visible && tab.files.cancel == nil })
	checkFile(filepath.Join(remote, "release", "from-paste.txt"), "clipboard")
	drag := filepath.Join(local, "from-drop.txt")
	if err := os.WriteFile(drag, []byte("drop"), 0600); err != nil {
		t.Fatal(err)
	}
	rect, ok := tt.Find("Remote from-paste.txt")
	if !ok || !tt.DropFiles(rect.X+2, rect.Y+2, drag) {
		t.Fatal("remote pane rejected file drop")
	}
	idle()
	checkFile(filepath.Join(remote, "release", "from-drop.txt"), "drop")
}
