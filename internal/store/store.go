// Package store keeps the app's hosts in SQLite and their secrets in the
// system's credential store (the login Keychain on macOS).
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sqlite"
)

// AuthType is how a host authenticates.
type AuthType string

const (
	AuthPassword AuthType = "password"
	AuthKey      AuthType = "key"
)

// Host is a saved SSH server.
type Host struct {
	ID        string
	Label     string
	Address   string
	Port      int
	Username  string
	Auth      AuthType
	KeyPath   string // the private key file, for AuthKey
	JumpID    string // the host to connect through, "" for none
	CreatedAt int64
	UpdatedAt int64
}

// Title is what lists show for the host.
func (h Host) Title() string {
	if h.Label != "" {
		return h.Label
	}
	return h.Address
}

// Target is user@address:port.
func (h Host) Target() string {
	s := h.Address
	if h.Username != "" {
		s = h.Username + "@" + s
	}
	if h.Port != 0 && h.Port != 22 {
		s = fmt.Sprintf("%s:%d", s, h.Port)
	}
	return s
}

// Secrets is where passwords and key passphrases go; a variable for tests.
type Secrets interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

// Store is the hosts database. Its methods are safe from any goroutine.
type Store struct {
	db      *sqlite.DB
	secrets Secrets
}

const schema = `CREATE TABLE IF NOT EXISTS hosts (
  id         TEXT PRIMARY KEY,
  label      TEXT NOT NULL,
  address    TEXT NOT NULL,
  port       INTEGER NOT NULL DEFAULT 22,
  username   TEXT NOT NULL DEFAULT '',
  auth_type  TEXT NOT NULL DEFAULT 'password',
  key_path   TEXT NOT NULL DEFAULT '',
  jump_id    TEXT,
  group_id   TEXT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  deleted    INTEGER NOT NULL DEFAULT 0
)`

// Open opens (creating) hosts.db in the app's user-data directory.
func Open(ctx context.Context) (*Store, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return OpenAt(ctx, filepath.Join(dir, "hosts.db"), DefaultSecrets)
}

// DefaultSecrets is where Open keeps secrets: the system's credential
// store. Test builds replace it, to keep the Keychain out of them.
var DefaultSecrets Secrets = mygo.Secrets

// MemorySecrets keeps secrets in memory only, for tests.
type MemorySecrets struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *MemorySecrets) Set(k string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string][]byte{}
	}
	s.m[k] = v
	return nil
}

func (s *MemorySecrets) Get(k string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.m[k]; ok {
		return v, nil
	}
	return nil, mygo.ErrSecretNotFound
}

func (s *MemorySecrets) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
	return nil
}

// OpenAt opens the database at path, keeping secrets in secrets.
func OpenAt(ctx context.Context, path string, secrets Secrets) (*Store, error) {
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	if err != nil {
		return nil, err
	}
	if _, err := db.Execute(ctx, schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, secrets: secrets}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Hosts lists the hosts, by label.
func (s *Store) Hosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.Query(ctx, `SELECT id, label, address, port, username, auth_type, key_path, created_at, updated_at, COALESCE(jump_id, '')
		FROM hosts WHERE deleted = 0 ORDER BY COALESCE(NULLIF(label, ''), address) COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	hosts := make([]Host, 0, len(rows.Values))
	for _, r := range rows.Values {
		hosts = append(hosts, Host{
			ID:        str(r[0]),
			Label:     str(r[1]),
			Address:   str(r[2]),
			Port:      int(num(r[3])),
			Username:  str(r[4]),
			Auth:      AuthType(str(r[5])),
			KeyPath:   str(r[6]),
			CreatedAt: num(r[7]),
			UpdatedAt: num(r[8]),
			JumpID:    str(r[9]),
		})
	}
	return hosts, nil
}

// Save inserts or updates h, giving a new host its ID, and returns it.
func (s *Store) Save(ctx context.Context, h Host) (Host, error) {
	now := time.Now().UnixMilli()
	if h.Port == 0 {
		h.Port = 22
	}
	if h.Auth == "" {
		h.Auth = AuthPassword
	}
	h.UpdatedAt = now
	if h.ID == "" {
		h.ID = newID()
		h.CreatedAt = now
	}
	_, err := s.db.Execute(ctx, `INSERT INTO hosts (id, label, address, port, username, auth_type, key_path, jump_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
		ON CONFLICT(id) DO UPDATE SET label = excluded.label, address = excluded.address, port = excluded.port,
		username = excluded.username, auth_type = excluded.auth_type, key_path = excluded.key_path, jump_id = excluded.jump_id,
		updated_at = excluded.updated_at, deleted = 0`,
		h.ID, h.Label, h.Address, h.Port, h.Username, string(h.Auth), h.KeyPath, h.JumpID, h.CreatedAt, h.UpdatedAt)
	return h, err
}

// ErrJumpLoop is Chain's error for jump hosts that lead back to a host
// already on the way.
var ErrJumpLoop = errors.New("the jump hosts go round in a loop")

// Chain returns the jump hosts to go through to reach h, the first to dial
// first, looking them up in hosts. A jump host missing from hosts, or a
// loop, is an error.
func Chain(hosts []Host, h Host) ([]Host, error) {
	seen := map[string]bool{h.ID: true}
	var chain []Host
	for id := h.JumpID; id != ""; {
		if seen[id] {
			return nil, ErrJumpLoop
		}
		seen[id] = true
		i := slices.IndexFunc(hosts, func(j Host) bool { return j.ID == id })
		if i < 0 {
			return nil, errors.New("the jump host was deleted: edit the host to choose another")
		}
		chain = append(chain, hosts[i])
		id = hosts[i].JumpID
	}
	slices.Reverse(chain)
	return chain, nil
}

// Delete marks the host deleted (a tombstone, for sync later) and forgets
// its secrets.
func (s *Store) Delete(ctx context.Context, id string) error {
	_, err := s.db.Execute(ctx, `UPDATE hosts SET deleted = 1, updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	if s.secrets != nil {
		s.secrets.Delete(secretKey(id))
	}
	return nil
}

// Secret returns the host's password (AuthPassword) or key passphrase
// (AuthKey), "" when none is stored.
func (s *Store) Secret(id string) string {
	if s.secrets == nil {
		return ""
	}
	b, err := s.secrets.Get(secretKey(id))
	if err != nil {
		return ""
	}
	return string(b)
}

// SetSecret stores the host's password or passphrase; an empty one is
// deleted. old is what was stored, to skip writes that change nothing.
func (s *Store) SetSecret(id, secret, old string) error {
	if s.secrets == nil || secret == old {
		return nil
	}
	if secret == "" {
		err := s.secrets.Delete(secretKey(id))
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return nil
		}
		return err
	}
	return s.secrets.Set(secretKey(id), []byte(secret))
}

func secretKey(id string) string { return "host:" + id + ":secret" }

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}
