package store

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const syncMagic = "PierSync\x01"
const syncExtension = ".mgtsync"

type syncRecord struct {
	recordID
	recordStamp
	Value jsontext.Value `json:",omitempty"`
}

type syncFile struct {
	Device  string
	Records []syncRecord
}

type syncedStats struct{ LastConnected, ConnectionCount int64 }

func (s *Store) localSyncFile(ctx context.Context) (syncFile, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	return s.localSyncFileLocked(ctx)
}

func (s *Store) localSyncFileLocked(ctx context.Context) (syncFile, error) {
	var f syncFile
	device, err := s.db.Query(ctx, `SELECT id FROM sync_device WHERE singleton=1`)
	if err != nil {
		return f, err
	}
	f.Device = str(device.Values[0][0])
	stamps, err := s.recordStamps(ctx)
	if err != nil {
		return f, err
	}
	b, err := s.snapshotLocked(ctx)
	if err != nil {
		return f, err
	}
	values := map[recordID]any{}
	for _, h := range b.Hosts {
		if h.Host.ConnectionCount > 0 {
			values[recordID{"stats", h.Host.ID}] = syncedStats{h.Host.LastConnected, h.Host.ConnectionCount}
		}
		h.Host.LastConnected, h.Host.ConnectionCount = 0, 0
		values[recordID{"host", h.Host.ID}] = h
	}
	for id, g := range b.Groups {
		values[recordID{"group", id}] = g
	}
	for _, c := range b.Credentials {
		values[recordID{"credential", c.Credential.ID}] = c
	}
	for _, p := range b.Proxies {
		values[recordID{"proxy", p.Proxy.ID}] = p
	}
	for _, n := range b.Snippets {
		values[recordID{"snippet", n.ID}] = n
	}
	for _, r := range b.Forwards {
		values[recordID{"forward", r.ID}] = r
	}
	for key, stamp := range stamps {
		r := syncRecord{recordID: key, recordStamp: stamp}
		if !stamp.Deleted {
			v, ok := values[key]
			if !ok {
				return f, fmt.Errorf("missing live %s %q", key.Kind, key.ID)
			}
			r.Value, err = json.Marshal(v)
			if err != nil {
				return f, err
			}
			delete(values, key)
		}
		f.Records = append(f.Records, r)
	}
	if len(values) != 0 {
		return f, errors.New("local records missing sync metadata")
	}
	slices.SortFunc(f.Records, func(a, b syncRecord) int { return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.ID, b.ID)) })
	return f, nil
}

// Keep each device's snapshot separate. Concurrent writers never replace
// another device's changes, even when the directory is replicated offline.
func readSyncFolder(ctx context.Context, dir, password string) (map[recordID]syncRecord, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	merged := map[recordID]syncRecord{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), syncExtension+".icloud") {
			return nil, fmt.Errorf("download %s in iCloud Drive before syncing", strings.TrimSuffix(strings.TrimPrefix(e.Name(), "."), ".icloud"))
		}
		if !strings.HasSuffix(e.Name(), syncExtension) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("expected a regular sync file: %s", e.Name())
		}
		var f syncFile
		if err := readEncrypted(filepath.Join(dir, e.Name()), password, syncMagic, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if f.Device == "" {
			return nil, errors.New("missing device ID")
		}
		if err := mergeSyncRecords(merged, f.Records); err != nil {
			return nil, err
		}
	}
	return merged, nil
}

func mergeSyncRecords(merged map[recordID]syncRecord, records []syncRecord) error {
	for _, r := range records {
		switch r.Kind {
		case "host", "group", "credential", "proxy", "snippet", "forward", "stats":
		default:
			return fmt.Errorf("unknown sync record kind %q", r.Kind)
		}
		if r.ID == "" || r.Device == "" || r.UpdatedAt <= 0 || r.Deleted != (len(r.Value) == 0) {
			return errors.New("invalid sync record")
		}
		old, ok := merged[r.recordID]
		switch version := r.recordStamp.compare(old.recordStamp); {
		case !ok || version > 0:
			merged[r.recordID] = r
		case version == 0 && (r.Deleted != old.Deleted || !bytes.Equal(r.Value, old.Value)):
			return fmt.Errorf("conflicting copies of version %d of %s %q", r.UpdatedAt, r.Kind, r.ID)
		}
	}
	return nil
}
