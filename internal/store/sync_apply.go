package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
)

const syncDirectorySchema = `CREATE TABLE IF NOT EXISTS sync_directory(singleton INTEGER PRIMARY KEY CHECK(singleton=1),path TEXT NOT NULL)`

func (s *Store) SyncDirectory(ctx context.Context) (string, error) {
	rows, err := s.db.Query(ctx, `SELECT path FROM sync_directory WHERE singleton=1`)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return str(rows.Values[0][0]), nil
}

const hostRefsSchema = `CREATE TABLE IF NOT EXISTS host_secret_refs(host_id TEXT PRIMARY KEY,ref TEXT NOT NULL UNIQUE)`

func (s *Store) hostSecretRef(ctx context.Context, id string) (string, error) {
	rows, err := s.db.Query(ctx, `SELECT ref FROM host_secret_refs WHERE host_id=?`, id)
	if err != nil {
		return "", err
	}
	if len(rows.Values) == 0 {
		return secretKey(id), nil
	}
	return str(rows.Values[0][0]), nil
}

func (s *Store) hostSecret(ctx context.Context, id string) ([]byte, error) {
	ref, err := s.hostSecretRef(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.secrets.Get(ref)
}

func decodeChanges(changes []syncRecord) (backupData, error) {
	b := backupData{Groups: Groups{}}
	for _, r := range changes {
		if r.Deleted {
			continue
		}
		var id string
		var err error
		switch r.Kind {
		case "host":
			var item backupHost
			err = json.Unmarshal(r.Value, &item)
			id = item.Host.ID
			item.Host.ConnectionCount, item.Host.LastConnected = 0, 0
			b.Hosts = append(b.Hosts, item)
		case "group":
			var g Group
			err = json.Unmarshal(r.Value, &g)
			id = g.ID
			b.Groups[id] = g
		case "credential":
			var c backupCredential
			err = json.Unmarshal(r.Value, &c)
			id = c.Credential.ID
			b.Credentials = append(b.Credentials, c)
		case "proxy":
			var p backupProxy
			err = json.Unmarshal(r.Value, &p)
			id = p.Proxy.ID
			b.Proxies = append(b.Proxies, p)
		case "forward":
			var f ForwardRule
			err = json.Unmarshal(r.Value, &f)
			id = f.ID
			b.Forwards = append(b.Forwards, f)
		case "snippet":
			var n Snippet
			err = json.Unmarshal(r.Value, &n)
			id = n.ID
			b.Snippets = append(b.Snippets, n)
		case "stats":
			continue
		}
		if err != nil {
			return b, err
		}
		if id != r.ID {
			return b, fmt.Errorf("mismatched %s identifier", r.Kind)
		}
	}
	return b, nil
}

// Concurrent edits to different records can break a relationship even
// when both devices were individually valid. Reject those merges before
// touching local data, and name the record the user can correct.
func validateSyncLinks(records map[recordID]syncRecord) error {
	b, err := decodeChanges(slices.Collect(maps.Values(records)))
	if err != nil {
		return err
	}
	keys := map[string]Credential{}
	for _, item := range b.Credentials {
		keys[item.Credential.ID] = item.Credential
	}
	proxies := map[string]Proxy{}
	for _, item := range b.Proxies {
		proxies[item.Proxy.ID] = item.Proxy
	}
	liveHosts := make([]Host, 0, len(b.Hosts))
	for _, item := range b.Hosts {
		liveHosts = append(liveHosts, item.Host)
	}
	for _, item := range b.Credentials {
		c := item.Credential
		if c.KeyID != "" && !keys[c.KeyID].IsKey {
			return fmt.Errorf("identity %q references a missing key", c.Name)
		}
	}
	for id, g := range b.Groups {
		if _, err := b.Groups.lineage(id); err != nil {
			return fmt.Errorf("group %q: %w", g.Name, err)
		}
		if g.CredentialID != "" && keys[g.CredentialID].ID == "" {
			return fmt.Errorf("group %q references a missing credential", g.Name)
		}
		if g.ProxyID != "" && proxies[g.ProxyID].ID == "" {
			return fmt.Errorf("group %q references a missing proxy", g.Name)
		}
	}
	for _, item := range b.Hosts {
		h := item.Host
		eff, err := b.Groups.Effective(h)
		if err != nil {
			return fmt.Errorf("host %q: %w", h.Title(), err)
		}
		if _, _, err := b.Groups.Route(liveHosts, h); err != nil {
			return fmt.Errorf("host %q: %w", h.Title(), err)
		}
		if h.Auth == AuthCredential && keys[h.CredentialID].ID == "" {
			return fmt.Errorf("host %q references a missing credential", h.Title())
		}
		if (h.ProxyID != "" && proxies[h.ProxyID].ID == "") || (eff.ProxyID != "" && proxies[eff.ProxyID].ID == "") {
			return fmt.Errorf("host %q references a missing proxy", h.Title())
		}
	}
	return nil
}

// A forward created offline, or newer statistics, cannot outlive its
// deleted host. Derive the same tombstone on each peer before import.
func resolveDeletedHostChildren(records map[recordID]syncRecord) error {
	for id, r := range records {
		if r.Deleted {
			continue
		}
		hostID := r.ID
		switch r.Kind {
		case "forward":
			var f ForwardRule
			if err := json.Unmarshal(r.Value, &f); err != nil {
				return err
			}
			hostID = f.HostID
		case "stats":
		default:
			continue
		}
		parent, ok := records[recordID{"host", hostID}]
		if !ok {
			return fmt.Errorf("missing host for %s %q", r.Kind, r.ID)
		}
		if parent.Deleted {
			if parent.recordStamp.compare(r.recordStamp) > 0 {
				r.recordStamp = parent.recordStamp
			}
			r.UpdatedAt++
			r.Deleted = true
			r.Value = nil
			records[id] = r
		}
	}
	return nil
}

// SyncFolder reconciles this database with the authenticated snapshots in
// dir. Only this installation's file is replaced. A failed publish is safe
// to retry because incoming records retain their originating versions.
func (s *Store) SyncFolder(ctx context.Context, dir, password string) (int, error) {
	if password == "" {
		return 0, errors.New("enter a sync password")
	}
	merged, err := readSyncFolder(ctx, dir, password)
	if err != nil {
		return 0, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	if s.secrets == nil {
		return 0, errors.New("keychain is unavailable")
	}
	if err := s.cleanRetiredSecrets(ctx); err != nil {
		return 0, err
	}
	local, err := s.localSyncFileLocked(ctx)
	if err != nil {
		return 0, err
	}
	if err := mergeSyncRecords(merged, local.Records); err != nil {
		return 0, err
	}
	if err := resolveDeletedHostChildren(merged); err != nil {
		return 0, err
	}
	versions := make(map[recordID]recordStamp, len(local.Records))
	for _, r := range local.Records {
		versions[r.recordID] = r.recordStamp
	}
	var changes []syncRecord
	for key, r := range merged {
		if r.recordStamp.compare(versions[key]) > 0 {
			changes = append(changes, r)
		}
	}
	if len(changes) > 0 {
		if err := validateSyncLinks(merged); err != nil {
			return 0, err
		}
		data, err := decodeChanges(changes)
		if err != nil {
			return 0, err
		}
		if _, err = s.importRecordsLocked(ctx, data, changes); err != nil {
			return 0, err
		}
	}
	local.Records = local.Records[:0]
	for _, r := range merged {
		local.Records = append(local.Records, r)
	}
	err = writeEncrypted(ctx, filepath.Join(dir, local.Device+syncExtension), password, syncMagic, local)
	if err == nil {
		_, err = s.db.Execute(ctx, `INSERT OR REPLACE INTO sync_directory VALUES(1,?)`, dir)
	}
	return len(changes), err
}
