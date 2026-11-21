//go:build e2e

package store

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

// Only access items under a unique service name for this invocation.
func TestMacKeychainLargePrivateKey(t *testing.T) {
	ctx := t.Context()
	service := mygo.Secrets.Service("dev.mygoterm.test." + uuid.New().String())
	path := filepath.Join(t.TempDir(), "hosts.db")
	s, err := OpenAt(ctx, path, service)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	password := uuid.New().String()
	host, err := s.SaveHostWithSecret(ctx, Host{Address: "localhost"}, &password)
	if err != nil {
		t.Fatal(err)
	}
	hostRef, err := s.hostSecretRef(ctx, host.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Delete(hostRef); err != nil {
			t.Error(err)
		}
	})
	rsaKey, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		t.Fatal(err)
	}
	private, public, err := encodePrivateKey(rsaKey)
	if err != nil || len(private) <= mygo.MaxSecretSize {
		t.Fatal("expected a multi-item RSA key", err)
	}
	key, err := s.SaveCredential(ctx, Credential{Name: "test", IsKey: true, PublicKey: public}, private)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(ctx, "SELECT secret_ref FROM credentials WHERE id=?", key.ID)
	if err != nil || len(rows.Values) != 1 {
		t.Fatal("missing key reference", err)
	}
	ref := str(rows.Values[0][0])
	t.Cleanup(func() {
		if e := (credentialKeychain{service}).Delete(ref); e != nil {
			t.Error(e)
		}
	})
	s.Close()
	reopened, err := OpenAt(ctx, path, service)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Secret(host.ID) != password {
		t.Fatal("host password missing after reopening")
	}
	backup := filepath.Join(t.TempDir(), "large-key.mgtbackup")
	if err := reopened.ExportBackup(ctx, backup, password); err != nil {
		t.Fatal(err)
	}
	dest, _ := backupStore(t)
	if _, err := dest.ImportBackup(ctx, backup, password); err != nil {
		t.Fatal(err)
	}
	_, _, restored, err := dest.CredentialLogin(ctx, key.ID)
	if err != nil || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(restored.PublicKey()))) != public {
		t.Fatal("restored key mismatch", err)
	}

	_, _, signer, err := reopened.CredentialLogin(ctx, key.ID)
	if err != nil || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != public {
		t.Fatal("reopened key mismatch", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, private[90:180]) || bytes.Contains(raw, []byte(password)) {
		t.Fatal("SQLite private key check failed", err)
	}
	if err := reopened.DeleteCredential(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(private); offset += mygo.MaxSecretSize {
		if _, err := service.Get(partRef(ref, offset)); !errors.Is(err, mygo.ErrSecretNotFound) {
			t.Fatal("keychain item left behind", err)
		}
	}
}
