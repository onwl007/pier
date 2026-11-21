package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

// ErrCredentialCleanup means the metadata change committed, and the old
// Keychain entry will be removed the next time the library opens.
var ErrCredentialCleanup = errors.New("credential saved or removed; keychain cleanup pending")

// Serialize changes to portable records and Keychain across open handles.
var dataMu sync.Mutex

const AuthCredential AuthType = "credential"
const credentialSchema = `CREATE TABLE IF NOT EXISTS credentials (
 id TEXT PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE, is_key INTEGER NOT NULL,
 username TEXT NOT NULL, key_id TEXT NOT NULL, public_key TEXT NOT NULL, secret_ref TEXT NOT NULL)`

type Credential struct {
	ID, Name, Username, KeyID, PublicKey string
	IsKey                                bool
}

// PreparePrivateKey decodes an imported key once. Only the public half is
// stored in SQLite; the normalized private bytes belong in the Keychain.
func PreparePrivateKey(data []byte, passphrase string) (private []byte, public string, err error) {
	key, err := ssh.ParseRawPrivateKey(data)
	if _, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		key, err = ssh.ParseRawPrivateKeyWithPassphrase(data, []byte(passphrase))
	}
	if err != nil {
		return nil, "", err
	}
	return encodePrivateKey(key)
}

func GenerateKey() (private []byte, public string, err error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	return encodePrivateKey(key)
}

