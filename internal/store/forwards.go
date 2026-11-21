package store

import (
	"context"
	"errors"
	"uuid"
)

const forwardsSchema = `CREATE TABLE IF NOT EXISTS forwards(
 id TEXT PRIMARY KEY,host_id TEXT NOT NULL,direction TEXT NOT NULL,listen TEXT NOT NULL,
 destination TEXT NOT NULL,auto_start INTEGER NOT NULL, UNIQUE(host_id,direction,listen,destination))`

type ForwardRule struct {
	ID, HostID, Direction, Listen, Destination string
	AutoStart                                  bool
}

func (s *Store) ForwardRules(ctx context.Context, hostID string) ([]ForwardRule, error) {
	rows, err := s.db.Query(ctx, `SELECT id,host_id,direction,listen,destination,auto_start FROM forwards WHERE host_id=? ORDER BY direction,listen,destination`, hostID)
	if err != nil {
		return nil, err
	}
	rules := make([]ForwardRule, 0, len(rows.Values))
	for _, r := range rows.Values {
		rules = append(rules, ForwardRule{ID: str(r[0]), HostID: str(r[1]), Direction: str(r[2]), Listen: str(r[3]), Destination: str(r[4]), AutoStart: num(r[5]) != 0})
	}
	return rules, nil
}

func (s *Store) AllForwardRules(ctx context.Context) ([]ForwardRule, error) {
	rows, err := s.db.Query(ctx, `SELECT f.id,f.host_id,f.direction,f.listen,f.destination,f.auto_start FROM forwards f JOIN hosts h ON h.id=f.host_id WHERE h.deleted=0 ORDER BY f.direction,f.listen,f.destination`)
	if err != nil {
		return nil, err
	}
	rules := make([]ForwardRule, 0, len(rows.Values))
	for _, r := range rows.Values {
		rules = append(rules, ForwardRule{ID: str(r[0]), HostID: str(r[1]), Direction: str(r[2]), Listen: str(r[3]), Destination: str(r[4]), AutoStart: num(r[5]) != 0})
	}
	return rules, nil
}

func (s *Store) SaveForward(ctx context.Context, r ForwardRule) (ForwardRule, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	if r.ID == "" {
		r.ID = uuid.New().String()
	}
	result, err := s.db.Execute(ctx, `INSERT INTO forwards(id,host_id,direction,listen,destination,auto_start)
 SELECT ?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM hosts WHERE id=? AND deleted=0)
 ON CONFLICT(id) DO UPDATE SET direction=excluded.direction,listen=excluded.listen,destination=excluded.destination,auto_start=excluded.auto_start WHERE host_id=excluded.host_id`,
		r.ID, r.HostID, r.Direction, r.Listen, r.Destination, r.AutoStart, r.HostID)
	if err == nil && result.Changes == 0 {
		err = errors.New("host no longer exists")
	}
	return r, err
}

func (s *Store) DeleteForward(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	_, err := s.db.Execute(ctx, `DELETE FROM forwards WHERE id=?`, id)
	return err
}
