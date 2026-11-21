//go:build e2e

package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"golang.org/x/crypto/ssh"
	"mygoterm/internal/sshx"
)

// Exercise real full-screen programs through the same SSH and Ghostty
// connection as the desktop client. Run on macOS with go test -tags e2e.
func TestRemoteInteractivePrograms(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("MYGOTERM_KNOWN_HOSTS", filepath.Join(home, "known_hosts"))
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) == "test" {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	cfg.AddHostKey(hostKey(""))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	disconnected := make(chan struct{})
	go func() {
		defer close(disconnected)
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			serve(conn, cfg, "/bin/sh")
		}
	}()
	sess, err := sshx.Connect(t.Context(), sshx.Target{Address: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Username: "tester", Password: "test"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	term, err := terminal.New(terminal.Options{Conn: sess})
	if err != nil {
		sess.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	waitText := func(want string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(term.Text(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("terminal did not display %q", want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	term.Resize(104, 32)
	term.Send([]byte("stty -echo; printf 'size='; stty size\r"))
	waitText("size=32 104")
	term.Send([]byte("LC_ALL=C /usr/bin/top -s 1; echo top-exited\r"))
	waitText("Processes:")
	term.Send([]byte("q"))
	waitText("top-exited")
	term.Send([]byte("/usr/bin/vim -Nu NONE -i NONE -n acceptance.txt; printf 'saved='; cat acceptance.txt\r"))
	waitText("acceptance.txt")
	term.Send([]byte("iMyGoTerm PTY test"))
	waitText("MyGoTerm PTY test")
	term.Send([]byte("\x1b:wq\r"))
	waitText("saved=MyGoTerm PTY test")
	term.Close()
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("SSH connection stayed open after closing the terminal")
	}
}
