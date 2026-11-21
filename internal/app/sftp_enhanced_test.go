package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"

	"mygoterm/internal/store"
)

type pipeSFTPRWC struct {
	io.Reader
	io.WriteCloser
}

func (p pipeSFTPRWC) Close() error { return p.WriteCloser.Close() }

func attachInMemorySFTP(t *testing.T, a *app, remoteRoot string) {
	t.Helper()
	a.sftpRunFn = func(ctx context.Context, work func(*sftp.Client) error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		srv, err := sftp.NewServer(pipeSFTPRWC{c2sR, s2cW}, sftp.WithServerWorkingDirectory(remoteRoot))
		if err != nil {
			return err
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = srv.Serve()
			_ = srv.Close()
		}()
		client, err := sftp.NewClientPipe(s2cR, c2sW)
		if err != nil {
			_ = c2sW.Close()
			_ = s2cW.Close()
			<-done
			return err
		}
		err = work(client)
		_ = client.Close()
		_ = c2sW.Close()
		_ = s2cW.Close()
		<-done
		return err
	}
}

func TestSFTPEnhancedManagementAndBatchTransfers(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()

	// Seed local folder tree + hidden file.
	if err := os.MkdirAll(filepath.Join(localDir, "bundle", "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "bundle", "a.txt"), []byte("alpha"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "bundle", "sub", "b.txt"), []byte("beta"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, ".env"), []byte("SECRET=1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Seed remote file.
	if err := os.WriteFile(filepath.Join(remoteDir, "server.conf"), []byte("listen 80;\n"), 0644); err != nil {
		t.Fatal(err)
	}

	a, tt := newTestApp(t)
	posted := make(chan func(), 64)
	a.postFn = func(fn func()) { posted <- fn }
	attachInMemorySFTP(t, a, remoteDir)

	tb := a.newTab()
	tb.host = store.Host{Label: "prod-web", Address: "10.0.0.10"}
	tb.state = tabConnected
	tt.Frame()

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q failed: %v (texts: %q)", label, err, tt.Texts())
		}
	}
	waitIdle := func() {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for tb.files == nil || tb.files.cancel != nil {
			select {
			case fn := <-posted:
				fn()
				tt.Frame()
			case <-deadline.C:
				t.Fatalf("SFTP job timed out (err=%q status=%q)", tb.files.err, tb.files.status)
			}
		}
		tt.Frame()
	}

	// Open SFTP view and navigate local pane to localDir.
	click("SFTP")
	waitIdle()
	a.listFiles(tb, localDir, remoteDir)
	waitIdle()

	// Hidden files are visible by default, and toggle hides/shows .env.
	if !tt.HasText(".env") {
		t.Fatalf("expected hidden file .env visible by default: %q", tt.Texts())
	}
	click("Local Hide hidden files")
	if tt.HasText(".env") {
		t.Fatalf("expected .env hidden after toggling hidden files")
	}
	click("Local Show hidden files")
	if !tt.HasText(".env") {
		t.Fatalf("expected .env shown again")
	}

	// Filter remote pane.
	tb.files.remote.filter = "server"
	tt.Frame()
	if !tt.HasText("server.conf") {
		t.Fatalf("expected server.conf when filtering")
	}
	tb.files.remote.filter = "does-not-exist"
	tt.Frame()
	if !tt.HasText("No files match your filter.") {
		t.Fatalf("expected no filter match text: %q", tt.Texts())
	}
	tb.files.remote.filter = ""
	tt.Frame()

	// Create new remote folder.
	click("New Remote folder")
	tb.files.dialog.name = "releases"
	tt.Frame()
	click("Create")
	waitIdle()
	if info, err := os.Stat(filepath.Join(remoteDir, "releases")); err != nil || !info.IsDir() {
		t.Fatalf("expected remote folder releases created: %v", err)
	}

	// Create new remote file with auto-open in editor.
	click("New Remote file")
	tb.files.dialog.name = "hello.txt"
	tt.Frame()
	click("Create")
	waitIdle()
	if tb.files.edit == nil || !strings.HasSuffix(tb.files.edit.path, "hello.txt") {
		t.Fatalf("expected new remote file to open in editor, got %+v (err=%q)", tb.files.edit, tb.files.err)
	}
	click("Close editor")
	tt.Frame()

	// Rename remote file hello.txt -> notes.txt.
	click("Remote hello.txt")
	click("Remote Rename")
	tb.files.dialog.name = "notes.txt"
	tt.Frame()
	click("Rename")
	waitIdle()
	if _, err := os.Stat(filepath.Join(remoteDir, "notes.txt")); err != nil {
		t.Fatalf("expected notes.txt after rename: %v", err)
	}

	// Chmod remote file notes.txt -> 0755 via preset button.
	click("Remote notes.txt")
	click("Remote Permissions")
	click("0755")
	click("Apply permissions")
	waitIdle()
	if info, err := os.Stat(filepath.Join(remoteDir, "notes.txt")); err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("expected 0755 on notes.txt, got %v %v", info.Mode().Perm(), err)
	}

	// Multi-select local folder "bundle/" and upload recursively!
	click("Local Select")
	click("Local bundle/")
	if tb.files.local.checkedCount() != 1 {
		t.Fatalf("expected 1 checked local item, got %d", tb.files.local.checkedCount())
	}
	click("Upload →")
	waitIdle()
	if data, err := os.ReadFile(filepath.Join(remoteDir, "bundle", "sub", "b.txt")); err != nil || string(data) != "beta" {
		t.Fatalf("recursive folder upload failed: %q %v", data, err)
	}

	// Download remote folder "bundle/" into a clean local directory!
	downloadDir := t.TempDir()
	a.listFiles(tb, downloadDir, remoteDir)
	waitIdle()
	click("Remote Select")
	click("Remote bundle/")
	click("← Download")
	waitIdle()
	if data, err := os.ReadFile(filepath.Join(downloadDir, "bundle", "sub", "b.txt")); err != nil || string(data) != "beta" {
		t.Fatalf("recursive folder download failed: %q %v", data, err)
	}

	// Batch delete remote "bundle/" and "notes.txt" in multi-select mode.
	click("Remote notes.txt")
	click("Remote Delete")
	if !tt.HasText("Delete 2 items?") {
		t.Fatalf("expected batch delete confirmation for 2 items: %q", tt.Texts())
	}
	click("Delete permanently")
	waitIdle()
	if _, err := os.Stat(filepath.Join(remoteDir, "bundle")); !os.IsNotExist(err) {
		t.Fatalf("expected remote bundle deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected remote notes.txt deleted, err=%v", err)
	}

	// Verify Chinese SFTP rendering cleanly switches labels.
	tt.SetLocale("zh-Hans")
	a.locale = "zh-Hans"
	tt.Frame()
	for _, want := range []string{"本地", "远端", "上传 →", "← 下载", "编辑远端文件", "名称", "大小", "权限", "修改时间"} {
		if !tt.HasText(want) {
			t.Fatalf("Chinese SFTP view missing %q in %q", want, tt.Texts())
		}
	}

	// Render Chinese chmod modal and ensure no panic / clean UI.
	tb.files.remote.selecting = false
	clear(tb.files.remote.checked)
	tt.Frame()
	click("远端 server.conf")
	click("远端 权限")
	for _, want := range []string{"修改权限 · server.conf", "八进制权限", "所有者", "用户组", "其他用户", "应用权限"} {
		if !tt.HasText(want) {
			t.Fatalf("Chinese Chmod modal missing %q in %q", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
}

func TestSFTPBatchConflictAndChmodCheckboxes(t *testing.T) {
	remoteDir := t.TempDir()
	localDir := t.TempDir()

	// Create 2 files in both local and remote to trigger multi-file conflict resolution.
	for _, name := range []string{"one.txt", "two.txt"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("new-"+name), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remoteDir, name), []byte("old-"+name), 0644); err != nil {
			t.Fatal(err)
		}
	}

	a, tt := newTestApp(t)
	posted := make(chan func(), 64)
	a.postFn = func(fn func()) { posted <- fn }
	attachInMemorySFTP(t, a, remoteDir)

	tb := a.newTab()
	tb.host = store.Host{Label: "app-01", Address: "10.0.0.20"}
	tb.state = tabConnected
	tt.Frame()

	waitIdle := func() {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for tb.files == nil || tb.files.cancel != nil {
			select {
			case fn := <-posted:
				fn()
				tt.Frame()
			case <-deadline.C:
				t.Fatalf("SFTP job timed out (err=%q)", tb.files.err)
			}
		}
		tt.Frame()
	}

	if err := tt.Click("SFTP"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	a.listFiles(tb, localDir, remoteDir)
	waitIdle()

	// Select both local files and upload -> triggers conflict banner with "Skip all" & "Replace all".
	if err := tt.Click("Local Select"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Local one.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Local two.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Upload →"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	if !tb.files.conflict || !tt.HasText("Skip all") || !tt.HasText("Replace all") {
		t.Fatalf("expected multi-file conflict banner, conflict=%v texts=%q", tb.files.conflict, tt.Texts())
	}
	if err := tt.Click("Skip all"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	for _, name := range []string{"one.txt", "two.txt"} {
		got, err := os.ReadFile(filepath.Join(remoteDir, name))
		if err != nil || string(got) != "old-"+name {
			t.Fatalf("Skip all modified %s: %q %v", name, got, err)
		}
	}

	// Upload both again and click "Replace all".
	if err := tt.Click("Upload →"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	if err := tt.Click("Replace all"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	for _, name := range []string{"one.txt", "two.txt"} {
		got, err := os.ReadFile(filepath.Join(remoteDir, name))
		if err != nil || string(got) != "new-"+name {
			t.Fatalf("Replace all did not update %s: %q %v", name, got, err)
		}
	}

	// Verify chmod octal <-> checkbox sync.
	a.openChmodDialog(tb, true, fileEntry{name: "one.txt", mode: 0o644})
	tt.Frame()
	if tb.files.dialog.octal != "0644" {
		t.Fatalf("expected initial octal 0644, got %q", tb.files.dialog.octal)
	}
	// Clicking Owner's "Execute" (first Execute checkbox) flips 0644 -> 0744.
	if err := tt.Click("Execute"); err != nil {
		t.Fatal(err)
	}
	if tb.files.dialog.octal != "0744" {
		t.Fatalf("expected octal 0744 after toggling Owner Execute, got %q", tb.files.dialog.octal)
	}
	if err := tt.Click("Apply permissions"); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	info, err := os.Stat(filepath.Join(remoteDir, "one.txt"))
	if err != nil || info.Mode().Perm() != 0o744 {
		t.Fatalf("expected mode 0744 applied, got %v %v", info.Mode().Perm(), err)
	}
}

