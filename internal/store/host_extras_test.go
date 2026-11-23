package store

import (
	"path/filepath"
	"testing"
)

func TestHostExtrasPersistenceBackupAndSync(t *testing.T) {
	ctx := t.Context()
	s1, err := OpenAt(ctx, filepath.Join(t.TempDir(), "s1.db"), &MemorySecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	saved, err := s1.Save(ctx, Host{
		Label:          "prod-app",
		Address:        "10.0.10.5",
		Port:           2222,
		Username:       "deploy",
		Notes:          "Primary API node.\nRestart with systemctl reload app.",
		StartupCommand: "cd /srv/app && tmux attach || tmux",
		Env:            "APP_ENV=production\nLANG=en_US.UTF-8",
	})
	if err != nil {
		t.Fatal(err)
	}

	hosts, err := s1.Hosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d", len(hosts))
	}
	got := hosts[0]
	if got.Notes != saved.Notes || got.StartupCommand != saved.StartupCommand || got.Env != saved.Env {
		t.Fatalf("saved fields mismatch: got %+v", got)
	}

	// Verify round-trip through encrypted backup.
	backupFile := filepath.Join(t.TempDir(), "vault.pierbackup")
	if err := s1.ExportBackup(ctx, backupFile, "backup-secret"); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenAt(ctx, filepath.Join(t.TempDir(), "s2.db"), &MemorySecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.ImportBackup(ctx, backupFile, "backup-secret"); err != nil {
		t.Fatal(err)
	}
	restored, err := s2.Hosts(ctx)
	if err != nil || len(restored) != 1 {
		t.Fatalf("backup restore failed: %v %+v", err, restored)
	}
	if restored[0].Notes != saved.Notes || restored[0].StartupCommand != saved.StartupCommand || restored[0].Env != saved.Env {
		t.Fatalf("backup lost host extras: %+v", restored[0])
	}

	// Verify round-trip through encrypted folder sync.
	syncDir := t.TempDir()
	if _, err := s1.SyncFolder(ctx, syncDir, "sync-secret"); err != nil {
		t.Fatal(err)
	}
	s3, err := OpenAt(ctx, filepath.Join(t.TempDir(), "s3.db"), &MemorySecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	if n, err := s3.SyncFolder(ctx, syncDir, "sync-secret"); err != nil || n == 0 {
		t.Fatalf("sync folder failed: n=%d err=%v", n, err)
	}
	synced, err := s3.Hosts(ctx)
	if err != nil || len(synced) != 1 {
		t.Fatalf("synced hosts failed: %v %+v", err, synced)
	}
	if synced[0].Notes != saved.Notes || synced[0].StartupCommand != saved.StartupCommand || synced[0].Env != saved.Env {
		t.Fatalf("sync lost host extras: %+v", synced[0])
	}
}
