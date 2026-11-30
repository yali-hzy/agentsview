package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"
	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/evidence"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/server"
)

type selectionFlags struct {
	roots []string
	dir   string
}

func (f *selectionFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.dir, "data-dir", "", "AgentsView data and configuration directory")
	cmd.Flags().StringArrayVar(&f.roots, "root", nil, "Limit discovery to harness=directory (repeatable)")
}
func captureConfig(dir string) (config.Config, error) {
	if dir != "" {
		return config.LoadReadOnlyAt(dir)
	}
	return config.LoadReadOnlyFor(config.ScopeLocal)
}
func (f selectionFlags) sources(ctx context.Context) (config.Config, evidence.Discovery, error) {
	cfg, err := captureConfig(f.dir)
	if err != nil {
		return cfg, evidence.Discovery{}, err
	}
	overrides := map[string][]string{}
	for _, spec := range f.roots {
		h, p, ok := strings.Cut(spec, "=")
		if !ok || p == "" || evidence.DefaultPatterns[h] == nil {
			return cfg, evidence.Discovery{}, fmt.Errorf("expected supported harness=directory: %q", spec)
		}
		overrides[h] = append(overrides[h], p)
	}
	var file struct {
		Evidence struct {
			Patterns map[string][]string
			Roots    map[string]map[string][]string
		}
	}
	_, err = toml.DecodeFile(filepath.Join(cfg.DataDir, "config.toml"), &file)
	if err != nil && !os.IsNotExist(err) {
		return cfg, evidence.Discovery{}, err
	}
	var sources []evidence.Source
	for _, agent := range []parser.AgentType{parser.AgentCodex, parser.AgentPi, parser.AgentHermes, parser.AgentOpenCode, parser.AgentDeepSeekHarness, parser.AgentAntigravity, parser.AgentAntigravityCLI} {
		if cfg.AgentDisabled(agent) {
			continue
		}
		h := string(agent)
		if agent == parser.AgentDeepSeekHarness {
			h = "dsh"
		}
		if agent == parser.AgentAntigravityCLI {
			h = "antigravity"
		}
		roots := cfg.ResolveDirs(agent)
		if local, ok := file.Evidence.Roots[runtime.GOOS][h]; ok {
			roots = local
		}
		if len(overrides) > 0 {
			roots = overrides[h]
		}
		sources = append(sources, evidence.Source{Harness: h, Roots: roots, Patterns: file.Evidence.Patterns[h]})
	}
	d, err := evidence.Discover(ctx, sources)
	return cfg, d, err
}
func emitCaptureJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
func newDiscoverCommand() *cobra.Command {
	var f selectionFlags
	cmd := &cobra.Command{Use: "discover", Short: "List local harness sessions and unreadable sources", GroupID: groupData, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		_, d, e := f.sources(cmd.Context())
		if e != nil {
			return e
		}
		return emitCaptureJSON(cmd, d)
	}}
	f.bind(cmd)
	return cmd
}
func newCaptureSessionCommand() *cobra.Command {
	var f selectionFlags
	cmd := &cobra.Command{Use: "session KEY [KEY...]", Short: "Preserve selected local sessions with native evidence", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, keys []string) error {
		ctx := cmd.Context()
		cfg, d, err := f.sources(ctx)
		if err != nil {
			return err
		}
		if cfg.ArchiveContent.UsageOnly() {
			return errors.New("capture requires full archive content")
		}
		lookup := map[string]evidence.Candidate{}
		for _, c := range d.Sessions {
			lookup[c.Key] = c
		}
		for _, key := range keys {
			if _, ok := lookup[key]; !ok {
				return fmt.Errorf("session %q not found in discovery", key)
			}
		}
		for _, key := range keys {
			s, e := evidence.Read(ctx, lookup[key])
			if e != nil {
				return e
			}
			id, e := evidence.Save(ctx, cfg.DataDir, s)
			if e != nil {
				return e
			}
			fmt.Fprintln(cmd.OutOrStdout(), id)
		}
		return nil
	}}
	f.bind(cmd)
	return cmd
}
func captureBrowseCommands() []*cobra.Command {
	var dir, h, p, source, q, session string
	list := &cobra.Command{Use: "list", Short: "List captured sessions or their snapshots", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, e := captureConfig(dir)
		if e != nil {
			return e
		}
		rows, e := evidence.List(cmd.Context(), cfg.DataDir, evidence.Filter{Harness: h, Project: p, Source: source, Query: q, Session: session})
		if e != nil {
			return e
		}
		return emitCaptureJSON(cmd, rows)
	}}
	list.Flags().StringVar(&h, "harness", "", "Harness name")
	list.Flags().StringVar(&p, "project", "", "Project")
	list.Flags().StringVar(&source, "source", "", "Source")
	list.Flags().StringVar(&q, "query", "", "Search text")
	list.Flags().StringVar(&session, "session", "", "List all snapshots of a session key")
	var artifact, record int
	show := &cobra.Command{Use: "show SNAPSHOT", Short: "Read events, a native record, or original bytes", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, e := captureConfig(dir)
		if e != nil {
			return e
		}
		ctx := cmd.Context()
		if artifact >= 0 {
			_, b, e := evidence.Original(ctx, cfg.DataDir, args[0], artifact)
			if e != nil {
				return e
			}
			_, e = cmd.OutOrStdout().Write(b)
			return e
		}
		b, e := evidence.Manifest(ctx, cfg.DataDir, args[0])
		if e != nil {
			return e
		}
		if record >= 0 {
			var s struct{ Records []json.RawMessage }
			if e = json.Unmarshal(b, &s); e != nil {
				return e
			}
			if record >= len(s.Records) {
				return errors.New("record out of range")
			}
			b = s.Records[record]
		}
		return emitCaptureJSON(cmd, json.RawMessage(b))
	}}
	show.Flags().IntVar(&artifact, "artifact", -1, "Write original artifact bytes by index")
	show.Flags().IntVar(&record, "record", -1, "Show native record by index")
	show.MarkFlagsMutuallyExclusive("record", "artifact")
	var port int
	serve := &cobra.Command{Use: "serve", Short: "Browse only captured sessions on loopback", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, e := captureConfig(dir)
		if e != nil {
			return e
		}
		return serveCaptures(cmd, cfg, port)
	}}
	serve.Flags().IntVar(&port, "port", 0, "Loopback port (0 chooses a free port)")
	for _, cmd := range []*cobra.Command{list, show, serve} {
		cmd.Flags().StringVar(&dir, "data-dir", "", "AgentsView data directory")
	}
	return []*cobra.Command{list, show, serve}
}

