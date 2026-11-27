package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/egoist/mygo"
)

const DirectProxy = "@direct-proxy"

const proxySchema = `CREATE TABLE IF NOT EXISTS proxies (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL COLLATE NOCASE UNIQUE,
 protocol TEXT NOT NULL,
 address TEXT NOT NULL,
 port INTEGER NOT NULL,
 username TEXT NOT NULL DEFAULT '',
 secret_ref TEXT NOT NULL DEFAULT '',
 updated_at INTEGER NOT NULL
)`

// Proxy is a reusable SOCKS5 or HTTP proxy profile whose optional password
// lives in the system Keychain rather than SQLite.
type Proxy struct {
	ID          string
	Name        string
	Protocol    string // "socks5" or "http"
	Address     string
	Port        int
	Username    string `json:",omitempty"`
	HasPassword bool   `json:",omitzero"`
	UpdatedAt   int64  `json:",omitzero"`
}

// URL formats protocol://address:port without credentials.
func (p Proxy) URL() string {
	proto := cmp.Or(strings.ToLower(strings.TrimSpace(p.Protocol)), "socks5")
	addr := strings.TrimSpace(p.Address)
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		addr = addr[1 : len(addr)-1]
	}
	port := cmp.Or(p.Port, 1080)
	return proto + "://" + net.JoinHostPort(addr, strconv.Itoa(port))
}

// Endpoint formats address:port for display.
func (p Proxy) Endpoint() string {
	addr := strings.TrimSpace(p.Address)
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		addr = addr[1 : len(addr)-1]
	}
	return net.JoinHostPort(addr, strconv.Itoa(cmp.Or(p.Port, 1080)))
}

func proxySecretRef() string {
	return "proxy:" + uuid.New().String()
}

func (s *Store) Proxies(ctx context.Context) ([]Proxy, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, protocol, address, port, username, secret_ref<>'', updated_at FROM proxies ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := make([]Proxy, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, Proxy{
			ID:          str(r[0]),
			Name:        str(r[1]),
			Protocol:    str(r[2]),
			Address:     str(r[3]),
			Port:        int(num(r[4])),
			Username:    str(r[5]),
			HasPassword: num(r[6]) != 0,
			UpdatedAt:   num(r[7]),
		})
	}
	return out, nil
}

// SaveProxy inserts or updates p. When replacement is nil, any existing
// Keychain password is kept; when non-nil, "" clears the password and a
// non-empty string rotates to a fresh Keychain entry atomically.
func (s *Store) SaveProxy(ctx context.Context, p Proxy, replacement *string) (Proxy, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	p.Name = strings.TrimSpace(p.Name)
	p.Protocol = strings.ToLower(strings.TrimSpace(p.Protocol))
	p.Address = strings.TrimSpace(p.Address)
	if strings.HasPrefix(p.Address, "[") && strings.HasSuffix(p.Address, "]") {
		p.Address = p.Address[1 : len(p.Address)-1]
	}
	p.Username = strings.TrimSpace(p.Username)
	if p.Name == "" {
		return p, errors.New("enter a proxy name")
	}
	if p.Protocol != "socks5" && p.Protocol != "http" {
		return p, errors.New("choose SOCKS5 or HTTP")
	}
	if p.Address == "" || strings.ContainsAny(p.Address, " \t\r\n/@") {
		return p, errors.New("enter a valid proxy host or IP address")
	}
	if p.Port < 1 || p.Port > 65535 {
		return p, errors.New("enter a proxy port from 1 to 65535")
	}
	if s.secrets == nil {
		return p, errors.New("keychain is unavailable")
	}
	var oldRef string
	if p.ID == "" {
		p.ID = uuid.New().String()
	} else {
		rows, err := s.db.Query(ctx, `SELECT secret_ref FROM proxies WHERE id=?`, p.ID)
		if err != nil {
			return p, err
		}
		if len(rows.Values) != 1 {
			return p, errors.New("proxy no longer exists")
		}
		oldRef = str(rows.Values[0][0])
	}
	ref := oldRef
	if p.Username == "" && replacement == nil {
		// Clearing username also clears any stored password.
		ref = ""
	}
	if replacement != nil {
		if *replacement == "" {
			ref = ""
		} else {
			if p.Username == "" {
				return p, errors.New("enter a proxy username when setting a proxy password")
			}
			ref = proxySecretRef()
			if _, err := s.db.Execute(ctx, `INSERT INTO retired_secrets(ref) VALUES(?)`, ref); err != nil {
				return p, err
			}
			if err := s.secrets.Set(ref, []byte(*replacement)); err != nil {
				return p, errors.Join(fmt.Errorf("save proxy password: %w", err), s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
			}
		}
	}
	p.HasPassword = ref != ""
	p.UpdatedAt = time.Now().UnixMilli()
	_, err := s.db.Execute(ctx, `INSERT INTO proxies(id, name, protocol, address, port, username, secret_ref, updated_at)
 VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name, protocol=excluded.protocol, address=excluded.address,
 port=excluded.port, username=excluded.username, secret_ref=excluded.secret_ref, updated_at=excluded.updated_at`,
		p.ID, p.Name, p.Protocol, p.Address, p.Port, p.Username, ref, p.UpdatedAt)
	if err != nil {
		if ref != "" && ref != oldRef {
			err = errors.Join(err, s.cleanRetiredSecrets(context.WithoutCancel(ctx)))
		}
		return p, err
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return p, errors.Join(ErrCredentialCleanup, err)
	}
	return p, nil
}

func (s *Store) DeleteProxy(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return errors.New("keychain is unavailable")
	}
	result, err := s.db.Execute(ctx, `DELETE FROM proxies WHERE id=?
 AND NOT EXISTS(SELECT 1 FROM hosts WHERE deleted=0 AND proxy_id=?)
 AND NOT EXISTS(SELECT 1 FROM host_groups WHERE proxy_id=?)`, id, id, id)
	if err != nil {
		return err
	}
	if result.Changes == 0 {
		return errors.New("proxy is in use by a host or group, or no longer exists")
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return errors.Join(ErrCredentialCleanup, err)
	}
	return nil
}

// ProxyLogin resolves a saved proxy's URL and optional Keychain credentials.
func (s *Store) ProxyLogin(ctx context.Context, id string) (proxyURL, username, password string, err error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	rows, err := s.db.Query(ctx, `SELECT protocol, address, port, username, secret_ref FROM proxies WHERE id=?`, id)
	if err != nil {
		return "", "", "", err
	}
	if len(rows.Values) != 1 || s.secrets == nil {
		return "", "", "", errors.New("proxy unavailable")
	}
	r := rows.Values[0]
	p := Proxy{Protocol: str(r[0]), Address: str(r[1]), Port: int(num(r[2])), Username: str(r[3])}
	ref := str(r[4])
	if ref != "" {
		sec, err := s.secrets.Get(ref)
		if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return "", "", "", err
		}
		password = string(sec)
	}
	return p.URL(), p.Username, password, nil
}

// ProxySecret returns the stored password for id ("" if none).
func (s *Store) ProxySecret(ctx context.Context, id string) (string, error) {
	_, _, pw, err := s.ProxyLogin(ctx, id)
	return pw, err
}
