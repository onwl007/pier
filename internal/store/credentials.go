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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Supported key generation algorithms.
const (
	KeyAlgoEd25519   = "ed25519"
	KeyAlgoRSA4096   = "rsa-4096"
	KeyAlgoRSA2048   = "rsa-2048"
	KeyAlgoECDSAP256 = "ecdsa-p256"
	KeyAlgoECDSAP384 = "ecdsa-p384"
)

// ErrCredentialCleanup means the metadata change committed, and the old
// Keychain entry will be removed the next time the library opens.
var ErrCredentialCleanup = errors.New("credential saved or removed; keychain cleanup pending")

// Serialize changes to portable records and Keychain across open handles.
var dataMu sync.Mutex

const AuthCredential AuthType = "credential"
const credentialSchema = `CREATE TABLE IF NOT EXISTS credentials (
 id TEXT PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE, is_key INTEGER NOT NULL,
 username TEXT NOT NULL, key_id TEXT NOT NULL, public_key TEXT NOT NULL, certificate TEXT NOT NULL DEFAULT '', secret_ref TEXT NOT NULL)`

type Credential struct {
	ID, Name, Username, KeyID, PublicKey string
	Certificate                          string `json:",omitempty"`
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

// PrepareCertificate validates an OpenSSH user certificate (*-cert.pub) and
// verifies that its embedded public key matches publicKey.
func PrepareCertificate(certData []byte, publicKey string) (string, error) {
	trimmed := bytes.TrimSpace(certData)
	if len(trimmed) == 0 {
		return "", nil
	}
	pub, _, _, rest, err := ssh.ParseAuthorizedKey(trimmed)
	if err != nil {
		return "", errors.New("invalid OpenSSH certificate")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return "", errors.New("choose a single OpenSSH certificate")
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return "", errors.New("file is a public key, not an OpenSSH certificate")
	}
	expected, _, _, _, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	if err != nil {
		return "", errors.New("invalid key public half")
	}
	if !bytes.Equal(cert.Key.Marshal(), expected.Marshal()) {
		return "", errors.New("certificate does not match this private key")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert))), nil
}

func GenerateKey() (private []byte, public string, err error) {
	return GenerateKeyWithAlgorithm(KeyAlgoEd25519)
}

