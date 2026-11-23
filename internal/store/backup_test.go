package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

func backupStore(t *testing.T) (*Store, memSecrets) {
	t.Helper()
	secrets := memSecrets{}
	s, err := OpenAt(t.Context(), filepath.Join(t.TempDir(), "hosts.db"), secrets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, secrets
}

func TestEncryptedBackupRoundTrip(t *testing.T) {
	ctx := t.Context()
	source, _ := backupStore(t)
	dest, destSecrets := backupStore(t)
	key, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cred, err := source.SaveCredential(ctx, Credential{Name: "imported-key", IsKey: true, PublicKey: public}, key)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.SaveCredential(ctx, Credential{Name: "prod login", Username: "deploy", KeyID: cred.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	jump, err := source.Save(ctx, Host{Address: "gateway.example"})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.SetSecret(jump.ID, "secret-for-gateway", ""); err != nil {
		t.Fatal(err)
	}
	g, err := source.SaveGroup(ctx, Group{Name: "operations", JumpID: jump.ID})
	if err != nil {
		t.Fatal(err)
	}
	host, err := source.Save(ctx, Host{Address: "prod.internal", Tags: "prod, ops", Color: "Red", GroupID: g.ID, Auth: AuthCredential, CredentialID: identity.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.RecordConnection(ctx, host.ID); err != nil {
		t.Fatal(err)
	}
	if err := source.SaveSnippet(ctx, Snippet{Name: "disk", Body: "df -h"}); err != nil {
		t.Fatal(err)
	}
	rule, err := source.SaveForward(ctx, ForwardRule{HostID: host.ID, Direction: "Local", Listen: "127.0.0.1:0", Destination: "127.0.0.1:80", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "saved.pierbackup")
	const password = "correct test password"
	if err := source.ExportBackup(ctx, file, password); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"prod.internal", "secret-for-gateway", "PRIVATE KEY", password, "df -h"} {
		if bytes.Contains(original, []byte(text)) {
			t.Fatal("plaintext leaked into backup")
		}
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("backup permissions", err)
	}
	if err := source.ExportBackup(ctx, file, password); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(file)
	if err != nil || bytes.Equal(original, encrypted) {
		t.Fatal("missing fresh nonce/salt", err)
	}
	if _, err := dest.ImportBackup(ctx, file, "wrong"); err == nil {
		t.Fatal("accepted wrong password")
	}
	encrypted[len(encrypted)-1] ^= 0x01
	if err := os.WriteFile(file, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.ImportBackup(ctx, file, password); err == nil {
		t.Fatal("accepted damaged backup")
	}
	if hs, err := dest.Hosts(ctx); err != nil || len(hs) != 0 || len(destSecrets) != 0 {
		t.Fatal("failed restore changed destination", err)
	}
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	n, err := dest.ImportBackup(ctx, file, password)
	if err != nil || n != 7 {
		t.Fatalf("restored %d: %v", n, err)
	}
	hs, err := dest.Hosts(ctx)
	if err != nil || len(hs) != 2 {
		t.Fatal(hs, err)
	}
	gs, err := dest.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h, route, err := gs.Route(hs, hs[1])
	if err != nil || len(route) != 1 || route[0].ID != jump.ID || h.ConnectionCount != 1 || dest.Secret(jump.ID) != "secret-for-gateway" {
		t.Fatal("route or password lost", err)
	}
	if h.Tags != "prod, ops" || h.Color != "Red" {
		t.Fatal("host markers lost during restore", h)
	}
	user, _, signer, err := dest.CredentialLogin(ctx, h.CredentialID)
	if err != nil || user != "deploy" || string(bytes.TrimSpace(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != public {
		t.Fatal("identity not restored", err)
	}
	snippets, err := dest.Snippets(ctx)
	if err != nil || len(snippets) != 1 || snippets[0].Body != "df -h" {
		t.Fatal("snippets not restored", err)
	}
	rules, err := dest.ForwardRules(ctx, host.ID)
	if err != nil || len(rules) != 1 || rules[0] != rule {
		t.Fatal("forward lost", err)
	}
	if err := dest.SetSecret(jump.ID, "locally changed", "secret-for-gateway"); err != nil {
		t.Fatal(err)
	}
	if n, err := dest.ImportBackup(ctx, file, password); err != nil || n != 0 || dest.Secret(jump.ID) != "locally changed" {
		t.Fatal("repeat import changed live records", n, err)
	}
	if err := dest.Delete(ctx, jump.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := dest.ImportBackup(ctx, file, password); err != nil || n != 1 || dest.Secret(jump.ID) != "secret-for-gateway" {
		t.Fatal("deleted host not recovered", n, err)
	}
}

func TestRestoreRollsBackStagedSecrets(t *testing.T) {
	ctx := t.Context()
	s, secrets := backupStore(t)
	_, err := s.SaveCredential(ctx, Credential{Name: "same name"}, []byte("original"))
	if err != nil {
		t.Fatal(err)
	}
	b := backupData{Groups: Groups{"g": {ID: "g", Name: "group"}}, Credentials: []backupCredential{{Credential: Credential{ID: "conflict", Name: "same name"}, Secret: []byte("replacement")}}, Hosts: []backupHost{{Host: Host{ID: "new", Address: "example", Port: 22}, Secret: []byte("new secret")}}}
	if _, err := s.restore(ctx, b); err == nil {
		t.Fatal("expected a name collision")
	}
	groups, err := s.Groups(ctx)
	if err != nil || len(groups) != 0 || len(secrets) != 1 {
		t.Fatal("partial restore", groups, len(secrets), err)
	}
	for _, v := range secrets {
		if string(v) != "original" {
			t.Fatal("local secret changed")
		}
	}
}

type deniedBackupSecrets struct{ memSecrets }

func (s deniedBackupSecrets) Get(string) ([]byte, error) { return nil, os.ErrPermission }

func TestFailedExportPreservesFile(t *testing.T) {
	s, _ := backupStore(t)
	ctx := t.Context()
	if _, err := s.Save(ctx, Host{Address: "localhost"}); err != nil {
		t.Fatal(err)
	}
	s.secrets = deniedBackupSecrets{memSecrets{}}
	path := filepath.Join(t.TempDir(), "previous.pierbackup")
	if err := os.WriteFile(path, []byte("previous backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.ExportBackup(ctx, path, "pw"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("keychain error lost: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "previous backup" {
		t.Fatal("previous backup lost", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.ExportBackup(canceled, path, "pw"); err == nil {
		t.Fatal("exported canceled request")
	}
}
