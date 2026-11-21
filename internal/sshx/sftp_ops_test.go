package sshx

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

type pipeRWC struct {
	io.Reader
	io.WriteCloser
}

func (p pipeRWC) Close() error {
	return p.WriteCloser.Close()
}

func newPipeSFTP(t *testing.T, root string) *sftp.Client {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv, err := sftp.NewServer(pipeRWC{c2sR, s2cW}, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve()
		_ = srv.Close()
	}()
	client, err := sftp.NewClientPipe(s2cR, c2sW)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = c2sW.Close()
		_ = s2cW.Close()
		<-done
	})
	return client
}

func TestSFTPOperationsAndRecursiveTransfers(t *testing.T) {
	ctx := t.Context()
	remote := t.TempDir()
	local := t.TempDir()
	c := newPipeSFTP(t, remote)

	// Create empty remote file & guard duplicate creation.
	newFile := path.Join(remote, "notes.txt")
	if err := CreateEmptyRemote(ctx, c, newFile); err != nil {
		t.Fatal(err)
	}
	if err := CreateEmptyRemote(ctx, c, newFile); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected ErrExist, got %v", err)
	}

	// Chmod remote file.
	if err := ChmodRemote(c, newFile, 0750); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(newFile)
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatalf("expected perm 0750, got %v %v", info.Mode().Perm(), err)
	}

	// Rename remote file & guard collision.
	renamed := path.Join(remote, "readme.md")
	if err := RenameRemote(c, newFile, renamed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(renamed); err != nil {
		t.Fatal(err)
	}
	other := path.Join(remote, "other.txt")
	if err := CreateEmptyRemote(ctx, c, other); err != nil {
		t.Fatal(err)
	}
	if err := RenameRemote(c, other, renamed); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected ErrExist on rename collision, got %v", err)
	}

	// Build local directory tree and plan + upload recursively.
	srcTree := filepath.Join(local, "deploy")
	if err := os.MkdirAll(filepath.Join(srcTree, "conf"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "run.sh"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "conf", "app.toml"), []byte("port = 8080\n"), 0644); err != nil {
		t.Fatal(err)
	}
	remoteTree := path.Join(remote, "deploy")
	upDirs, upFiles, err := PlanUpload(srcTree, remoteTree)
	if err != nil {
		t.Fatal(err)
	}
	if len(upDirs) != 2 || len(upFiles) != 2 {
		t.Fatalf("unexpected upload plan: dirs=%v files=%v", upDirs, upFiles)
	}
	for _, d := range upDirs {
		if err := c.MkdirAll(d); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range upFiles {
		if err := UploadFile(ctx, c, f.Source, f.Destination, false, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Plan + download recursively to a fresh local folder.
	dstTree := filepath.Join(local, "downloaded")
	downDirs, downFiles, err := PlanDownload(ctx, c, remoteTree, dstTree)
	if err != nil {
		t.Fatal(err)
	}
	if len(downDirs) != 2 || len(downFiles) != 2 {
		t.Fatalf("unexpected download plan: dirs=%v files=%v", downDirs, downFiles)
	}
	for _, d := range downDirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range downFiles {
		if err := DownloadFile(ctx, c, f.Source, f.Destination, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dstTree, "conf", "app.toml"))
	if err != nil || string(got) != "port = 8080\n" {
		t.Fatalf("unexpected downloaded file: %q %v", got, err)
	}

	// Recursive remote delete & root guard.
	if err := RemoveAllRemote(ctx, c, "/"); err == nil {
		t.Fatal("expected error removing root directory")
	}
	if err := RemoveAllRemote(ctx, c, remoteTree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(remoteTree); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected remote tree deleted, got %v", err)
	}
}
