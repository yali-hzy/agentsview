package evidence

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"io"
	"sort"
	"strings"
)

func uri(path string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
}
func qi(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\"" }

type columns map[string]bool
type schema map[string]columns

func withSource(ctx context.Context, path string, f func(*sql.Tx, schema) error) error {
	db, err := sql.Open("sqlite3", uri(path)+"?mode=ro&_busy_timeout=3000")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT m.name,p.name FROM sqlite_master m JOIN pragma_table_info(m.name) p WHERE m.type='table' AND m.name NOT LIKE 'sqlite_%'")
	if err != nil {
		return err
	}
	tables := schema{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			rows.Close()
			return err
		}
		if tables[t] == nil {
			tables[t] = columns{}
		}
		tables[t][c] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	return f(tx, tables)
}

func heads(h string) []string {
	if h == "hermes" {
		return []string{"sessions"}
	}
	return []string{"session", "session_v2"}
}

func storageClasses(m Object) map[string]string {
	classes := make(map[string]string, len(m))
	for k, v := range m {
		switch v.(type) {
		case nil:
			classes[k] = "null"
		case int64:
			classes[k] = "integer"
		case float64:
			classes[k] = "real"
		case string:
			classes[k] = "text"
		case Object:
			classes[k] = "blob"
		}
	}
	return classes
}
func sqlRows(ctx context.Context, tx *sql.Tx, table string, cols columns, condition, order string, args []any, read func(Object) error) error {
	var names []string
	for k := range cols {
		names = append(names, k)
	}
	sort.Strings(names)
	// Unary + removes declared affinity so the driver leaves dates and booleans in their storage classes.
	var fields []string
	for _, k := range names {
		fields = append(fields, "+"+qi(k))
	}
	q := "SELECT " + strings.Join(fields, ",") + " FROM " + qi(table)
	if condition != "" {
		q += " WHERE " + condition
	}
	if order != "" {
		q += " ORDER BY " + order
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		values := make([]any, len(names))
		dest := make([]any, len(names))
		for i := range dest {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		m := Object{}
		for i, k := range names {
			v := values[i]
			if b, ok := v.([]byte); ok {
				v = Object{"$sqlite_blob": base64.StdEncoding.EncodeToString(b)}
			}
			m[k] = v
		}
		if err := read(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

func dbCandidates(ctx context.Context, h, path string) ([]Candidate, error) {
	var out []Candidate
	err := withSource(ctx, path, func(tx *sql.Tx, tables schema) error {
		found := false
		byID := map[string]Candidate{}
		for _, t := range heads(h) {
			cols := tables[t]
			if cols == nil {
				continue
			}
			found = true
			selected := columns{}
			for _, c := range []string{"id", "title", "directory", "cwd", "time_updated", "ended_at", "started_at"} {
				if cols[c] {
					selected[c] = true
				}
			}
			if !selected["id"] {
				return fmt.Errorf("%s lacks id", t)
			}
			err := sqlRows(ctx, tx, t, selected, "", "", nil, func(m Object) error {
				id := str(m["id"])
				if id == "" {
					return fmt.Errorf("invalid native session ID in %s", t)
				}
				c := candidate(h, path, id)
				c.Paths = []string{path}
				c.Project = str(first(m, "directory", "cwd"))
				c.Title = str(m["title"])
				c.Activity = milliseconds(first(m, "time_updated", "ended_at", "started_at"))
				c.TimeSource = "session"
				byID[id] = c
				return nil
			})
			if err != nil {
				return err
			}
		}
		if !found {
			return fmt.Errorf("unrecognized %s session schema", h)
		}
		for _, c := range byID {
			out = append(out, c)
		}
		return nil
	})
	return out, err
}

func databaseSnapshot(ctx context.Context, c Candidate) (Snapshot, error) {
	s := Snapshot{Version: 1, Session: c, Selected: c.Source}
	err := withSource(ctx, c.Source, func(tx *sql.Tx, tables schema) error {
		primary := map[string]bool{}
		for _, t := range heads(c.Harness) {
			primary[t] = true
		}
		var names []string
		for t, cols := range tables {
			if primary[t] || cols["session_id"] || t == "part" && cols["message_id"] && tables["message"]["session_id"] {
				names = append(names, t)
			}
		}
		sort.Strings(names)
		var hasV2 bool
		if tables["session_v2"] != nil {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_v2 WHERE id=?)", c.ID).Scan(&hasV2); err != nil {
				return err
			}
		}
		found := false
		messageRoles := map[string]string{}
		for _, t := range names {
			cols := tables[t]
			cond := "session_id=?"
			if primary[t] {
				cond = "id=?"
			} else if !cols["session_id"] {
				cond = "message_id IN (SELECT id FROM message WHERE session_id=?)"
			}
			order := []string{}
			for _, k := range []string{"seq", "time_created", "timestamp", "id"} {
				if cols[k] {
					order = append(order, qi(k))
				}
			}
			err := sqlRows(ctx, tx, t, cols, cond, strings.Join(order, ","), []any{c.ID}, func(m Object) error {
				if primary[t] {
					found = true
				}
				s.Records = append(s.Records, Record{Source: c.Source, Table: t, Key: first(m, "id", "seq", "session_id"), Fields: m, StorageClasses: storageClasses(m)})
				if !hasV2 || (t != "message" && t != "part" && t != "session") {
					ref := len(s.Records) - 1
					begin := len(s.Events)
					s.project(ref, m, t)
					if t == "message" {
						if data, err := parseJSON([]byte(str(m["data"]))); err == nil {
							messageRoles[str(m["id"])] = str(data["role"])
						}
					}
					if t == "part" {
						for i := begin; i < len(s.Events); i++ {
							if msg, ok := s.Events[i].Payload.(Message); ok && msg.Role == "" {
								msg.Role = messageRoles[str(m["message_id"])]
								s.Events[i].Payload = msg
							}
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		if !found {
			return fmt.Errorf("session %q no longer exists", c.ID)
		}
		return nil
	})
	if err == nil {
		sort.SliceStable(s.Events, func(i, j int) bool { return milliseconds(s.Events[i].Time) < milliseconds(s.Events[j].Time) })
		for i := range s.Events {
			s.Events[i].Order = i + 1
		}
	}
	return s, err
}

func WriteOpenCode(ctx context.Context, w io.Writer, path, id string) error {
	s, err := databaseSnapshot(ctx, candidate("opencode", path, id))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	for _, r := range s.Records {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}