func GenerateKeyWithAlgorithm(algo string) (private []byte, public string, err error) {
	var raw any
	switch algo {
	case "", KeyAlgoEd25519:
		_, raw, err = ed25519.GenerateKey(rand.Reader)
	case KeyAlgoRSA4096:
		raw, err = rsa.GenerateKey(rand.Reader, 4096)
	case KeyAlgoRSA2048:
		raw, err = rsa.GenerateKey(rand.Reader, 2048)
	case KeyAlgoECDSAP256:
		raw, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case KeyAlgoECDSAP384:
		raw, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	default:
		return nil, "", errors.New("unsupported key algorithm")
	}
	if err != nil {
		return nil, "", err
	}
	return encodePrivateKey(raw)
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
	rows, err := s.db.Query(ctx, `SELECT id,name,username,key_id,public_key,certificate,is_key FROM credentials ORDER BY name`)
	if err != nil {
		return nil, err
	}
	items := make([]Credential, 0, len(rows.Values))
	for _, r := range rows.Values {
		items = append(items, Credential{
			ID: str(r[0]), Name: str(r[1]), Username: str(r[2]), KeyID: str(r[3]),
			PublicKey: str(r[4]), Certificate: str(r[5]), IsKey: num(r[6]) != 0,
		})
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
	c.Certificate = strings.TrimSpace(c.Certificate)
	if c.Name == "" {
		return c, errors.New("enter a name")
	}
	if c.IsKey && c.KeyID != "" {
		return c, errors.New("a key cannot reference another key")
	}
	if !c.IsKey {
		c.Certificate = ""
	}
	if s.secrets == nil {
		return c, errors.New("keychain is unavailable")
	}
	var oldRef string
	if c.ID == "" {
		c.ID = uuid.New().String()
	} else {
		rows, err := s.db.Query(ctx, `SELECT secret_ref,is_key,public_key FROM credentials WHERE id=?`, c.ID)
		if err != nil {
			return c, err
		}
		if len(rows.Values) != 1 || (num(rows.Values[0][1]) != 0) != c.IsKey {
			return c, errors.New("credential no longer exists or has changed type")
		}
		oldRef = str(rows.Values[0][0])
		if c.IsKey && c.PublicKey == "" {
			c.PublicKey = str(rows.Values[0][2])
		}
	}
	if c.IsKey && c.Certificate != "" {
		cert, err := PrepareCertificate([]byte(c.Certificate), c.PublicKey)
		if err != nil {
			return c, err
		}
		c.Certificate = cert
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
	result, err := s.db.Execute(ctx, `INSERT INTO credentials(id,name,is_key,username,key_id,public_key,certificate,secret_ref)
 SELECT ?,?,?,?,?,?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM credentials WHERE id=? AND is_key=1)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,username=excluded.username,key_id=excluded.key_id,
 public_key=excluded.public_key,certificate=excluded.certificate,secret_ref=excluded.secret_ref`,
		c.ID, c.Name, c.IsKey, c.Username, c.KeyID, c.PublicKey, c.Certificate, ref, c.KeyID, c.KeyID)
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
 AND NOT EXISTS(SELECT 1 FROM hosts WHERE deleted=0 AND credential_id=?)
 AND NOT EXISTS(SELECT 1 FROM host_groups WHERE credential_id=?)`, id, id, id, id)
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
 c.is_key OR c.key_id<>'', CASE WHEN c.key_id='' THEN c.certificate ELSE COALESCE(k.certificate,'') END
 FROM credentials c LEFT JOIN credentials k ON k.id=c.key_id WHERE c.id=?`, id)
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
	if err != nil {
		return "", "", nil, err
	}
	if certText := str(r[3]); certText != "" {
		pub, _, _, _, certErr := ssh.ParseAuthorizedKey([]byte(certText))
		if certErr != nil {
			return "", "", nil, certErr
		}
		cert, ok := pub.(*ssh.Certificate)
		if !ok {
			return "", "", nil, errors.New("invalid stored OpenSSH certificate")
		}
		signer, err = ssh.NewCertSigner(cert, signer)
	}
	return str(r[0]), "", signer, err
}

// CredentialSecret returns the raw secret material (private key PEM or password)
// stored in the Keychain for id. Identities backed by a linked key have no own secret.
func (s *Store) CredentialSecret(ctx context.Context, id string) (secret []byte, isKey bool, err error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return nil, false, errors.New("keychain is unavailable")
	}
	rows, err := s.db.Query(ctx, `SELECT secret_ref, is_key, key_id FROM credentials WHERE id=?`, id)
	if err != nil {
		return nil, false, err
	}
	if len(rows.Values) != 1 {
		return nil, false, errors.New("credential unavailable")
	}
	r := rows.Values[0]
	if str(r[2]) != "" {
		return nil, false, errors.New("identity authenticates with a linked key")
	}
	data, err := s.secrets.Get(str(r[0]))
	if err != nil {
		return nil, false, err
	}
	return bytes.Clone(data), num(r[1]) != 0, nil
}

// ExportPrivateKeyFile writes normalized PEM private key bytes atomically with 0600 permissions.
func ExportPrivateKeyFile(path string, pemBytes []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".pier-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(pemBytes); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type readOnlyAgent struct {
	agent.ExtendedAgent
}

var errReadOnlyAgent = errors.New("keychain SSH agent is read-only")

func (readOnlyAgent) Add(agent.AddedKey) error    { return errReadOnlyAgent }
func (readOnlyAgent) Remove(ssh.PublicKey) error  { return errReadOnlyAgent }
func (readOnlyAgent) RemoveAll() error            { return errReadOnlyAgent }
func (readOnlyAgent) Lock([]byte) error           { return errReadOnlyAgent }
func (readOnlyAgent) Unlock([]byte) error         { return errReadOnlyAgent }