// Populate the upstream search and session API from immutable captured data.
// This private, rebuildable index never runs discovery against live sources.
func indexCapture(ctx context.Context, dir string, index *db.DB, row evidence.Entry) error {
	b, e := evidence.Manifest(ctx, dir, row.Snapshot)
	if e != nil {
		return e
	}
	var s struct {
		Events []struct {
			Kind    string
			Time    any
			Payload json.RawMessage
		}
	}
	if e = json.Unmarshal(b, &s); e != nil {
		return e
	}
	end := time.UnixMilli(row.Activity).UTC().Format(time.RFC3339Nano)
	sess := db.Session{ID: row.Session, Agent: row.Harness, Project: row.Project, Machine: "local", EndedAt: &end, StartedAt: &end, DisplayName: &row.Title}
	var msgs []db.Message
	for _, event := range s.Events {
		role := "system"
		content := string(event.Payload)
		if event.Kind == "message" {
			var m evidence.Message
			if e := json.Unmarshal(event.Payload, &m); e != nil {
				return e
			}
			role = m.Role
			switch v := m.Content.(type) {
			case string:
				content = v
			case []any:
				var text []string
				for _, item := range v {
					if part, ok := item.(map[string]any); ok {
						if t, ok := part["text"].(string); ok {
							text = append(text, t)
						}
					}
				}
				if len(text) > 0 {
					content = strings.Join(text, "\n")
				}
			}
			if role == "user" {
				sess.UserMessageCount++
				if sess.FirstMessage == nil {
					first := content
					sess.FirstMessage = &first
				}
			}
		}
		msgs = append(msgs, db.Message{SessionID: row.Session, Ordinal: len(msgs), Role: role, Content: content, ContentLength: len(content), SourceType: event.Kind, IsSystem: role == "system"})
	}
	sess.MessageCount = len(msgs)
	_, e = index.WriteSessionBatchAtomic(ctx, []db.SessionBatchWrite{{Session: sess, Messages: msgs, ReplaceMessages: true, DataVersion: db.CurrentDataVersion()}})
	return e
}
func serveCaptures(cmd *cobra.Command, cfg config.Config, port int) error {
	ctx := cmd.Context()
	ln, e := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if e != nil {
		return e
	}
	defer ln.Close()
	scratch, e := os.MkdirTemp("", "agentsview-captured-index-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(scratch)
	index, e := db.Open(ctx, filepath.Join(scratch, "sessions.db"))
	if e != nil {
		return e
	}
	defer index.Close()
	// Use fresh defaults for the viewer; upstream network integrations are outside this archive.
	viewer, e := config.Default()
	if e != nil {
		return e
	}
	viewer.Host = "127.0.0.1"
	viewer.Port = ln.Addr().(*net.TCPAddr).Port
	viewer.DataDir = scratch
	viewer.DBPath = filepath.Join(scratch, "sessions.db")
	api := server.New(viewer, index, nil, server.WithDataDir(scratch)).Handler()
	seen := map[string]string{}
	var mu sync.Mutex
	refresh := func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		rows, e := evidence.List(ctx, cfg.DataDir, evidence.Filter{})
		if e != nil {
			return e
		}
		for _, r := range rows {
			if seen[r.Session] != r.Snapshot {
				if e := indexCapture(ctx, cfg.DataDir, index, r); e != nil {
					return e
				}
				seen[r.Session] = r.Snapshot
			}
		}
		return nil
	}
	if e = refresh(ctx); e != nil {
		return e
	}
	mux := http.NewServeMux()
	mux.Handle("GET /captures", evidence.View(cfg.DataDir))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/api/v1/sessions" || path == "/api/v1/search" {
			q := r.URL.Query()
			if !q.Has("include_one_shot") {
				q.Set("include_one_shot", "true")
				r.URL.RawQuery = q.Encode()
			}
		}
		if strings.HasPrefix(path, "/api/") {
			if !allowedCaptureAPI(path) {
				http.NotFound(w, r)
				return
			}
			if e := refresh(r.Context()); e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
		}
		api.ServeHTTP(w, r)
	})
	addr := ln.Addr().String()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr && r.Host != "localhost:"+strconv.Itoa(viewer.Port) {
			http.Error(w, "invalid host", 403)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "read only", 405)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = srv.Close()
		case <-done:
		}
	}()
	defer close(done)
	fmt.Fprintf(cmd.OutOrStdout(), "http://%s/captures\n", addr)
	e = srv.Serve(ln)
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func allowedCaptureAPI(path string) bool {
	p := strings.Trim(strings.TrimPrefix(path, "/api/v1/"), "/")
	fields := strings.Split(p, "/")
	switch fields[0] {
	case "sessions":
		if len(fields) <= 2 {
			return true
		}
		if len(fields) == 3 {
			switch fields[2] {
			case "messages", "tool-calls", "compactions", "usage", "children", "md":
				return true
			}
		}
	case "search", "stats", "projects", "agents", "version", "health":
		return len(fields) == 1
	}
	return false
}
