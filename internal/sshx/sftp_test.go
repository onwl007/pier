package sshx

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

func TestSFTPTransfers(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	session, err := Connect(t.Context(), Target{Address: srv.addr, Port: srv.port, Password: "pw"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	dst := filepath.Join(dir, "download")
	data := bytes.Repeat([]byte("SFTP payload\n"), 45000)
	if err := os.WriteFile(src, data, 0640); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(srv.testHome, "uploaded")
	run := func(ctx context.Context, fn func(*sftp.Client) error) error { return session.WithSFTP(ctx, fn) }
	err = run(t.Context(), func(c *sftp.Client) error {
		var last, total int64
		if err := UploadFile(t.Context(), c, src, remote, false, func(n, size int64) { last, total = n, size }); err != nil {
			return err
		}
		if last != int64(len(data)) || total != last {
			t.Fatal("incorrect progress", last, total)
		}
		if err := UploadFile(t.Context(), c, src, remote, false, nil); !errors.Is(err, fs.ErrExist) {
			t.Fatal("overwrote remote file", err)
		}
		if err := DownloadFile(t.Context(), c, remote, dst, false, nil); err != nil {
			return err
		}
		if err := DownloadFile(t.Context(), c, remote, dst, false, nil); !errors.Is(err, fs.ErrExist) {
			t.Fatal("overwrote local file", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("round trip failed", err)
	}
	for _, upload := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		progress := func(n, total int64) { cancel() }
		err := run(ctx, func(c *sftp.Client) error {
			if upload {
				return UploadFile(ctx, c, src, remote, true, progress)
			}
			return DownloadFile(ctx, c, remote, dst, true, progress)
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal("expected cancellation", err)
		}
	}
	for _, name := range []string{remote, dst} {
		got, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal("canceled transfer damaged destination", err)
		}
		tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(name), ".mygoterm-*.part"))
		if len(tmp) != 0 {
			t.Fatal("staging files remain", tmp)
		}
	}
	if err := os.WriteFile(src, []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), func(c *sftp.Client) error { return UploadFile(t.Context(), c, src, remote, true, nil) }); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(remote)
	if err != nil || info.Mode().Perm() != 0640 {
		t.Fatal("replace changed remote permissions", err)
	}
	if _, err := session.Write([]byte("shell-still-open\n")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, session, "shell-still-open")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	err = run(t.Context(), func(c *sftp.Client) error {
		return UploadFile(t.Context(), c, src, remote, true, func(done, total int64) { session.Close() })
	})
	if err == nil {
		t.Fatal("unexpected success after disconnect")
	}
	got, err = os.ReadFile(remote)
	if err != nil || string(got) != "updated" {
		t.Fatal("connection loss damaged the original file", err)
	}
}
