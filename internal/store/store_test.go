package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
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
	h, err := s.Save(ctx, Host{Label: "web", Address: "10.0.0.2", Username: "root"})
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
	s.Save(ctx, Host{Label: "db", Address: "db.internal", Auth: AuthKey, KeyPath: "~/.ssh/id_ed25519", JumpID: h.ID})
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