// KeychainAgent constructs a read-only in-memory SSH agent populated with keys
// stored in the Keychain, placing preferredCredentialID (or its linked key) first.
// It returns (nil, nil) when no private keys are stored in the Keychain.
func (s *Store) KeychainAgent(ctx context.Context, preferredCredentialID string) (agent.Agent, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return nil, errors.New("keychain is unavailable")
	}
	preferredKeyID := preferredCredentialID
	if preferredCredentialID != "" {
		rows, err := s.db.Query(ctx, `SELECT CASE WHEN is_key=1 THEN id ELSE key_id END FROM credentials WHERE id=?`, preferredCredentialID)
		if err == nil && len(rows.Values) == 1 {
			preferredKeyID = str(rows.Values[0][0])
		}
	}
	rows, err := s.db.Query(ctx, `SELECT id, name, certificate, secret_ref FROM credentials WHERE is_key=1 ORDER BY CASE WHEN id=? THEN 0 ELSE 1 END, name`, preferredKeyID)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, nil
	}
	ring := agent.NewKeyring()
	added := 0
	for _, r := range rows.Values {
		data, err := s.secrets.Get(str(r[3]))
		if err != nil {
			return nil, err
		}
		raw, err := ssh.ParseRawPrivateKey(data)
		if err != nil {
			return nil, err
		}
		if pk, ok := raw.(*ed25519.PrivateKey); ok {
			raw = *pk
		}
		entry := agent.AddedKey{PrivateKey: raw, Comment: str(r[1])}
		if certText := str(r[2]); certText != "" {
			if pub, _, _, _, certErr := ssh.ParseAuthorizedKey([]byte(certText)); certErr == nil {
				if cert, ok := pub.(*ssh.Certificate); ok {
					entry.Certificate = cert
				}
			}
		}
		if err := ring.Add(entry); err != nil {
			return nil, err
		}
		added++
	}
	if added == 0 {
		return nil, nil
	}
	ext, ok := ring.(agent.ExtendedAgent)
	if !ok {
		return ring, nil
	}
	return readOnlyAgent{ext}, nil
}

func (s *Store) ensureColumns(ctx context.Context, table string, cols map[string]string) error {
	rows, err := s.db.Query(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return err
	}
	for column, definition := range cols {
		if slices.ContainsFunc(rows.Values, func(row []any) bool { return str(row[1]) == column }) {
			continue
		}
		if _, err = s.db.Execute(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+definition); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrate(ctx context.Context) error {
	if err := s.ensureColumns(ctx, "hosts", map[string]string{
		"credential_id":   "TEXT NOT NULL DEFAULT ''",
		"tags":            "TEXT NOT NULL DEFAULT ''",
		"color":           "TEXT NOT NULL DEFAULT ''",
		"proxy_url":       "TEXT NOT NULL DEFAULT ''",
		"proxy_id":        "TEXT NOT NULL DEFAULT ''",
		"proxy_via_jump":  "INTEGER NOT NULL DEFAULT 0",
		"sort_order":      "INTEGER NOT NULL DEFAULT 0",
		"notes":           "TEXT NOT NULL DEFAULT ''",
		"startup_command": "TEXT NOT NULL DEFAULT ''",
		"env":             "TEXT NOT NULL DEFAULT ''",
		"forward_agent":   "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		return err
	}
	for _, stmt := range []string{
		credentialSchema,
		proxySchema,
		`CREATE TABLE IF NOT EXISTS retired_secrets(ref TEXT PRIMARY KEY)`,
		`CREATE TRIGGER IF NOT EXISTS adopt_new_secret AFTER INSERT ON credentials BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS adopt_rotated_secret AFTER UPDATE OF secret_ref ON credentials BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS rotate_credential AFTER UPDATE OF secret_ref ON credentials WHEN old.secret_ref<>'' AND old.secret_ref<>new.secret_ref BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`,
		`CREATE TRIGGER IF NOT EXISTS remove_credential AFTER DELETE ON credentials WHEN old.secret_ref<>'' BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`,
		`CREATE TRIGGER IF NOT EXISTS adopt_new_proxy_secret AFTER INSERT ON proxies WHEN new.secret_ref<>'' BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS adopt_rotated_proxy_secret AFTER UPDATE OF secret_ref ON proxies WHEN new.secret_ref<>'' BEGIN DELETE FROM retired_secrets WHERE ref=new.secret_ref; END`,
		`CREATE TRIGGER IF NOT EXISTS rotate_proxy_secret AFTER UPDATE OF secret_ref ON proxies WHEN old.secret_ref<>'' AND old.secret_ref<>new.secret_ref BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`,
		`CREATE TRIGGER IF NOT EXISTS remove_proxy_secret AFTER DELETE ON proxies WHEN old.secret_ref<>'' BEGIN INSERT OR IGNORE INTO retired_secrets VALUES(old.secret_ref); END`,
	} {
		if _, err := s.db.Execute(ctx, stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumns(ctx, "credentials", map[string]string{
		"certificate": "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	return s.ensureColumns(ctx, "host_groups", map[string]string{
		"credential_id": "TEXT NOT NULL DEFAULT ''",
		"proxy_id":      "TEXT NOT NULL DEFAULT ''",
		"proxy_url":     "TEXT NOT NULL DEFAULT ''",
	})
}
