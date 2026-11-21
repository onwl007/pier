package store

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"golang.org/x/crypto/ssh"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sqlite"
)

type memSecrets map[string][]byte

func (m memSecrets) Set(k string, v []byte) error { m[k] = v; return nil }
func (m memSecrets) Get(k string) ([]byte, error) {
	v, ok := m[k]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return v, nil
}
func (m memSecrets) Delete(k string) error {
	if _, ok := m[k]; !ok {
		return mygo.ErrSecretNotFound
	}
	delete(m, k)
	return nil
}

// Hosts saved come back after reopening, edits replace them, deletes hide
// them and drop their secret, and passwords never reach the database file.
func TestHostsRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hosts.db")
	secrets := memSecrets{}
	s, err := OpenAt(ctx, path, secrets)
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err)
	}
	h, err := s.Save(ctx, Host{ID: "b5bf1622fa667374a676feaf9a89fb98", Label: "web", Address: "10.0.0.2", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if h.ID == "" || h.Port != 22 || h.Auth != AuthPassword {
		t.Fatalf("saved %+v", h)
	}
	if err := s.SetSecret(h.ID, "hunter2-very-secret", ""); err != nil {
		t.Fatal(err)
	}
	h.Port = 2222
	if _, err := s.Save(ctx, h); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Save(ctx, Host{Label: "db", Address: "db.internal", Auth: AuthKey, KeyPath: "~/.ssh/id_ed25519", JumpID: h.ID})
	if err != nil {
		t.Fatal(err)
	}
	id, err := uuid.Parse(fresh.ID)
	if err != nil || id.String() != fresh.ID {
		t.Fatalf("invalid new host UUID %q", fresh.ID)
	}

	s.Close()

	s, err = OpenAt(ctx, path, secrets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hosts, err := s.Hosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 || hosts[0].Label != "db" || hosts[1].Port != 2222 || hosts[0].KeyPath != "~/.ssh/id_ed25519" ||
		hosts[0].JumpID != h.ID || hosts[1].JumpID != "" {
		t.Fatalf("hosts %+v", hosts)
	}
	if got := s.Secret(h.ID); got != "hunter2-very-secret" {
		t.Fatalf("secret %q", got)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "hunter2") {
		t.Fatal("the password is in the database file")
	}
	if err := s.Delete(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	hosts, _ = s.Hosts(ctx)
	if len(hosts) != 1 || s.Secret(h.ID) != "" {
		t.Fatalf("after delete: %+v, secret %q", hosts, s.Secret(h.ID))
	}
}

// Chain lists the jump hosts outermost first, and refuses loops and hosts
// that are gone.
func TestChain(t *testing.T) {
	hosts := []Host{
		{ID: "a"},
		{ID: "b", JumpID: "a"},
		{ID: "c", JumpID: "b"},
		{ID: "x", JumpID: "y"},
		{ID: "y", JumpID: "x"},
		{ID: "z", JumpID: "gone"},
	}
	chain, err := Chain(hosts, hosts[2])
	if err != nil || len(chain) != 2 || chain[0].ID != "a" || chain[1].ID != "b" {
		t.Fatalf("chain %+v, err %v", chain, err)
	}
	if chain, err := Chain(hosts, hosts[0]); err != nil || len(chain) != 0 {
		t.Fatalf("chain %+v, err %v", chain, err)
	}
	if _, err := Chain(hosts, hosts[3]); !errors.Is(err, ErrJumpLoop) {
		t.Fatalf("loop: %v", err)
	}
	// A host made to jump through itself.
	if _, err := Chain(hosts, Host{ID: "a", JumpID: "c"}); !errors.Is(err, ErrJumpLoop) {
		t.Fatalf("self loop: %v", err)
	}
	if _, err := Chain(hosts, hosts[5]); err == nil {
		t.Fatal("missing jump host accepted")
	}
}

func TestNestedGroupDefaults(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	s, err := OpenAt(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	gateway, err := s.Save(ctx, Host{Address: "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.SaveGroup(ctx, Group{Name: "Work", Username: "root", KeyPath: "root-key", JumpID: gateway.ID})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.SaveGroup(ctx, Group{Name: "Apps", Parent: root.ID, Username: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.Save(ctx, Host{Address: "api", Auth: AuthGroup, GroupID: child.ID})
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAt(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gs, err := reopened.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	hs, err := reopened.Hosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h, hops, err := gs.Route(hs, hs[0])
	if err != nil || h.GroupID != child.ID || h.Username != "deploy" || h.KeyPath != "root-key" || h.Auth != AuthKey || len(hops) != 1 || hops[0].ID != gateway.ID || gs.Path(h.GroupID) != "Work / Apps" {
		t.Fatalf("effective %+v hops %+v err %v", h, hops, err)
	}
	host.JumpID = DirectJump
	host.Auth = AuthPassword
	host.Username = "custom"
	h, hops, err = gs.Route(hs, host)
	if err != nil || h.Username != "custom" || h.KeyPath != "" || h.Auth != AuthPassword || len(hops) != 0 {
		t.Fatalf("overrides %+v %+v %v", h, hops, err)
	}
	root.Parent = child.ID
	if _, err = s.SaveGroup(ctx, root); err == nil {
		t.Fatal("cycle accepted")
	}
	if err = s.DeleteGroup(ctx, child.ID); err == nil {
		t.Fatal("deleted occupied group")
	}
	if err = s.Delete(ctx, host.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteGroup(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, host); err == nil {
		t.Fatal("orphaned host saved")
	}
	if err = s.DeleteGroup(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDatabaseBeforeGroups(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	old, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Execute(ctx, schema); err != nil {
		t.Fatal(err)
	}
	if _, err = old.Execute(ctx, `INSERT INTO hosts (id,label,address,username,auth_type,key_path,created_at,updated_at) VALUES ('existing','Server','box','me','key','~/.ssh/original',1,1)`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := OpenAt(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hosts, err := s.Hosts(ctx)
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts %+v %v", hosts, err)
	}
	groups, err := s.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h, hops, err := groups.Route(hosts, hosts[0])
	if err != nil || len(hops) != 0 || h.GroupID != "" || h.ID != "existing" || h.Username != "me" || h.KeyPath != "~/.ssh/original" || h.Auth != AuthKey || h.ConnectionCount != 0 {
		t.Fatalf("migrated %+v hops %+v %v", h, hops, err)
	}
}

func TestCredentialRotationAndKeychain(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	secrets := memSecrets{}
	s, err := OpenAt(ctx, path, secrets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	identity, err := s.SaveCredential(ctx, Credential{Name: "Team", Username: "deploy"}, []byte("example-password-A"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Save(ctx, Host{Address: "one", Auth: AuthCredential, CredentialID: identity.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Save(ctx, Host{Address: "two", Auth: AuthCredential, CredentialID: identity.ID})
	if err != nil {
		t.Fatal(err)
	}
	identity.Username = "operator"
	if _, err = s.SaveCredential(ctx, identity, []byte("example-password-B")); err != nil {
		t.Fatal(err)
	}
	for _, h := range []Host{first, second} {
		u, p, _, err := s.CredentialLogin(ctx, h.CredentialID)
		if err != nil || u != "operator" || p != "example-password-B" {
			t.Fatal("shared identity did not update", err)
		}
	}
	if _, err := s.SaveCredential(ctx, Credential{Name: identity.Name}, []byte("failed-save")); err == nil {
		t.Fatal("duplicate name allowed")
	}
	if len(secrets) != 1 {
		t.Fatalf("unexpected secret count %d", len(secrets))
	}
	if err := s.DeleteCredential(ctx, identity.ID); err == nil {
		t.Fatal("deleted referenced identity")
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(file, []byte("example-password")) {
		t.Fatal("password present in database")
	}
	for _, h := range []Host{first, second} {
		if err := s.Delete(ctx, h.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteCredential(ctx, identity.ID); err != nil || len(secrets) != 0 {
		t.Fatal("secret cleanup", err)
	}
}

func TestNamedKeyFormats(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	secrets := memSecrets{}
	s, err := OpenAt(ctx, path, secrets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string]any{"ed25519": ed, "rsa": rsaKey, "ecdsa": ec} {
		t.Run(name, func(t *testing.T) {
			block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("unlock"))
			if err != nil {
				t.Fatal(err)
			}
			encoded := pem.EncodeToMemory(block)
			if _, _, err := PreparePrivateKey(encoded, "wrong"); err == nil {
				t.Fatal("accepted wrong passphrase")
			}
			private, public, err := PreparePrivateKey(encoded, "unlock")
			if err != nil {
				t.Fatal(err)
			}
			item, err := s.SaveCredential(ctx, Credential{Name: name, IsKey: true, PublicKey: public}, private)
			if err != nil {
				t.Fatal(err)
			}
			identity, err := s.SaveCredential(ctx, Credential{Name: "identity " + name, Username: "alice", KeyID: item.ID}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteCredential(ctx, item.ID); err == nil {
				t.Fatal("removed key used by identity")
			}
			u, _, signer, err := s.CredentialLogin(ctx, identity.ID)
			if err != nil || u != "alice" || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != public {
				t.Fatal("imported key login", err)
			}
			if err := s.DeleteCredential(ctx, identity.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteCredential(ctx, item.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type failHostCleanup struct{ memSecrets }

func (failHostCleanup) Delete(string) error { return os.ErrPermission }

func TestAtomicHostSecretChange(t *testing.T) {
	s, secrets := backupStore(t)
	ctx := t.Context()
	before, err := s.Save(ctx, Host{Address: "old.example"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSecret(before.ID, "legacy", ""); err != nil {
		t.Fatal(err)
	}
	edited := before
	edited.Address = "new.example"
	edited.GroupID = "removed-group"
	if _, err := s.SaveHostWithSecret(ctx, edited, new("changed")); err == nil {
		t.Fatal("accepted a removed group")
	}
	assertOriginal := func() {
		t.Helper()
		hs, err := s.Hosts(ctx)
		if err != nil || len(hs) != 1 || hs[0].Address != before.Address || s.Secret(before.ID) != "legacy" || len(secrets) != 1 {
			t.Fatal("original host or keychain changed", err)
		}
	}
	assertOriginal()
	edited.GroupID = ""
	if _, err = s.db.Execute(ctx, `CREATE TRIGGER simulate_failure BEFORE INSERT ON host_secret_refs BEGIN SELECT RAISE(ABORT,'write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveHostWithSecret(ctx, edited, new("changed")); err == nil {
		t.Fatal("expected database error")
	}
	assertOriginal()
	if _, err = s.db.Execute(ctx, `DROP TRIGGER simulate_failure`); err != nil {
		t.Fatal(err)
	}

	s.secrets = failHostCleanup{secrets}
	saved, err := s.SaveHostWithSecret(ctx, edited, new("changed"))
	if !errors.Is(err, ErrCredentialCleanup) || saved.ID != before.ID || s.Secret(saved.ID) != "changed" {
		t.Fatal("credential did not commit before cleanup", err)
	}
	s.secrets = secrets
	if err = s.RetryCredentialCleanup(ctx); err != nil || len(secrets) != 1 {
		t.Fatal("cleanup retry", err)
	}
	hs, err := s.Hosts(ctx)
	if err != nil || len(hs) != 1 || hs[0].Address != edited.Address {
		t.Fatal("host update missing", err)
	}
	if _, err = s.SaveHostWithSecret(ctx, edited, new("")); err != nil || s.Secret(saved.ID) != "" || len(secrets) != 0 {
		t.Fatal("clear password", err)
	}
}

type failSecondKeychainPart struct{ memSecrets }

func (s failSecondKeychainPart) Set(ref string, value []byte) error {
	if len(value) > mygo.MaxSecretSize || strings.HasSuffix(ref, ":1") {
		return os.ErrPermission
	}
	return s.memSecrets.Set(ref, value)
}

func TestMultipartCredentialRollback(t *testing.T) {
	keys := failSecondKeychainPart{memSecrets{}}
	s, err := OpenAt(t.Context(), filepath.Join(t.TempDir(), "hosts.db"), keys)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item, err := s.SaveCredential(t.Context(), Credential{Name: "identity"}, []byte("before"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCredential(t.Context(), item, bytes.Repeat([]byte("x"), mygo.MaxSecretSize+1)); !errors.Is(err, os.ErrPermission) {
		t.Fatal("expected second keychain write to fail", err)
	}
	_, password, _, err := s.CredentialLogin(t.Context(), item.ID)
	if err != nil || password != "before" || len(keys.memSecrets) != 1 {
		t.Fatal("failed rotation changed the credential or leaked a part", err)
	}
}
