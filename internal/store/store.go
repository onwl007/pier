// Package store keeps the app's hosts in SQLite and their secrets in the
// system's credential store (the login Keychain on macOS).
package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"sync"
	"time"
	"uuid"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sqlite"
)

// AuthType is how a host authenticates.
type AuthType string

const (
	AuthPassword AuthType = "password"
	AuthKey      AuthType = "key"
	AuthAgent    AuthType = "agent"
)

// Host is a saved SSH server.
type Host struct {
	ProxyURL        string `json:",omitempty"`
	ProxyID         string `json:",omitempty"`
	ProxyViaJump    bool   `json:",omitzero"`
	SortOrder       int64
	LastConnected   int64 // Unix milliseconds, zero until the first successful session
	ConnectionCount int64
	ID              string
	Label           string
	Tags            string // comma-separated host tags
	Color           string // optional named sidebar marker
	Address         string
	Port            int
	Username        string
	Auth            AuthType
	KeyPath         string // the private key file, for AuthKey
	CredentialID    string
	GroupID         string
	JumpID          string // the host to connect through, "" for none
	Notes           string `json:",omitempty"`
	StartupCommand  string `json:",omitempty"`
	Env             string `json:",omitempty"`
	ForwardAgent    bool   `json:",omitzero"`
	CreatedAt       int64
	UpdatedAt       int64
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
	for _, statement := range []string{schema, snippetSchema, settingsSchema, groupSchema, proxySchema, connectionStatsSchema, forwardsSchema, hostRefsSchema, syncDirectorySchema} {
		if _, err := db.Execute(ctx, statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	if secrets != nil {
		secrets = credentialKeychain{secrets}
	}
	s := &Store{db: db, secrets: secrets}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.initSyncJournal(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Hosts lists the hosts, by label.
func (s *Store) Hosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.Query(ctx, `SELECT id, label, address, port, username, auth_type, key_path, created_at, updated_at, COALESCE(jump_id, ''), COALESCE(group_id,''), COALESCE(last_connected,0), COALESCE(connection_count,0),credential_id,tags,color,sort_order,proxy_url,proxy_id,proxy_via_jump,notes,startup_command,env,forward_agent
		FROM hosts LEFT JOIN connection_stats ON connection_stats.host_id=hosts.id WHERE deleted = 0 ORDER BY sort_order=0,sort_order,COALESCE(NULLIF(label, ''), address) COLLATE NOCASE,id`)
	if err != nil {
		return nil, err
	}
	hosts := make([]Host, 0, len(rows.Values))
	for _, r := range rows.Values {
		hosts = append(hosts, Host{
			ID:              str(r[0]),
			Label:           str(r[1]),
			Address:         str(r[2]),
			Port:            int(num(r[3])),
			Username:        str(r[4]),
			Auth:            AuthType(str(r[5])),
			KeyPath:         str(r[6]),
			CreatedAt:       num(r[7]),
			UpdatedAt:       num(r[8]),
			JumpID:          str(r[9]),
			GroupID:         str(r[10]),
			LastConnected:   num(r[11]),
			ConnectionCount: num(r[12]),
			CredentialID:    str(r[13]),
			Tags:            str(r[14]), Color: str(r[15]), SortOrder: num(r[16]),
			ProxyURL: str(r[17]), ProxyID: str(r[18]), ProxyViaJump: num(r[19]) != 0,
			Notes: str(r[20]), StartupCommand: str(r[21]), Env: str(r[22]),
			ForwardAgent: num(r[23]) != 0,
		})
	}
	return hosts, nil
}

// MoveHost moves a host to the target's position within their group.
func (s *Store) MoveHost(ctx context.Context, source, target string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	rows, err := s.db.Query(ctx, `SELECT id,sort_order FROM hosts WHERE deleted=0 AND COALESCE(group_id,'')=(SELECT COALESCE(group_id,'') FROM hosts WHERE id=? AND deleted=0) ORDER BY sort_order=0,sort_order,COALESCE(NULLIF(label,''),address) COLLATE NOCASE,id`, target)
	if err != nil {
		return err
	}
	var ids []string
	positions := make(map[string]int64, len(rows.Values))
	for _, row := range rows.Values {
		id := str(row[0])
		ids = append(ids, id)
		positions[id] = num(row[1])
	}
	from, to := slices.Index(ids, source), slices.Index(ids, target)
	if from < 0 || to < 0 {
		return errors.New("drag hosts within the same group to reorder them")
	}
	if from == to {
		return nil
	}
	ids = slices.Delete(ids, from, from+1)
	ids = slices.Insert(ids, to, source)
	var stmts []sqlite.Statement
	now := time.Now().UnixMilli()
	for i, id := range ids {
		if positions[id] != int64(i+1) {
			stmts = append(stmts, sqlite.Statement{SQL: `UPDATE hosts SET sort_order=?,updated_at=? WHERE id=?`, Args: []any{i + 1, now, id}})
		}
	}
	_, err = s.db.Transaction(ctx, stmts)
	return err
}

// Save inserts or updates h, giving a new host its ID, and returns it.
func (s *Store) Save(ctx context.Context, h Host) (Host, error) {
	return s.SaveHostWithSecret(ctx, h, nil)
}

// SaveHostWithSecret commits the host and its keychain reference together.
// A nil replacement keeps the current secret. An empty replacement clears it.
func (s *Store) SaveHostWithSecret(ctx context.Context, h Host, replacement *string) (Host, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	if h.Auth == AuthCredential && h.CredentialID == "" {
		return h, errors.New("select a credential")
	}
	if h.Auth != AuthCredential {
		h.CredentialID = ""
	}
	if h.ProxyID != "" {
		h.ProxyURL = ""
	}
	now := time.Now().UnixMilli()
	if h.Port == 0 {
		h.Port = 22
	}
	if h.Auth == "" {
		h.Auth = AuthPassword
	}
	h.UpdatedAt = now
	if h.ID == "" {
		h.ID = uuid.New().String()
		h.CreatedAt = now
	}
	stmt := sqlite.Statement{SQL: `INSERT INTO hosts (id, label, address, port, username, auth_type, key_path, jump_id,group_id,credential_id, created_at, updated_at,tags,color,proxy_url,proxy_id,proxy_via_jump,notes,startup_command,env,forward_agent)
		SELECT ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
 WHERE (?='' OR EXISTS(SELECT 1 FROM host_groups WHERE id=?))
 AND (?='' OR EXISTS(SELECT 1 FROM credentials WHERE id=?))
 AND (?='' OR EXISTS(SELECT 1 FROM proxies WHERE id=?))
		ON CONFLICT(id) DO UPDATE SET label = excluded.label, address = excluded.address, port = excluded.port,
		username = excluded.username, auth_type = excluded.auth_type, key_path = excluded.key_path, jump_id = excluded.jump_id,group_id=excluded.group_id,credential_id=excluded.credential_id,
		tags=excluded.tags,color=excluded.color,proxy_url=excluded.proxy_url,proxy_id=excluded.proxy_id,proxy_via_jump=excluded.proxy_via_jump,notes=excluded.notes,startup_command=excluded.startup_command,env=excluded.env,forward_agent=excluded.forward_agent,updated_at = excluded.updated_at, deleted = 0`,
		Args: []any{h.ID, h.Label, h.Address, h.Port, h.Username, string(h.Auth), h.KeyPath, h.JumpID, h.GroupID, h.CredentialID, h.CreatedAt, h.UpdatedAt, h.Tags, h.Color, h.ProxyURL, h.ProxyID, h.ProxyViaJump, h.Notes, h.StartupCommand, h.Env, h.ForwardAgent, h.GroupID, h.GroupID, h.CredentialID, h.CredentialID, h.ProxyID, h.ProxyID}}
	stmts := []sqlite.Statement{stmt}
	if replacement != nil {
		if s.secrets == nil {
			return h, errors.New("keychain is unavailable")
		}
		old, err := s.hostSecretRef(ctx, h.ID)
		if err != nil {
			return h, err
		}
		ref := "host:" + uuid.New().String() + ":secret"
		if _, err := s.db.Execute(ctx, `INSERT INTO retired_secrets(ref) VALUES(?)`, ref); err != nil {
			return h, err
		}
		if *replacement != "" {
			if err := s.secrets.Set(ref, []byte(*replacement)); err != nil {
				return h, errors.Join(fmt.Errorf("save to Keychain: %w", err), s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
			}
		}
		// If a selected group or credential was removed, the host upsert
		// affects zero rows. Its previous keychain reference must survive.
		stmts = append(stmts,
			sqlite.Statement{SQL: `INSERT INTO host_secret_refs(host_id,ref) SELECT ?,? WHERE changes()=1 ON CONFLICT(host_id) DO UPDATE SET ref=excluded.ref`, Args: []any{h.ID, ref}},
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO retired_secrets(ref) SELECT ? WHERE changes()=1`, Args: []any{old}},
			sqlite.Statement{SQL: `DELETE FROM retired_secrets WHERE ref=? AND EXISTS(SELECT 1 FROM host_secret_refs WHERE host_id=? AND ref=?)`, Args: []any{ref, h.ID, ref}},
		)
	}
	results, err := s.db.Transaction(ctx, stmts)
	if err == nil && results[0].Changes == 0 {
		err = errors.New("group or credential no longer exists")
	}
	if replacement != nil {
		cleanup := s.cleanRetiredSecrets(context.WithoutCancel(ctx))
		if cleanup != nil && err == nil {
			err = ErrCredentialCleanup
		}
		err = errors.Join(err, cleanup)
	}
	return h, err
}

const connectionStatsSchema = `CREATE TABLE IF NOT EXISTS connection_stats (
 host_id TEXT PRIMARY KEY,last_connected INTEGER NOT NULL,connection_count INTEGER NOT NULL)`

func (s *Store) RecordConnection(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	_, err := s.db.Execute(ctx, `INSERT INTO connection_stats(host_id,last_connected,connection_count)
 SELECT id,?,1 FROM hosts WHERE id=? AND deleted=0
 ON CONFLICT(host_id) DO UPDATE SET last_connected=excluded.last_connected,connection_count=connection_count+1`, time.Now().UnixMilli(), id)
	return err
}

// ErrJumpLoop is Chain's error for jump hosts that lead back to a host
// already on the way.
var ErrJumpLoop = errors.New("the jump hosts go round in a loop")

// Chain returns the jump hosts to go through to reach h, the first to dial
// first, looking them up in hosts. A jump host missing from hosts, or a
// loop, is an error.
func Chain(hosts []Host, h Host) ([]Host, error) {
	_, hops, err := resolveRoute(hosts, h, func(h Host) (Host, error) { return h, nil })
	return hops, err
}

// Delete marks the host deleted (a tombstone, for sync later) and forgets
// its secrets.
func (s *Store) Delete(ctx context.Context, id string) error {
	return s.DeleteHosts(ctx, []string{id})
}

// DeleteHosts commits all tombstones together. Keychain references are
// retired in that transaction so failed cleanup can be retried.
func (s *Store) DeleteHosts(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	now := time.Now().UnixMilli()
	var stmts []sqlite.Statement
	for _, id := range ids {
		if s.secrets != nil {
			stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO retired_secrets(ref) SELECT COALESCE((SELECT ref FROM host_secret_refs WHERE host_id=?),?) FROM hosts WHERE id=? AND deleted=0`, Args: []any{id, secretKey(id), id}})
		}
		stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM host_secret_refs WHERE host_id=?`, Args: []any{id}})
		stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM forwards WHERE host_id=?`, Args: []any{id}}, sqlite.Statement{SQL: `DELETE FROM connection_stats WHERE host_id=?`, Args: []any{id}})
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE hosts SET deleted=1,updated_at=? WHERE id=? AND deleted=0`, Args: []any{now, id}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return err
	}
	if s.secrets != nil {
		return s.cleanRetiredSecrets(ctx)
	}
	return nil
}

// Secret returns the host's password (AuthPassword) or key passphrase
// (AuthKey), "" when none is stored.
func (s *Store) Secret(id string) string {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return ""
	}
	b, err := s.hostSecret(context.Background(), id)
	if err != nil {
		return ""
	}
	return string(b)
}

// SetSecret stores the host's password or passphrase; an empty one is
// deleted. old is what was stored, to skip writes that change nothing.
func (s *Store) SetSecret(id, secret, old string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil || secret == old {
		return nil
	}
	// Stamp before changing the keychain. A crash or a failed keychain
	// write may cause a redundant export, but cannot hide a completed edit.
	if _, err := s.db.Execute(context.Background(), `UPDATE hosts SET updated_at=? WHERE id=? AND deleted=0`, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	ref, err := s.hostSecretRef(context.Background(), id)
	if err != nil {
		return err
	}
	if secret == "" {
		err := s.secrets.Delete(ref)
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return nil
		}
		return err
	}
	return s.secrets.Set(ref, []byte(secret))
}

func secretKey(id string) string { return "host:" + id + ":secret" }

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
