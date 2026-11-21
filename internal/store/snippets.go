package store

import (
	"context"
	"errors"
	"strings"
	"time"
	"uuid"
)

const snippetSchema = `CREATE TABLE IF NOT EXISTS snippets (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, body TEXT NOT NULL, updated_at INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0
)`

type Snippet struct{ ID, Name, Body string }

func (s *Store) Snippets(ctx context.Context) ([]Snippet, error) {
	rows, err := s.db.Query(ctx, `SELECT id,name,body FROM snippets WHERE deleted=0 ORDER BY name COLLATE NOCASE,id`)
	if err != nil {
		return nil, err
	}
	list := make([]Snippet, 0, len(rows.Values))
	for _, row := range rows.Values {
		list = append(list, Snippet{str(row[0]), str(row[1]), str(row[2])})
	}
	return list, nil
}

func (s *Store) SaveSnippet(ctx context.Context, snippet Snippet) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	snippet.Name = strings.TrimSpace(snippet.Name)
	if snippet.Name == "" || strings.TrimSpace(snippet.Body) == "" {
		return errors.New("enter a name and a command")
	}
	if snippet.ID == "" {
		snippet.ID = uuid.New().String()
	}
	_, err := s.db.Execute(ctx, `INSERT INTO snippets(id,name,body,updated_at) VALUES(?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET name=excluded.name,body=excluded.body,updated_at=excluded.updated_at,deleted=0`, snippet.ID, snippet.Name, snippet.Body, time.Now().UnixMilli())
	return err
}

func (s *Store) DeleteSnippet(ctx context.Context, id string) error {
	dataMu.Lock()
	defer dataMu.Unlock()
	_, err := s.db.Execute(ctx, `UPDATE snippets SET deleted=1,updated_at=? WHERE id=?`, time.Now().UnixMilli(), id)
	return err
}
