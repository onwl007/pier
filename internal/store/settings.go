package store

import "context"

const settingsSchema = `CREATE TABLE IF NOT EXISTS terminal_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), family TEXT NOT NULL, size INTEGER NOT NULL,
 theme TEXT NOT NULL, cursor TEXT NOT NULL, shell TEXT NOT NULL, keepalive_seconds INTEGER NOT NULL)`

type TerminalSettings struct {
	Family, Theme, Cursor, Shell string
	Size, KeepAliveSeconds       int
}

func DefaultTerminalSettings() TerminalSettings {
	return TerminalSettings{Size: 13, Cursor: "Block", KeepAliveSeconds: 30}
}

func (s *Store) TerminalSettings(ctx context.Context) (TerminalSettings, error) {
	rows, err := s.db.Query(ctx, `SELECT family,size,theme,cursor,shell,keepalive_seconds FROM terminal_settings WHERE id=1`)
	if err != nil {
		return TerminalSettings{}, err
	}
	if len(rows.Values) == 0 {
		return DefaultTerminalSettings(), nil
	}
	r := rows.Values[0]
	return TerminalSettings{Family: str(r[0]), Size: int(num(r[1])), Theme: str(r[2]), Cursor: str(r[3]), Shell: str(r[4]), KeepAliveSeconds: int(num(r[5]))}, nil
}

func (s *Store) SaveTerminalSettings(ctx context.Context, p TerminalSettings) error {
	_, err := s.db.Execute(ctx, `INSERT INTO terminal_settings(id,family,size,theme,cursor,shell,keepalive_seconds) VALUES(1,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET family=excluded.family,size=excluded.size,theme=excluded.theme,cursor=excluded.cursor,shell=excluded.shell,keepalive_seconds=excluded.keepalive_seconds`, p.Family, p.Size, p.Theme, p.Cursor, p.Shell, p.KeepAliveSeconds)
	return err
}
