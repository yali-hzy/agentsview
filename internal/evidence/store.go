package evidence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Entry struct {
	Snapshot, Session, Harness, NativeID, Source, Project, Title string
	Activity                                                     int64
	Partial                                                      bool
}
type Filter struct{ Harness, Source, Project, Query, Session string }

func archivePath(dir string) string { return filepath.Join(dir, "evidence", "captures.sqlite") }
func openArchive(dir string, write bool) (*sql.DB, error) {
	path := archivePath(dir)
	mode := "ro"
	if write {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		mode = "rwc"
	} else if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", uri(path)+"?mode="+mode+"&_busy_timeout=5000")
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

const ddl = `
CREATE TABLE IF NOT EXISTS blob(hash TEXT PRIMARY KEY, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS snapshot(
 seq INTEGER PRIMARY KEY, hash TEXT UNIQUE NOT NULL, session TEXT NOT NULL,
 harness TEXT NOT NULL,native_id TEXT NOT NULL,source TEXT NOT NULL,project TEXT NOT NULL,title TEXT NOT NULL,
 activity INTEGER NOT NULL, partial INTEGER NOT NULL, manifest BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS snapshot_session ON snapshot(session,seq);`

func Save(ctx context.Context, dir string, s Snapshot) (string, error) {
	db, err := openArchive(dir, true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, ddl); err != nil {
		return "", err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	// Exclude discovery timestamps (including mtime) from content identity.
	identity, err := json.Marshal([]any{s.Version, s.Session.Key, s.Artifacts, s.Records, s.Selected, s.Diagnostics})
	if err != nil {
		return "", err
	}
	id := hash(identity)
	for _, a := range s.Artifacts {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO blob VALUES(?,?)", a.Hash, a.Original); err != nil {
			return "", err
		}
	}
	c := s.Session
	_, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO snapshot(hash,session,harness,native_id,source,project,title,activity,partial,manifest) VALUES(?,?,?,?,?,?,?,?,?,?)", id, c.Key, c.Harness, c.ID, c.Source, c.Project, c.Title, c.Activity, len(s.Diagnostics) > 0, data)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func List(ctx context.Context, dir string, f Filter) ([]Entry, error) {
	out := []Entry{}
	db, e := openArchive(dir, false)
	if os.IsNotExist(e) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	defer db.Close()
	q := "SELECT hash,session,harness,native_id,source,project,title,activity,partial FROM snapshot WHERE "
	var conditions []string
	args := []any{}
	if f.Session != "" {
		conditions = append(conditions, "session=?")
		args = append(args, f.Session)
	} else {
		conditions = append(conditions, "seq IN (SELECT MAX(seq) FROM snapshot GROUP BY session)")
	}
	for _, v := range []struct{ key, value string }{{"harness", f.Harness}, {"source", f.Source}, {"project", f.Project}} {
		if v.value != "" {
			conditions = append(conditions, v.key+"=?")
			args = append(args, v.value)
		}
	}
	if f.Query != "" {
		conditions = append(conditions, "instr(lower(cast(manifest AS text)),lower(?))>0")
		args = append(args, f.Query)
	}
	q += strings.Join(conditions, " AND ") + " ORDER BY activity DESC,seq DESC"
	rows, e := db.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var r Entry
		if e := rows.Scan(&r.Snapshot, &r.Session, &r.Harness, &r.NativeID, &r.Source, &r.Project, &r.Title, &r.Activity, &r.Partial); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func Manifest(ctx context.Context, dir, id string) ([]byte, error) {
	db, e := openArchive(dir, false)
	if e != nil {
		return nil, e
	}
	defer db.Close()
	var b []byte
	e = db.QueryRowContext(ctx, "SELECT manifest FROM snapshot WHERE hash=?", id).Scan(&b)
	return b, e
}
func Original(ctx context.Context, dir, id string, index int) (string, []byte, error) {
	manifest, e := Manifest(ctx, dir, id)
	if e != nil {
		return "", nil, e
	}
	var s struct{ Artifacts []Artifact }
	if e = json.Unmarshal(manifest, &s); e != nil {
		return "", nil, e
	}
	if index < 0 || index >= len(s.Artifacts) {
		return "", nil, fmt.Errorf("no such artifact")
	}
	a := s.Artifacts[index]
	db, e := openArchive(dir, false)
	if e != nil {
		return "", nil, e
	}
	defer db.Close()
	var b []byte
	e = db.QueryRowContext(ctx, "SELECT bytes FROM blob WHERE hash=?", a.Hash).Scan(&b)
	return filepath.Base(a.Path), b, e
}
