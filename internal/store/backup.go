package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sqlite"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/nacl/secretbox"
	"golang.org/x/crypto/ssh"
)

// The version fixes the KDF parameters, salt and nonce sizes, and payload
// schema. Never take KDF cost parameters from an untrusted file.
const backupMagic = "PierBackup\x01"
const maxBackupSize = 64 << 20

type backupHost struct {
	Host   Host
	Secret []byte
}
type backupCredential struct {
	Credential Credential
	Secret     []byte
}
type backupProxy struct {
	Proxy  Proxy
	Secret []byte `json:",omitempty"`
}
type backupData struct {
	Hosts       []backupHost
	Groups      Groups
	Credentials []backupCredential
	Proxies     []backupProxy `json:",omitempty"`
	Snippets    []Snippet
	Forwards    []ForwardRule
}

func (s *Store) snapshot(ctx context.Context) (backupData, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	return s.snapshotLocked(ctx)
}

func (s *Store) snapshotLocked(ctx context.Context) (backupData, error) {
	var b backupData
	var err error
	if b.Groups, err = s.Groups(ctx); err != nil {
		return b, err
	}
	if b.Snippets, err = s.Snippets(ctx); err != nil {
		return b, err
	}
	hosts, err := s.Hosts(ctx)
	if err != nil {
		return b, err
	}
	for _, h := range hosts {
		if err := ctx.Err(); err != nil {
			return b, err
		}
		if s.secrets == nil {
			return b, errors.New("keychain is unavailable")
		}
		value, err := s.hostSecret(ctx, h.ID)
		if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return b, err
		}
		b.Hosts = append(b.Hosts, backupHost{h, value})
		rules, err := s.ForwardRules(ctx, h.ID)
		if err != nil {
			return b, err
		}
		b.Forwards = append(b.Forwards, rules...)
	}
	items, err := s.Credentials(ctx)
	if err != nil {
		return b, err
	}
	for _, c := range items {
		var secret []byte
		if c.KeyID == "" {
			rows, err := s.db.Query(ctx, `SELECT secret_ref FROM credentials WHERE id=?`, c.ID)
			if err != nil {
				return b, err
			}
			if len(rows.Values) != 1 || s.secrets == nil {
				return b, errors.New("credential unavailable")
			}
			secret, err = s.secrets.Get(str(rows.Values[0][0]))
			if err != nil {
				return b, err
			}
		}
		b.Credentials = append(b.Credentials, backupCredential{c, secret})
	}
	proxies, err := s.Proxies(ctx)
	if err != nil {
		return b, err
	}
	for _, p := range proxies {
		var secret []byte
		rows, err := s.db.Query(ctx, `SELECT secret_ref FROM proxies WHERE id=?`, p.ID)
		if err != nil {
			return b, err
		}
		if len(rows.Values) == 1 && str(rows.Values[0][0]) != "" {
			if s.secrets == nil {
				return b, errors.New("keychain is unavailable")
			}
			secret, err = s.secrets.Get(str(rows.Values[0][0]))
			if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
				return b, err
			}
		}
		b.Proxies = append(b.Proxies, backupProxy{Proxy: p, Secret: secret})
	}
	return b, nil
}

func backupKey(password string, salt []byte) *[32]byte {
	return (*[32]byte)(argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32))
}

func (s *Store) ExportBackup(ctx context.Context, path, password string) error {
	if password == "" {
		return errors.New("enter a backup password")
	}
	b, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	return writeEncrypted(ctx, path, password, backupMagic, b)
}

