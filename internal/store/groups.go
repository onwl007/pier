package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"uuid"
)

const groupSchema = `CREATE TABLE IF NOT EXISTS host_groups(
 id TEXT PRIMARY KEY,name TEXT NOT NULL,parent TEXT NOT NULL,username TEXT NOT NULL,key_path TEXT NOT NULL,jump_id TEXT NOT NULL,credential_id TEXT NOT NULL DEFAULT '',updated_at INTEGER NOT NULL,
 UNIQUE(parent,name COLLATE NOCASE))`

const DirectJump = "@direct"
const AuthGroup AuthType = "group"

type Group struct {
	ID, Name, Parent, Username, KeyPath, JumpID string
	CredentialID                                string `json:",omitempty"`
}
type Groups map[string]Group

func (s *Store) Groups(ctx context.Context) (Groups, error) {
	rows, err := s.db.Query(ctx, `SELECT id,name,parent,username,key_path,jump_id,credential_id FROM host_groups`)
	if err != nil {
		return nil, err
	}
	gs := Groups{}
	for _, r := range rows.Values {
		g := Group{
			ID: str(r[0]), Name: str(r[1]), Parent: str(r[2]),
			Username: str(r[3]), KeyPath: str(r[4]), JumpID: str(r[5]),
			CredentialID: str(r[6]),
		}
		gs[g.ID] = g
	}
	return gs, nil
}

func (gs Groups) lineage(id string) ([]Group, error) {
	var path []Group
	seen := map[string]bool{}
	for id != "" {
		if seen[id] {
			return nil, errors.New("group hierarchy contains a cycle")
		}
		g, ok := gs[id]
		if !ok {
			return nil, errors.New("group no longer exists")
		}
		path = append(path, g)
		seen[id] = true
		id = g.Parent
	}
	return path, nil
}

func (gs Groups) Path(id string) string {
	path, err := gs.lineage(id)
	if err != nil {
		return err.Error()
	}
	var names []string
	for _, g := range slices.Backward(path) {
		names = append(names, g.Name)
	}
	return strings.Join(names, " / ")
}

// Effective resolves each setting independently, nearest ancestor first.
func (gs Groups) Effective(h Host) (Host, error) {
	path, err := gs.lineage(h.GroupID)
	if err != nil {
		return h, err
	}
	for _, g := range path {
		h.Username = cmp.Or(h.Username, g.Username)
		h.JumpID = cmp.Or(h.JumpID, g.JumpID)
		if h.Auth == AuthGroup {
			if g.CredentialID != "" {
				h.Auth = AuthCredential
				h.CredentialID = g.CredentialID
			} else if g.KeyPath != "" {
				h.Auth = AuthKey
				h.KeyPath = g.KeyPath
			}
		}
	}
	if h.JumpID == DirectJump {
		h.JumpID = ""
	}

	return h, nil
}

func (s *Store) SaveGroup(ctx context.Context, g Group) (Group, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" || strings.Contains(g.Name, "/") {
		return g, errors.New("enter a group name without a slash")
	}
	if g.CredentialID != "" {
		g.KeyPath = ""
	}
	if g.ID == "" {
		g.ID = uuid.New().String()
	}
	// Check the parent, credential, and the entire proposed ancestry in the same write.
	rows, err := s.db.Query(ctx, `WITH RECURSIVE ancestors(id) AS (
 SELECT NULLIF(?,'') UNION SELECT parent FROM host_groups JOIN ancestors ON host_groups.id=ancestors.id
 ) INSERT INTO host_groups(id,name,parent,username,key_path,jump_id,credential_id,updated_at)
 SELECT ?,?,?,?,?,?,?,? WHERE (?='' OR EXISTS(SELECT 1 FROM host_groups WHERE id=?))
 AND (?='' OR EXISTS(SELECT 1 FROM credentials WHERE id=?))
 AND NOT EXISTS(SELECT 1 FROM ancestors WHERE id=?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent=excluded.parent,username=excluded.username,key_path=excluded.key_path,jump_id=excluded.jump_id,credential_id=excluded.credential_id,updated_at=excluded.updated_at RETURNING id`,
		g.Parent, g.ID, g.Name, g.Parent, g.Username, g.KeyPath, g.JumpID, g.CredentialID, time.Now().UnixMilli(), g.Parent, g.Parent, g.CredentialID, g.CredentialID, g.ID)
	if err == nil && len(rows.Values) == 0 {
		err = errors.New("choose a valid parent and credential outside this group's descendants")
	}
	return g, err
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	rows, err := s.db.Query(ctx, `DELETE FROM host_groups WHERE id=? AND NOT EXISTS(SELECT 1 FROM host_groups WHERE parent=?)
 AND NOT EXISTS(SELECT 1 FROM hosts WHERE group_id=? AND deleted=0) RETURNING id`, id, id, id)
	if err == nil && len(rows.Values) == 0 {
		return errors.New("move this group's hosts and subgroups before deleting it")
	}
	return err
}

func (gs Groups) Route(hosts []Host, h Host) (Host, []Host, error) {
	return resolveRoute(hosts, h, gs.Effective)
}

func resolveRoute(hosts []Host, h Host, effective func(Host) (Host, error)) (Host, []Host, error) {
	target, err := effective(h)
	if err != nil {
		return h, nil, err
	}
	seen := map[string]bool{h.ID: true}
	var hops []Host
	for id := target.JumpID; id != ""; {
		if seen[id] {
			return h, nil, ErrJumpLoop
		}
		seen[id] = true
		i := slices.IndexFunc(hosts, func(j Host) bool { return j.ID == id })
		if i < 0 {
			return h, nil, errors.New("the jump host was deleted: edit the host to choose another")
		}
		hop, err := effective(hosts[i])
		if err != nil {
			return h, nil, err
		}
		hops = append(hops, hop)
		id = hop.JumpID
	}
	slices.Reverse(hops)
	return target, hops, nil
}
