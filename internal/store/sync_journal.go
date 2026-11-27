package store

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"uuid"

	"github.com/egoist/mygo/plugins/sqlite"
)

// A database owns one device ID. Record stamps survive removal of the
// source row, so an offline device can learn that a record was deleted.
type recordStamp struct {
	UpdatedAt int64
	Device    string
	Deleted   bool
}

// compare breaks a simultaneous edit deterministically by device ID.
func (r recordStamp) compare(other recordStamp) int {
	return cmp.Or(cmp.Compare(r.UpdatedAt, other.UpdatedAt), strings.Compare(r.Device, other.Device))
}

type recordID struct{ Kind, ID string }

func (s *Store) recordStamps(ctx context.Context) (map[recordID]recordStamp, error) {
	rows, err := s.db.Query(ctx, `SELECT kind,id,updated_at,device,deleted FROM sync_records`)
	if err != nil {
		return nil, err
	}
	out := make(map[recordID]recordStamp, len(rows.Values))
	for _, r := range rows.Values {
		out[recordID{str(r[0]), str(r[1])}] = recordStamp{num(r[2]), str(r[3]), num(r[4]) != 0}
	}
	return out, nil
}

// Install the identity, initial inventory, and change triggers atomically.
// Later writes through any connection update the stamp in the same SQLite
// transaction, including changes made by restore and group operations.
func (s *Store) initSyncJournal(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name='sync_records'`)
	if err != nil {
		return err
	}
	alreadyInitialized := len(rows.Values) > 0
	const device = "(SELECT id FROM sync_device WHERE singleton=1)"
	const now = "CAST(unixepoch('subsec')*1000 AS INTEGER)"
	type trackedTable struct{ kind, name, id, modified, deleted string }
	allTables := []trackedTable{
		{"host", "hosts", "id", "updated_at", "deleted"},
		{"group", "host_groups", "id", "updated_at", "0"},
		{"credential", "credentials", "id", "1", "0"},
		{"proxy", "proxies", "id", "updated_at", "0"},
		{"snippet", "snippets", "id", "updated_at", "deleted"},
		{"forward", "forwards", "id", "1", "0"},
		{"stats", "connection_stats", "host_id", "last_connected", "0"},
	}
	tables := allTables
	var stmts []sqlite.Statement
	if !alreadyInitialized {
		stmts = append(stmts,
			sqlite.Statement{SQL: `CREATE TABLE IF NOT EXISTS sync_device(singleton INTEGER PRIMARY KEY CHECK(singleton=1),id TEXT NOT NULL)`},
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO sync_device VALUES(1,?)`, Args: []any{uuid.New().String()}},
			sqlite.Statement{SQL: `CREATE TABLE IF NOT EXISTS sync_records(kind TEXT NOT NULL,id TEXT NOT NULL,updated_at INTEGER NOT NULL,device TEXT NOT NULL,deleted INTEGER NOT NULL,PRIMARY KEY(kind,id))`},
		)
	} else {
		tables = []trackedTable{{"proxy", "proxies", "id", "updated_at", "0"}}
	}
	for _, table := range tables {
		seed := fmt.Sprintf("INSERT OR IGNORE INTO sync_records SELECT '%s',%s,max(1,%s),%s,%s FROM %s", table.kind, table.id, table.modified, device, table.deleted, table.name)
		stmts = append(stmts, sqlite.Statement{SQL: seed})
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			id, deleted := "NEW."+table.id, table.deleted
			if deleted != "0" {
				deleted = "NEW." + deleted
			}
			if event == "DELETE" {
				id, deleted = "OLD."+table.id, "1"
			}
			query := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS journal_%s_%s AFTER %s ON %s BEGIN
				INSERT INTO sync_records(kind,id,updated_at,device,deleted) VALUES('%s',%s,%s,%s,%s)
				ON CONFLICT(kind,id) DO UPDATE SET updated_at=max(excluded.updated_at,sync_records.updated_at+1),
					device=excluded.device,deleted=excluded.deleted;
				END`, table.kind, event, event, table.name, table.kind, id, now, device, deleted)
			stmts = append(stmts, sqlite.Statement{SQL: query})
		}
	}
	if !alreadyInitialized {
		// Older versions left forward rules and statistics behind when a host
		// was deleted. They were invisible to the user and to backup. Give them
		// tombstones too so they cannot surface when another device reconnects.
		for _, table := range []string{"forwards", "connection_stats"} {
			stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM " + table + " WHERE NOT EXISTS (SELECT 1 FROM hosts WHERE hosts.id=host_id AND hosts.deleted=0)"})
		}
	}
	_, err = s.db.Transaction(ctx, stmts)
	return err
}
