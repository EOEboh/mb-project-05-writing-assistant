// Package db provides the SQLite data access layer for the Writing Assistant.
//
// All SQL lives here. Handlers never write raw SQL... they call methods on *DB.
// This is the standard Go pattern for database access: a thin wrapper around
// database/sql that encapsulates the schema and query logic.
package db

import (
	"database/sql"
	"fmt"
	"time"

	// Pure-Go SQLite driver — no CGO, no gcc required.
	// Driver name: "sqlite" (not "sqlite3" — that is mattn/go-sqlite3).
	// modernc.org/sqlite and mattn/go-sqlite3 expose the same database/sql
	// interface; only the import path and driver name differ.
	_ "modernc.org/sqlite"
)

// DB wraps a *sql.DB and exposes domain methods.
// Embedding *sql.DB is an alternative, but wrapping keeps the surface area
// intentionally small — callers cannot run arbitrary SQL on the wrapper.
type DB struct {
	conn *sql.DB
}

// Note is a single document in the writing assistant.
type Note struct {
	ID        int64
	Title     string
	Content   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Open opens (or creates) the SQLite database at path, runs migrations, and
// returns a ready-to-use *DB.
//
// WAL journal mode is enabled because it allows concurrent reads without
// blocking writes — important even for a single-user app under HTMX's
// rapid-fire auto-save requests.
func Open(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("db: open %q: %w", path, err)
	}

	// SQLite is not safe for concurrent writes on a single file connection.
	// Limit to one open connection. WAL mode handles concurrent reads.
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)

	if err := conn.Ping(); err != nil {
		return nil, fmt.Errorf("db: ping: %w", err)
	}

	d := &DB{conn: conn}

	if err := d.applyPragmas(); err != nil {
		return nil, fmt.Errorf("db: pragmas: %w", err)
	}
	if err := d.migrate(); err != nil {
		return nil, fmt.Errorf("db: migrate: %w", err)
	}

	return d, nil
}

// Close releases the database connection.
func (d *DB) Close() error {
	return d.conn.Close()
}

// applyPragmas configures SQLite for a web application context.
func (d *DB) applyPragmas() error {
	pragmas := []string{
		`PRAGMA journal_mode = WAL;`,  // enables concurrent reads
		`PRAGMA foreign_keys = ON;`,   // enforce FK constraints
		`PRAGMA busy_timeout = 5000;`, // wait up to 5s before returning SQLITE_BUSY
	}
	for _, p := range pragmas {
		if _, err := d.conn.Exec(p); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

// migrate creates the schema on first run.
// Using IF NOT EXISTS makes this idempotent — safe to run on every startup.
func (d *DB) migrate() error {
	const schema = `
	CREATE TABLE IF NOT EXISTS notes (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		title      TEXT    NOT NULL DEFAULT 'Untitled',
		content    TEXT    NOT NULL DEFAULT '',
		created_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
		updated_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
	);`

	_, err := d.conn.Exec(schema)
	return err
}

// ── Query methods ─────────────────────────────────────────────────────────────

// ListNotes returns all notes ordered by most recently updated.
// Content is excluded from the list query — it is only fetched when a
// specific note is opened. This keeps the sidebar fast.
func (d *DB) ListNotes() ([]Note, error) {
	const q = `SELECT id, title, created_at, updated_at
	           FROM notes
	           ORDER BY updated_at DESC`

	rows, err := d.conn.Query(q)
	if err != nil {
		return nil, fmt.Errorf("db: list notes: %w", err)
	}
	defer rows.Close()

	var notes []Note
	for rows.Next() {
		var n Note
		var createdAt, updatedAt string
		if err := rows.Scan(&n.ID, &n.Title, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("db: scan note: %w", err)
		}
		n.CreatedAt = parseTime(createdAt)
		n.UpdatedAt = parseTime(updatedAt)
		notes = append(notes, n)
	}

	return notes, rows.Err()
}

// CreateNote inserts a new blank note and returns its generated ID.
func (d *DB) CreateNote() (int64, error) {
	const q = `INSERT INTO notes (title, content) VALUES ('Untitled', '')`

	result, err := d.conn.Exec(q)
	if err != nil {
		return 0, fmt.Errorf("db: create note: %w", err)
	}
	return result.LastInsertId()
}

// GetNote returns a single note by ID, including its full content.
// Returns sql.ErrNoRows if the ID does not exist.
func (d *DB) GetNote(id int64) (Note, error) {
	const q = `SELECT id, title, content, created_at, updated_at
	           FROM notes WHERE id = ?`

	var n Note
	var createdAt, updatedAt string

	err := d.conn.QueryRow(q, id).Scan(
		&n.ID, &n.Title, &n.Content, &createdAt, &updatedAt,
	)
	if err != nil {
		return Note{}, fmt.Errorf("db: get note %d: %w", id, err)
	}
	n.CreatedAt = parseTime(createdAt)
	n.UpdatedAt = parseTime(updatedAt)

	return n, nil
}

// UpdateNote saves the title and content of an existing note and updates
// the updated_at timestamp to now.
func (d *DB) UpdateNote(id int64, title, content string) error {
	const q = `UPDATE notes
	           SET title = ?, content = ?,
	               updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
	           WHERE id = ?`

	result, err := d.conn.Exec(q, title, content, id)
	if err != nil {
		return fmt.Errorf("db: update note %d: %w", id, err)
	}

	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("db: note %d not found", id)
	}
	return nil
}

// DeleteNote removes a note by ID.
func (d *DB) DeleteNote(id int64) error {
	const q = `DELETE FROM notes WHERE id = ?`

	_, err := d.conn.Exec(q, id)
	if err != nil {
		return fmt.Errorf("db: delete note %d: %w", id, err)
	}
	return nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// parseTime converts the RFC3339 string stored in SQLite to time.Time.
// SQLite stores time as TEXT; this project uses strftime with 'Z' suffix
// to produce a valid RFC3339 UTC string.
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