// writeEncrypted authenticates the complete payload before atomically replacing the file.
func writeEncrypted(ctx context.Context, path, password, magic string, payload any) error {
	if password == "" {
		return errors.New("enter a password")
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	defer clear(plain)
	header := make([]byte, len(magic)+16+24)
	if len(header)+len(plain)+secretbox.Overhead > maxBackupSize {
		return errors.New("encrypted file exceeds 64 MiB")
	}
	copy(header, magic)
	rand.Read(header[len(magic):])
	salt, nonce := header[len(magic):len(magic)+16], (*[24]byte)(header[len(magic)+16:])
	key := backupKey(password, salt)
	defer clear(key[:])
	encrypted := secretbox.Seal(header, plain, nonce, key)
	file, err := os.CreateTemp(filepath.Dir(path), ".pier-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(encrypted); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s *Store) ImportBackup(ctx context.Context, path, password string) (int, error) {
	var b backupData
	if err := readEncrypted(path, password, backupMagic, &b); err != nil {
		return 0, err
	}
	return s.restore(ctx, b)
}

func readEncrypted(path, password, magic string, out any) error {
	if password == "" {
		return errors.New("enter a password")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encrypted, err := io.ReadAll(io.LimitReader(file, maxBackupSize+1))
	if err != nil {
		return err
	}
	if len(encrypted) > maxBackupSize {
		return errors.New("encrypted file exceeds 64 MiB")
	}
	start := len(magic)
	if !bytes.HasPrefix(encrypted, []byte(magic)) || len(encrypted) < start+40+secretbox.Overhead {
		return errors.New("unrecognized or truncated encrypted file")
	}
	key := backupKey(password, encrypted[start:start+16])
	defer clear(key[:])
	plain, ok := secretbox.Open(nil, encrypted[start+40:], (*[24]byte)(encrypted[start+16:start+40]), key)
	if !ok {
		return errors.New("wrong password or damaged encrypted file")
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, out, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("invalid encrypted data: %w", err)
	}
	return nil
}

// Restore missing records in a single database transaction. Live records
// keep their local values. Restoring a deleted host or snippet revives it.
func (s *Store) restore(ctx context.Context, b backupData) (int, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	return s.restoreLocked(ctx, b)
}

// DuplicateHost takes a consistent snapshot of one host and its forward
// rules, then adopts the new records and independent keychain entry together.
func (s *Store) DuplicateHost(ctx context.Context, sourceID, label string) (string, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	label = strings.TrimSpace(label)
	if label == "" {
		return "", errors.New("enter a name for the copy")
	}
	hosts, err := s.Hosts(ctx)
	if err != nil {
		return "", err
	}
	index := slices.IndexFunc(hosts, func(h Host) bool { return h.ID == sourceID })
	if index < 0 {
		return "", errors.New("source host no longer exists")
	}
	h := hosts[index]
	if s.secrets == nil {
		return "", errors.New("keychain is unavailable")
	}
	secret, err := s.hostSecret(ctx, sourceID)
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return "", err
	}
	rules, err := s.ForwardRules(ctx, sourceID)
	if err != nil {
		return "", err
	}
	h.ID, h.Label = uuid.New().String(), label
	h.CreatedAt = time.Now().UnixMilli()
	h.UpdatedAt = h.CreatedAt
	h.ConnectionCount, h.LastConnected, h.SortOrder = 0, 0, 0
	for i := range rules {
		rules[i].ID, rules[i].HostID = uuid.New().String(), h.ID
	}
	_, err = s.restoreLocked(ctx, backupData{Hosts: []backupHost{{Host: h, Secret: secret}}, Forwards: rules})
	if err != nil {
		return "", err
	}
	return h.ID, nil
}

func (s *Store) restoreLocked(ctx context.Context, b backupData) (int, error) {
	return s.importRecordsLocked(ctx, b, nil)
}

func (s *Store) importRecordsLocked(ctx context.Context, b backupData, changes []syncRecord) (count int, err error) {
	if s.secrets == nil {
		return 0, errors.New("keychain is unavailable")
	}
	groups, err := s.Groups(ctx)
	if err != nil {
		return 0, err
	}
	hosts, err := s.Hosts(ctx)
	if err != nil {
		return 0, err
	}
	credentials, err := s.Credentials(ctx)
	if err != nil {
		return 0, err
	}
	proxies, err := s.Proxies(ctx)
	if err != nil {
		return 0, err
	}
	knownHosts := map[string]bool{}
	for _, h := range hosts {
		knownHosts[h.ID] = true
	}
	knownCredentials := map[string]Credential{}
	for _, c := range credentials {
		knownCredentials[c.ID] = c
	}
	knownProxies := map[string]Proxy{}
	for _, p := range proxies {
		knownProxies[p.ID] = p
	}
	var statements []sqlite.Statement
	var records []int
	add := func(sql string, args ...any) { statements = append(statements, sqlite.Statement{SQL: sql, Args: args}) }
	record := func(sql string, args ...any) { records = append(records, len(statements)); add(sql, args...) }
	// Remove only incoming winners. Insertions, secret adoption and final
	// stamps all commit together; a failed import keeps the previous rows.
	for _, r := range changes {
		switch r.Kind {
		case "host":
			delete(knownHosts, r.ID)
			ref, err := s.hostSecretRef(ctx, r.ID)
			if err != nil {
				return 0, err
			}
			add(`INSERT OR IGNORE INTO retired_secrets(ref) VALUES(?)`, ref)
			add(`DELETE FROM host_secret_refs WHERE host_id=?`, r.ID)
			add(`DELETE FROM hosts WHERE id=?`, r.ID)
		case "credential":
			delete(knownCredentials, r.ID)
			add(`DELETE FROM credentials WHERE id=?`, r.ID)
		case "proxy":
			delete(knownProxies, r.ID)
			add(`DELETE FROM proxies WHERE id=?`, r.ID)
		case "group":
			delete(groups, r.ID)
			add(`DELETE FROM host_groups WHERE id=?`, r.ID)
		case "snippet":
			add(`DELETE FROM snippets WHERE id=?`, r.ID)
		case "forward":
			add(`DELETE FROM forwards WHERE id=?`, r.ID)
		case "stats":
			add(`DELETE FROM connection_stats WHERE host_id=?`, r.ID)
		}
	}
	var staged bool
	// A crash before commit leaves only retired refs. After commit, adoption
	// of these refs and the corresponding rows is atomic.
	defer func() {
		if err != nil && staged {
			err = errors.Join(err, s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
		}
	}()
	stage := func(ref string, secret []byte) error {
		if existing, e := s.secrets.Get(ref); !errors.Is(e, mygo.ErrSecretNotFound) {
			if e != nil {
				return e
			}
			if bytes.Equal(existing, secret) {
				return nil
			}
			return errors.New("a different keychain entry already exists for this record")
		}
		if _, e := s.db.Execute(ctx, `INSERT INTO retired_secrets(ref) VALUES(?)`, ref); e != nil {
			return e
		}
		staged = true
		return s.secrets.Set(ref, secret)
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return 0, err
	}
	now := time.Now().UnixMilli()
	for _, item := range b.Credentials {
		c := item.Credential
		if c.ID == "" {
			return 0, errors.New("missing credential identifier")
		}
		if _, ok := knownCredentials[c.ID]; ok {
			continue
		}
		if !c.IsKey {
			c.Certificate = ""
		}
		ref := ""
		if c.KeyID == "" {
			if len(item.Secret) == 0 {
				return 0, errors.New("missing credential secret")
			}
			if c.IsKey {
				signer, err := ssh.ParsePrivateKey(item.Secret)
				if err != nil || !bytes.Equal(bytes.TrimSpace(ssh.MarshalAuthorizedKey(signer.PublicKey())), bytes.TrimSpace([]byte(c.PublicKey))) {
					return 0, errors.New("invalid backed-up private key")
				}
				if c.Certificate != "" {
					cert, err := PrepareCertificate([]byte(c.Certificate), c.PublicKey)
					if err != nil {
						return 0, err
					}
					c.Certificate = cert
				}
			}
			ref = credentialRef(len(item.Secret))
			if err := stage(ref, item.Secret); err != nil {
				return 0, err
			}
		}
		knownCredentials[c.ID] = c
		record(`INSERT INTO credentials(id,name,is_key,username,key_id,public_key,certificate,secret_ref) VALUES(?,?,?,?,?,?,?,?)`, c.ID, c.Name, c.IsKey, c.Username, c.KeyID, c.PublicKey, c.Certificate, ref)
	}
	for _, item := range b.Credentials {
		if k := item.Credential.KeyID; k != "" && !knownCredentials[k].IsKey {
			return 0, errors.New("missing identity key")
		}
	}
	for _, item := range b.Proxies {
		p := item.Proxy
		if p.ID == "" || p.Name == "" || p.Address == "" || p.Port < 1 || p.Port > 65535 || (p.Protocol != "socks5" && p.Protocol != "http") {
			return 0, errors.New("invalid proxy")
		}
		if _, ok := knownProxies[p.ID]; ok {
			continue
		}
		ref := ""
		if len(item.Secret) > 0 {
			ref = proxySecretRef()
			if err := stage(ref, item.Secret); err != nil {
				return 0, err
			}
			p.HasPassword = true
		}
		updatedAt := cmp.Or(p.UpdatedAt, now)
		knownProxies[p.ID] = p
		record(`INSERT INTO proxies(id,name,protocol,address,port,username,secret_ref,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.Protocol, p.Address, p.Port, p.Username, ref, updatedAt)
	}
	for id, g := range b.Groups {
		if id == "" || g.ID != id {
			return 0, errors.New("invalid group identifier")
		}
		if _, ok := groups[id]; ok {
			continue
		}
		if g.CredentialID != "" && knownCredentials[g.CredentialID].ID == "" {
			return 0, errors.New("missing group credential")
		}
		if g.ProxyID != "" && knownProxies[g.ProxyID].ID == "" {
			return 0, errors.New("missing group proxy")
		}
		record(`INSERT INTO host_groups(id,name,parent,username,key_path,jump_id,credential_id,proxy_id,proxy_url,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, g.Name, g.Parent, g.Username, g.KeyPath, g.JumpID, g.CredentialID, g.ProxyID, g.ProxyURL, now)
		groups[id] = g
	}
	for id := range b.Groups {
		if _, err := groups.lineage(id); err != nil {
			return 0, err
		}
	}
	for _, item := range b.Hosts {
		h := item.Host
		if h.ID == "" || h.Address == "" || h.Port < 1 || h.Port > 65535 {
			return 0, errors.New("invalid host")
		}
		if knownHosts[h.ID] {
			continue
		}
		eff, err := groups.Effective(h)
		if err != nil {
			return 0, err
		}
		if (h.Auth == AuthCredential && knownCredentials[h.CredentialID].ID == "") ||
			(eff.Auth == AuthCredential && knownCredentials[eff.CredentialID].ID == "") {
			return 0, errors.New("missing host credential")
		}
		if (h.ProxyID != "" && knownProxies[h.ProxyID].ID == "") ||
			(eff.ProxyID != "" && knownProxies[eff.ProxyID].ID == "") {
			return 0, errors.New("missing host proxy")
		}
		if len(item.Secret) > 0 {
			ref := secretKey(h.ID)
			if changes != nil {
				ref = "host-sync:" + uuid.New().String()
				add(`INSERT INTO host_secret_refs(host_id,ref) VALUES(?,?)`, h.ID, ref)
			}
			if err := stage(ref, item.Secret); err != nil {
				return 0, err
			}
			add(`DELETE FROM retired_secrets WHERE ref=?`, ref)
		}
		record(`INSERT INTO hosts(id,label,address,port,username,auth_type,key_path,jump_id,group_id,credential_id,created_at,updated_at,tags,color,sort_order,proxy_url,proxy_id,proxy_via_jump,notes,startup_command,env,forward_agent)
   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET label=excluded.label,address=excluded.address,port=excluded.port,username=excluded.username,auth_type=excluded.auth_type,key_path=excluded.key_path,jump_id=excluded.jump_id,group_id=excluded.group_id,credential_id=excluded.credential_id,tags=excluded.tags,color=excluded.color,sort_order=excluded.sort_order,proxy_url=excluded.proxy_url,proxy_id=excluded.proxy_id,proxy_via_jump=excluded.proxy_via_jump,notes=excluded.notes,startup_command=excluded.startup_command,env=excluded.env,forward_agent=excluded.forward_agent,created_at=excluded.created_at,updated_at=excluded.updated_at,deleted=0 WHERE hosts.deleted=1`,
			h.ID, h.Label, h.Address, h.Port, h.Username, string(h.Auth), h.KeyPath, h.JumpID, h.GroupID, h.CredentialID, h.CreatedAt, h.UpdatedAt, h.Tags, h.Color, h.SortOrder, h.ProxyURL, h.ProxyID, h.ProxyViaJump, h.Notes, h.StartupCommand, h.Env, h.ForwardAgent)
		if h.ConnectionCount > 0 {
			add(`INSERT OR REPLACE INTO connection_stats(host_id,last_connected,connection_count) VALUES(?,?,?)`, h.ID, h.LastConnected, h.ConnectionCount)
		}
		knownHosts[h.ID] = true
	}
	for _, n := range b.Snippets {
		if n.ID == "" {
			return 0, errors.New("missing snippet identifier")
		}
		record(`INSERT INTO snippets(id,name,body,updated_at) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,body=excluded.body,updated_at=excluded.updated_at,deleted=0 WHERE snippets.deleted=1`, n.ID, n.Name, n.Body, now)
	}
	for _, r := range b.Forwards {
		if r.ID == "" || !knownHosts[r.HostID] {
			return 0, errors.New("invalid forward rule")
		}
		record(`INSERT INTO forwards(id,host_id,direction,listen,destination,auto_start) VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, r.ID, r.HostID, r.Direction, r.Listen, r.Destination, r.AutoStart)
	}
	for _, r := range changes {
		if r.Kind == "stats" && !r.Deleted {
			var stats syncedStats
			if err := json.Unmarshal(r.Value, &stats); err != nil {
				return 0, err
			}
			if !knownHosts[r.ID] || stats.ConnectionCount <= 0 {
				return 0, errors.New("invalid host statistics")
			}
			add(`INSERT INTO connection_stats VALUES(?,?,?)`, r.ID, stats.LastConnected, stats.ConnectionCount)
		}
	}
	for _, r := range changes {
		add(`INSERT OR REPLACE INTO sync_records(kind,id,updated_at,device,deleted) VALUES(?,?,?,?,?)`, r.Kind, r.ID, r.UpdatedAt, r.Device, r.Deleted)
	}
	results, err := s.db.Transaction(ctx, statements)
	if err != nil {
		return 0, err
	}
	for _, i := range records {
		count += int(results[i].Changes)
	}
	if len(changes) > 0 {
		return len(changes), s.cleanRetiredSecrets(context.WithoutCancel(ctx))
	}
	return count, nil
}