func encodePrivateKey(key any) (private []byte, public string, err error) {
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(block), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func (s *Store) Credentials(ctx context.Context) ([]Credential, error) {
	rows, err := s.db.Query(ctx, `SELECT id,name,username,key_id,public_key,is_key FROM credentials ORDER BY name`)
	if err != nil {
		return nil, err
	}
	items := make([]Credential, 0, len(rows.Values))
	for _, r := range rows.Values {
		items = append(items, Credential{ID: str(r[0]), Name: str(r[1]), Username: str(r[2]), KeyID: str(r[3]), PublicKey: str(r[4]), IsKey: num(r[5]) != 0})
	}
	return items, nil
}

// SaveCredential keeps the existing secret when replacement is nil. A fresh
// Keychain reference is published only after its secret was written.
func (s *Store) SaveCredential(ctx context.Context, c Credential, replacement []byte) (Credential, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	c.Name = strings.TrimSpace(c.Name)
	c.Username = strings.TrimSpace(c.Username)
	if c.Name == "" {
		return c, errors.New("enter a name")
	}
	if c.IsKey && c.KeyID != "" {
		return c, errors.New("a key cannot reference another key")
	}
	if s.secrets == nil {
		return c, errors.New("keychain is unavailable")
	}
	var oldRef string
	if c.ID == "" {
		c.ID = uuid.New().String()
	} else {
		rows, err := s.db.Query(ctx, `SELECT secret_ref,is_key FROM credentials WHERE id=?`, c.ID)
		if err != nil {
			return c, err
		}
		if len(rows.Values) != 1 || (num(rows.Values[0][1]) != 0) != c.IsKey {
			return c, errors.New("credential no longer exists or has changed type")
		}
		oldRef = str(rows.Values[0][0])
	}
	ref := oldRef
	if c.KeyID != "" {
		ref = ""
	} else if len(replacement) > 0 {
		if len(replacement) > maxBackupSize {
			return c, errors.New("credential exceeds backup size limit")
		}
		ref = credentialRef(len(replacement))
		// Record a pending write before touching Keychain. The database
		// removes the marker atomically when the credential adopts this ref.
		if _, err := s.db.Execute(ctx, `INSERT INTO retired_secrets(ref) VALUES(?)`, ref); err != nil {
			return c, err
		}
		if err := s.secrets.Set(ref, replacement); err != nil {
			return c, errors.Join(err, s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
		}
	} else if ref == "" {
		return c, errors.New("supply a password or a private key")
	}
	result, err := s.db.Execute(ctx, `INSERT INTO credentials(id,name,is_key,username,key_id,public_key,secret_ref)
 SELECT ?,?,?,?,?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM credentials WHERE id=? AND is_key=1)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,username=excluded.username,key_id=excluded.key_id,
 public_key=excluded.public_key,secret_ref=excluded.secret_ref`, c.ID, c.Name, c.IsKey, c.Username, c.KeyID, c.PublicKey, ref, c.KeyID, c.KeyID)
	if err == nil && result.Changes == 0 {
		err = errors.New("selected key no longer exists")
	}
	if err != nil {
		if ref != "" && ref != oldRef {
			err = errors.Join(err, s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
		}
		return c, err
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return c, errors.Join(ErrCredentialCleanup, err)
	}
	return c, nil
}

func (s *Store) RetryCredentialCleanup(ctx context.Context) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return nil
	}
	return s.cleanRetiredSecrets(ctx)
}

func (s *Store) cleanRetiredSecrets(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT ref FROM retired_secrets`)
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		ref := str(r[0])
		if err := s.secrets.Delete(ref); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return err
		}
		if _, err := s.db.Execute(ctx, `DELETE FROM retired_secrets WHERE ref=?`, ref); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteCredential(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return errors.New("keychain is unavailable")
	}
	result, err := s.db.Execute(ctx, `DELETE FROM credentials WHERE id=? AND NOT EXISTS(SELECT 1 FROM credentials WHERE key_id=?)
 AND NOT EXISTS(SELECT 1 FROM hosts WHERE deleted=0 AND credential_id=?)`, id, id, id)
	if err != nil {
		return err
	}
	if result.Changes == 0 {
		return errors.New("credential is in use or no longer exists")
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return errors.Join(ErrCredentialCleanup, err)
	}
	return nil
}

func (s *Store) CredentialLogin(ctx context.Context, id string) (username string, password string, signer ssh.Signer, err error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	rows, err := s.db.Query(ctx, `SELECT c.username, CASE WHEN c.key_id='' THEN c.secret_ref ELSE k.secret_ref END,
 c.is_key OR c.key_id<>'' FROM credentials c LEFT JOIN credentials k ON k.id=c.key_id WHERE c.id=?`, id)
	if err != nil {
		return "", "", nil, err
	}
	if len(rows.Values) != 1 || s.secrets == nil {
		return "", "", nil, errors.New("credential unavailable")
	}
	r := rows.Values[0]
	data, err := s.secrets.Get(str(r[1]))
	if err != nil {
		return "", "", nil, err
	}
	if num(r[2]) == 0 {
		return str(r[0]), string(data), nil, nil
	}
	signer, err = ssh.ParsePrivateKey(data)
	return str(r[0]), "", signer, err
}

func (s *Store) migrate(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `PRAGMA table_info(hosts)`)
	if err != nil {
		return err
	}
	for column, definition := range map[string]string{
		"credential_id":   "TEXT NOT NULL DEFAULT ''",
		"tags":            "TEXT NOT NULL DEFAULT ''",
		"color":           "TEXT NOT NULL DEFAULT ''",
		"proxy_url":       "TEXT NOT NULL DEFAULT ''",
		"sort_order":      "INTEGER NOT NULL DEFAULT 0",
		"notes":           "TEXT NOT NULL DEFAULT ''",
		"startup_command": "TEXT NOT NULL DEFAULT ''",
		"env":             "TEXT NOT NULL DEFAULT ''",
	} {
		if slices.ContainsFunc(rows.Values, func(row []any) bool { return str(row[1]) == column }) {
			continue
		}
		if _, err = s.db.Execute(ctx, "ALTER TABLE hosts ADD COLUMN "+column+" "+definition); err != nil {
			return err
		}
	}
	for _, stmt := range []string{credentialSchema, `CREATE TABLE IF NOT EXISTS retired_secrets(ref TEXT PRIMARY KEY)`,
		`CREATE TRIGGER IF NOT EXISTS adopt_new_secret AFTER INSERT ON credentials BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS adopt_rotated_secret AFTER UPDATE OF secret_ref ON credentials BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS rotate_credential AFTER UPDATE OF secret_ref ON credentials WHEN old.secret_ref<>'' AND old.secret_ref<>new.secret_ref BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`,
		`CREATE TRIGGER IF NOT EXISTS remove_credential AFTER DELETE ON credentials WHEN old.secret_ref<>'' BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`} {
		if _, err = s.db.Execute(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
