package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/apps/chat"
	_ "modernc.org/sqlite" // written in Go, so that every system builds without a C library
)

// DB is the app's SQLite file: conversations, as a chat.Store, and settings. Messages are only ever
// added, each with an ID of its own, so that a store that syncs can be put in its place later.
type DB struct{ db *sql.DB }

var _ chat.Store = (*DB)(nil)

// migrations bring a file up to date. Never change one: add another.
var migrations = []string{`
CREATE TABLE chats (
	id      TEXT PRIMARY KEY,
	title   TEXT NOT NULL DEFAULT '', -- empty until the first user message
	updated INTEGER NOT NULL
) STRICT;
CREATE INDEX chats_updated ON chats (updated DESC) WHERE title <> '';
CREATE TABLE messages (
	chat TEXT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
	seq  INTEGER NOT NULL,
	data TEXT NOT NULL, -- a minyan.Message as JSON
	PRIMARY KEY (chat, seq)
) STRICT, WITHOUT ROWID;
CREATE TABLE settings (
	name  TEXT PRIMARY KEY,
	value TEXT NOT NULL
) STRICT;`}

// OpenDB opens the file, and makes it when there is none.
func OpenDB(path string) (*DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	if path[0] != '/' { // C:/...
		path = "/" + path
	}
	file := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"_pragma": {"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(ON)", "busy_timeout(5000)"},
		"_txlock": {"immediate"},
	}.Encode()}
	db, err := sql.Open("sqlite", file.String())
	if err != nil {
		return nil, err
	}
	d := &DB{db}
	if err := d.migrate(); err != nil {
		return nil, errors.Join(fmt.Errorf("open %s: %w", path, err), db.Close())
	}
	return d, nil
}

func (d *DB) Close() error { return d.db.Close() }

func (d *DB) migrate() error {
	return d.tx(func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version > len(migrations) {
			return errors.New("a newer version of the app has used this file; update the app")
		}
		for _, m := range migrations[version:] {
			if _, err := tx.Exec(m); err != nil {
				return err
			}
		}
		_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations)))
		return err
	})
}

func (d *DB) tx(run func(*sql.Tx) error) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	if err := run(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func (d *DB) List() ([]chat.Summary, error) {
	rows, err := d.db.Query("SELECT id, title, updated FROM chats WHERE title <> '' ORDER BY updated DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []chat.Summary{}
	for rows.Next() {
		var s chat.Summary
		if err := rows.Scan(&s.ID, &s.Title, &s.Updated); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) Create(id string, first minyan.Message) error {
	return d.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats (id, updated) VALUES (?, ?)", id, first.Timestamp); err != nil {
			return err
		}
		return add(tx, id, first)
	})
}

func (d *DB) Append(id string, m minyan.Message) error {
	return d.tx(func(tx *sql.Tx) error { return add(tx, id, m) })
}

func add(tx *sql.Tx, id string, m minyan.Message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	title := ""
	if m.Role == minyan.RoleUser {
		title = chat.Title(m)
	}
	res, err := tx.Exec("UPDATE chats SET updated = ?, title = iif(title = '', ?, title) WHERE id = ?", m.Timestamp, title, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(chat.ErrNotFound, err)
	}
	_, err = tx.Exec("INSERT INTO messages (chat, seq, data) SELECT ?1, coalesce(max(seq), 0) + 1, ?2 FROM messages WHERE chat = ?1", id, string(data))
	return err
}

func (d *DB) Load(id string) ([]minyan.Message, error) {
	rows, err := d.db.Query("SELECT data FROM messages WHERE chat = ? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []minyan.Message
	for rows.Next() {
		var data []byte
		var m minyan.Message
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 { // every conversation starts with the choice of a model
		return nil, chat.ErrNotFound
	}
	return out, nil
}

func (d *DB) Delete(id string) error {
	_, err := d.db.Exec("DELETE FROM chats WHERE id = ?", id)
	return err
}

// setting reads a setting into v, which stays as it is when nothing is saved.
func (d *DB) setting(name string, v any) error {
	var data []byte
	err := d.db.QueryRow("SELECT value FROM settings WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (d *DB) saveSetting(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = d.db.Exec("INSERT INTO settings (name, value) VALUES (?, ?) ON CONFLICT DO UPDATE SET value = excluded.value", name, string(data))
	return err
}
