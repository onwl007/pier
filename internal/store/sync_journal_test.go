package store

import (
	"bytes"

	"github.com/egoist/mygo/plugins/sqlite"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncJournalAndEncryptedFolder(t *testing.T) {
	ctx := t.Context()
	a, _ := backupStore(t)
	b, _ := backupStore(t)
	h, err := a.Save(ctx, Host{Address: "sync-private.example"})
	if err != nil {
		t.Fatal(err)
	}
	stamp := func(s *Store, kind, id string) recordStamp {
		t.Helper()
		rows, err := s.recordStamps(ctx)
		if err != nil {
			t.Fatal(err)
		}
		r, ok := rows[recordID{kind, id}]
		if !ok {
			t.Fatalf("no stamp for %s %s", kind, id)
		}
		return r
	}
	hostStamp := stamp(a, "host", h.ID)
	if err := a.SetSecret(h.ID, "private-example-secret", ""); err != nil {
		t.Fatal(err)
	}
	if stamp(a, "host", h.ID).compare(hostStamp) <= 0 {
		t.Fatal("password did not advance host version")
	}
	if err := a.RecordConnection(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	rule, err := a.SaveForward(ctx, ForwardRule{HostID: h.ID, Direction: "local", Listen: "127.0.0.1:0", Destination: "localhost:80"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{a, b} {
		if err := s.SaveSnippet(ctx, Snippet{"common", "List", "pwd"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SaveSnippet(ctx, Snippet{"common", "List", "ls"}); err != nil {
		t.Fatal(err)
	}
	first, err := a.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Device == second.Device {
		t.Fatal("independent databases have the same device ID")
	}
	for i := range first.Records {
		if first.Records[i].Kind == "snippet" {
			first.Records[i].UpdatedAt = 123
		}
	}
	second.Records[0].UpdatedAt = 123
	dir := t.TempDir()
	const password = "test sync password"
	for _, f := range []syncFile{first, second} {
		path := filepath.Join(dir, f.Device+syncExtension)
		if err := writeEncrypted(ctx, path, password, syncMagic, f); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || bytes.Contains(raw, []byte(h.Address)) || bytes.Contains(raw, []byte("private-example-secret")) {
			t.Fatal("plaintext in sync file", err)
		}
	}
	merged, err := readSyncFolder(ctx, dir, password)
	if err != nil {
		t.Fatal(err)
	}
	want := max(first.Device, second.Device)
	if r := merged[recordID{"snippet", "common"}]; r.Device != want || len(merged) != 4 {
		t.Fatalf("unexpected merge: %d records, winner %s", len(merged), r.Device)
	}
	reverse := map[recordID]syncRecord{}
	for _, f := range []syncFile{second, first, first} {
		if err := mergeSyncRecords(reverse, f.Records); err != nil {
			t.Fatal(err)
		}
	}
	for id, r := range merged {
		q := reverse[id]
		if r.recordStamp != q.recordStamp || !bytes.Equal(q.Value, r.Value) {
			t.Fatalf("order-dependent merge: %v", id)
		}
	}
	if err := a.Delete(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	tombstones, err := a.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeSyncRecords(merged, tombstones.Records); err != nil {
		t.Fatal(err)
	}
	if err := mergeSyncRecords(merged, first.Records); err != nil {
		t.Fatal(err)
	}
	for _, key := range []recordID{{"host", h.ID}, {"stats", h.ID}, {"forward", rule.ID}} {
		if !merged[key].Deleted || len(merged[key].Value) > 0 {
			t.Fatal("stale snapshot resurrected record", key)
		}
	}
	if _, err := readSyncFolder(ctx, dir, "incorrect"); err == nil {
		t.Fatal("accepted incorrect password")
	}
}

func TestSyncJournalReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	s, err := OpenAt(ctx, path, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.Save(ctx, Host{Address: "old.example"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenAt(ctx, path, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reopened, err := s.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Device != old.Device || reopened.Records[0].recordStamp != old.Records[0].recordStamp || reopened.Records[0].ID != h.ID {
		t.Fatal("device or version changed on reopen")
	}
}

func TestSyncJournalSeedsLegacyRows(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{schema, forwardsSchema, connectionStatsSchema,
		`INSERT INTO hosts(id,label,address,created_at,updated_at,deleted) VALUES('gone','','example',12,47,1),('live','','example',10,39,0)`,
		`INSERT INTO forwards VALUES('f','gone','local','localhost:0','localhost:80',0)`,
		`INSERT INTO connection_stats VALUES('gone',15,1)`,
	} {
		if _, err := db.Execute(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAt(ctx, path, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f, err := s.localSyncFile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	records := map[recordID]syncRecord{}
	if err := mergeSyncRecords(records, f.Records); err != nil {
		t.Fatal(err)
	}
	live := records[recordID{"host", "live"}]
	if live.UpdatedAt != 39 || live.Deleted || live.Device != f.Device {
		t.Fatal("lost legacy live version")
	}
	for _, key := range []recordID{{"host", "gone"}, {"forward", "f"}, {"stats", "gone"}} {
		if !records[key].Deleted {
			t.Fatalf("missing legacy deletion %v", key)
		}
	}
}

func TestSyncFolderRoundTrip(t *testing.T) {
	ctx := t.Context()
	a, _ := backupStore(t)
	b, _ := backupStore(t)
	dir := t.TempDir()
	syncNow := func(s *Store) int {
		t.Helper()
		n, err := s.SyncFolder(ctx, dir, "folder password")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	g, err := a.SaveGroup(ctx, Group{Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.SaveCredential(ctx, Credential{Name: "identity", Username: "operator"}, []byte("sample identity password"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Save(ctx, Host{Address: "private.example", GroupID: g.ID, Auth: AuthCredential, CredentialID: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSecret(h.ID, "sample host password", ""); err != nil {
		t.Fatal(err)
	}
	f, err := a.SaveForward(ctx, ForwardRule{HostID: h.ID, Direction: "local", Listen: "127.0.0.1:0", Destination: "localhost:80"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RecordConnection(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	n := Snippet{ID: "sample", Name: "Working dir", Body: "pwd"}
	if err := a.SaveSnippet(ctx, n); err != nil {
		t.Fatal(err)
	}
	if syncNow(a) != 0 || syncNow(b) != 6 || syncNow(a) != 0 {
		t.Fatal("unexpected initial changes")
	}
	hs, err := b.Hosts(ctx)
	if err != nil || len(hs) != 1 || hs[0].ConnectionCount != 1 || hs[0].CredentialID != c.ID || b.Secret(h.ID) != "sample host password" {
		t.Fatal("host not synchronized", err)
	}
	if _, err := b.SaveCredential(ctx, c, []byte("rotated identity")); err != nil {
		t.Fatal(err)
	}
	if err := b.SetSecret(h.ID, "rotated host", "sample host password"); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteSnippet(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	syncNow(b)
	syncNow(a)
	syncNow(b)
	_, password, _, err := a.CredentialLogin(ctx, c.ID)
	if err != nil || password != "rotated identity" || a.Secret(h.ID) != "rotated host" {
		t.Fatal("secret rotation lost", err)
	}
	if rows, e := b.Snippets(ctx); e != nil || len(rows) != 0 {
		t.Fatal("snippet resurrected", e)
	}
	if err := a.Delete(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	syncNow(a)
	syncNow(b)
	if rows, e := b.Hosts(ctx); e != nil || len(rows) != 0 || b.Secret(h.ID) != "" {
		t.Fatal("deleted host survived", e)
	}
	if rows, e := b.ForwardRules(ctx, f.HostID); e != nil || len(rows) != 0 {
		t.Fatal("deleted forward survived", e)
	}
	if syncNow(b) != 0 || syncNow(a) != 0 {
		t.Fatal("synchronized devices kept changing")
	}
}

func TestSyncRollbackPreservesKeychain(t *testing.T) {
	ctx := t.Context()
	a, _ := backupStore(t)
	b, secrets := backupStore(t)
	dir := t.TempDir()
	syncNow := func(s *Store) {
		t.Helper()
		if _, err := s.SyncFolder(ctx, dir, "test password"); err != nil {
			t.Fatal(err)
		}
	}
	h, err := a.Save(ctx, Host{Address: "sample"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSecret(h.ID, "before", ""); err != nil {
		t.Fatal(err)
	}
	syncNow(a)
	syncNow(b)
	if err := a.SetSecret(h.ID, "after", "before"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveSnippet(ctx, Snippet{"new", "Current directory", "pwd"}); err != nil {
		t.Fatal(err)
	}
	syncNow(a)
	if _, err := b.db.Execute(ctx, `CREATE TRIGGER test_abort BEFORE INSERT ON snippets BEGIN SELECT RAISE(ABORT,'unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SyncFolder(ctx, dir, "test password"); err == nil {
		t.Fatal("accepted failed transaction")
	}
	if b.Secret(h.ID) != "before" || len(secrets) != 1 {
		t.Fatal("failed sync lost or leaked keychain entries")
	}
	if _, err := b.db.Execute(ctx, `DROP TRIGGER test_abort`); err != nil {
		t.Fatal(err)
	}
	syncNow(b)
	if b.Secret(h.ID) != "after" || len(secrets) != 1 {
		t.Fatal("retry failed to replace secret")
	}
	// A rule created offline races with a deletion on the other device.
	if _, err := b.SaveForward(ctx, ForwardRule{HostID: h.ID, Direction: "local", Listen: "localhost:0", Destination: "localhost:80"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	syncNow(a)
	syncNow(b)
	syncNow(a)
	if rules, err := b.ForwardRules(ctx, h.ID); err != nil || len(rules) != 0 {
		t.Fatal("orphan forward", err)
	}
}
