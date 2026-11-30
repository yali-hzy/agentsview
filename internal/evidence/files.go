package evidence

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"go.kenn.io/agentsview/internal/parser"
)

var DefaultPatterns = map[string][]string{
	"codex": {"rollout-*.jsonl"}, "pi": {"*.jsonl"}, "hermes": {"state.db"},
	"opencode": {"opencode*.db"}, "dsh": {"session.jsonl", "session.v*.jsonl", "session.jsonl.zstd", "session.v*.jsonl.zstd"},
	"antigravity": {"transcript.jsonl", "transcript_full.jsonl", "*.pb", "*.db"},
}

type Source struct {
	Harness         string
	Roots, Patterns []string
}

func candidate(h, source, id string) Candidate {
	return Candidate{Key: hash([]byte(h + "\x00" + source + "\x00" + id)), Harness: h, ID: id, Source: source, Client: "unknown"}
}
func agyID(path string) string {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if filepath.Base(filepath.Dir(dir)) == "brain" {
			return filepath.Base(dir)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return filepath.Base(filepath.Dir(path))
}
func readLog(ctx context.Context, path string) (original, decoded []byte, issue, errorFatal error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, nil, nil, err
	}
	original, err = io.ReadAll(io.LimitReader(f, stat.Size()))
	if err != nil {
		return nil, nil, nil, err
	}
	if !strings.HasSuffix(path, ".zstd") {
		return original, original, nil, nil
	}
	d, err := zstd.NewReader(bytes.NewReader(original), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return original, nil, err, nil
	}
	defer d.Close()
	decoded, err = io.ReadAll(d)
	return original, decoded, err, nil
}
func header(h string, m Object) (id string, body Object) {
	switch h {
	case "codex":
		if m["type"] == "session_meta" {
			body = object(m["payload"])
		}
	case "pi", "dsh":
		if m["type"] == "session" {
			body = m
		}
	}
	return str(body["id"]), body
}

// An explicitly identified event in a shared log belongs to its own session.
// It does not change the owner of subsequent untagged records.
func recordOwner(h, active string, m Object) string {
	if id := str(m["session_id"]); id != "" {
		return id
	}
	if h == "codex" && m["type"] == "event_msg" {
		if id := str(object(m["payload"])["thread_id"]); id != "" {
			return id
		}
	}
	return active
}
func logCandidates(ctx context.Context, h, path string) ([]Candidate, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var stream io.Reader = io.LimitReader(f, stat.Size())
	if strings.HasSuffix(path, ".zstd") {
		d, err := zstd.NewReader(stream, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		defer d.Close()
		stream = d
	}
	reader := bufio.NewReader(stream)
	var issue error
	byID := map[string]Candidate{}
	id := ""
	source := path
	if h == "antigravity" {
		source = filepath.Dir(path)
		id = agyID(path)
	}
	if h == "dsh" {
		source = filepath.Dir(path)
	}
	lineNo := 0
	for issue == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var line []byte
		line, issue = reader.ReadBytes('\n')
		if len(line) == 0 {
			break
		}
		lineNo++
		m, e := parseJSON(line)
		if e != nil {
			continue
		}
		native, body := header(h, m)
		if native != "" {
			id = native
		}
		owner := recordOwner(h, id, m)
		if owner == "" {
			continue
		}
		c, ok := byID[owner]
		if !ok {
			c = candidate(h, source, owner)
			c.Paths = []string{path}
		}
		if body != nil {
			c.Project = str(body["cwd"])
			c.Title = str(body["title"])
			switch str(first(body, "source", "thread_source")) {
			case "cli", "desktop", "web":
				c.Client = str(first(body, "source", "thread_source"))
				if c.Client == "desktop" {
					c.Client = "gui"
				}
			}
		}
		if t := milliseconds(first(m, "timestamp", "time", "created_at", "createdAt")); t > c.Activity {
			c.Activity = t
			c.TimeSource = "event"
		}
		byID[owner] = c
	}
	if len(byID) == 0 {
		if h == "antigravity" || h == "dsh" {
			if h == "dsh" {
				id = filepath.Base(source)
			}
			c := candidate(h, source, id)
			c.Paths = []string{path}
			return []Candidate{c}, fmt.Errorf("no readable session header or steps in %s", path)
		}
		return nil, fmt.Errorf("no readable %s session identity (%d lines)", h, lineNo)
	}
	var out []Candidate
	for _, c := range byID {
		out = append(out, c)
	}
	if issue == io.EOF {
		issue = nil
	}
	return out, issue
}

// resolvedRoot keeps a readable root when Windows allows traversal through
// a redirected ancestor but refuses to canonicalize that ancestor.
func resolvedRoot(abs, resolved string, resolveErr error) (string, error) {
	if resolveErr == nil {
		return resolved, nil
	}
	info, err := os.Lstat(abs)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", resolveErr
	}
	return readableRootPath(abs, info), nil
}

func Discover(ctx context.Context, sources []Source) (Discovery, error) {
	out := Discovery{Sessions: []Candidate{}, Diagnostics: []Diagnostic{}}
	groups := map[string]Candidate{}
	seen := map[string]bool{}
	private := map[string]string{}
	readable := map[string]bool{}
	for _, src := range sources {
		h := src.Harness
		patterns := src.Patterns
		if patterns == nil {
			patterns = DefaultPatterns[h]
		}
		for _, p := range patterns {
			if _, err := filepath.Match(p, "example"); err != nil {
				return out, err
			}
		}
		roots := append([]string(nil), src.Roots...)
		if h == "hermes" {
			for _, root := range src.Roots {
				if filepath.Base(root) == "sessions" {
					base := filepath.Dir(root)
					roots = append(roots, filepath.Join(base, "state.db"), filepath.Join(base, "profiles"))
				}
			}
		}
		for _, root := range roots {
			abs, err := filepath.Abs(root)
			if err != nil {
				return out, err
			}
			resolved, resolveErr := filepath.EvalSymlinks(abs)
			abs, err = resolvedRoot(abs, resolved, resolveErr)
			if err != nil {
				out.Diagnostics = append(out.Diagnostics, Diagnostic{root, err.Error()})
				continue
			}
			if abs == "" {
				continue
			}
			err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, walkErr error) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if walkErr != nil {
					out.Diagnostics = append(out.Diagnostics, Diagnostic{path, walkErr.Error()})
					return nil
				}
				if d.IsDir() {
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				match := false
				for _, p := range patterns {
					ok, _ := filepath.Match(p, d.Name())
					if ok {
						match = true
						break
					}
				}
				if !match {
					return nil
				}
				if seen[h+"\x00"+path] {
					return nil
				}
				seen[h+"\x00"+path] = true
				scope := func(id string) string {
					base := path
					for {
						p := filepath.Dir(base)
						if filepath.Base(base) == "brain" || filepath.Base(base) == "conversations" || filepath.Base(base) == "implicit" {
							return p + "\x00" + id
						}
						if base == p {
							return abs + "\x00" + id
						}
						base = p
					}
				}
				if h == "antigravity" && (filepath.Ext(path) == ".pb" || filepath.Ext(path) == ".db") {
					if dir := filepath.Base(filepath.Dir(path)); dir == "conversations" || dir == "implicit" {
						private[scope(strings.TrimSuffix(d.Name(), filepath.Ext(path)))] = path
					}
					return nil
				}
				var rows []Candidate
				var e error
				if h == "opencode" || h == "hermes" {
					rows, e = dbCandidates(ctx, h, path)
				} else {
					rows, e = logCandidates(ctx, h, path)
				}
				if e != nil {
					out.Diagnostics = append(out.Diagnostics, Diagnostic{path, e.Error()})
				}
				for _, c := range rows {
					if c.Activity == 0 {
						if st, err := d.Info(); err == nil {
							c.Activity = st.ModTime().UnixMilli()
							c.TimeSource = "file"
						}
					}
					if h == "antigravity" {
						readable[scope(c.ID)] = true
					}
					if prev, ok := groups[c.Key]; ok {
						c.Paths = append(prev.Paths, c.Paths...)
						if prev.Activity > c.Activity {
							c.Activity = prev.Activity
							c.TimeSource = prev.TimeSource
						}
					}
					groups[c.Key] = c
				}
				return nil
			})
			if err != nil {
				return out, err
			}
		}
	}
	for key, path := range private {
		if !readable[key] {
			out.Diagnostics = append(out.Diagnostics, Diagnostic{path, "private archive without readable transcript"})
		}
	}
	for _, c := range groups {
		sort.Strings(c.Paths)
		out.Sessions = append(out.Sessions, c)
	}
	sort.Slice(out.Sessions, func(i, j int) bool {
		a, b := out.Sessions[i], out.Sessions[j]
		if a.Activity == b.Activity {
			return a.Key < b.Key
		}
		return a.Activity > b.Activity
	})
	sort.Slice(out.Diagnostics, func(i, j int) bool { return out.Diagnostics[i].Path < out.Diagnostics[j].Path })
	return out, nil
}

func generation(path string) int {
	n := filepath.Base(path)
	if !strings.HasPrefix(n, "session.v") {
		return 0
	}
	v, _, _ := strings.Cut(n[len("session.v"):], ".")
	i, e := strconv.Atoi(v)
	if e != nil {
		return -1
	}
	return i
}
func fileSnapshot(ctx context.Context, c Candidate) (Snapshot, error) {
	s := Snapshot{Version: 1, Session: c}
	best := -1
	for _, path := range c.Paths {
		original, data, issue, err := readLog(ctx, path)
		if err != nil {
			return s, err
		}
		part := Snapshot{Session: c}
		rank := 0
		if c.Harness == "dsh" {
			rank = generation(path)
		}
		if strings.HasSuffix(path, "transcript_full.jsonl") {
			rank = 1
		}
		active := ""
		if c.Harness == "antigravity" {
			active = c.ID
		}
		var selected bytes.Buffer
		shared := false
		matched := false
		lineNo := 0
		recBase := len(s.Records)
		for line := range bytes.Lines(data) {
			lineNo++
			if err := ctx.Err(); err != nil {
				return s, err
			}
			m, e := parseJSON(line)
			if e == nil {
				if id, body := header(c.Harness, m); id != "" {
					active = id
					if c.Harness == "dsh" && id == c.ID && fmt.Sprint(body["version"]) != strconv.Itoa(rank) {
						rank = -1
					}
				}
			}
			if recordOwner(c.Harness, active, m) != c.ID {
				if len(bytes.TrimSpace(line)) > 0 {
					shared = true
				}
				continue
			}
			matched = true
			selected.Write(line)
			s.Records = append(s.Records, Record{Source: path, Line: lineNo, Fields: m, Raw: string(line)})
			ref := len(s.Records) - 1
			if e != nil {
				s.Diagnostics = append(s.Diagnostics, Diagnostic{path, fmt.Sprintf("line %d: %v", lineNo, e)})
				part.event(ref, "invalid", nil, nil, Unknown{"invalid"})
				continue
			}
			if c.Harness == "dsh" && strings.HasSuffix(str(m["type"]), "-chunks") {
				expanded, e := parser.DecodeDSHEvidence(line)
				if e == nil {
					for _, v := range expanded {
						a, e := parseJSON(v)
						if e == nil {
							part.project(ref, a, "")
						}
					}
					continue
				}
			}
			part.project(ref, m, "")
		}
		if issue != nil {
			s.Diagnostics = append(s.Diagnostics, Diagnostic{path, issue.Error()})
		}
		if c.Harness == "antigravity" {
			part.antigravitySteps(s.Records, recBase)
		}
		if !matched {
			if c.Harness != "dsh" && c.Harness != "antigravity" {
				return s, fmt.Errorf("%s no longer contains selected session", path)
			}
			s.Diagnostics = append(s.Diagnostics, Diagnostic{path, "session identity missing"})
			if shared {
				continue
			}
		}
		format := "original"
		if shared {
			original = selected.Bytes()
			format = "selected-lines"
		}
		s.Artifacts = append(s.Artifacts, Artifact{path, format, hash(original), original})
		if c.Harness == "dsh" && (rank < 0 || rank > 4) {
			s.Diagnostics = append(s.Diagnostics, Diagnostic{path, "unsupported or mismatched generation"})
			continue
		}
		if len(s.Records) == recBase {
			continue
		}
		complete := issue == nil
		for _, d := range s.Diagnostics {
			if d.Path == path {
				complete = false
				break
			}
		}
		if complete {
			rank += 100
		}
		if rank > best {
			best = rank
			s.Events = part.Events
			s.Selected = path
			s.Session.Activity = part.Session.Activity
			s.Session.TimeSource = part.Session.TimeSource
		}
	}
	if len(s.Artifacts) == 0 {
		return s, fmt.Errorf("no selected records")
	}
	if c.Harness == "codex" {
		mergeCodexMessages(&s)
	}
	return s, nil
}
func Read(ctx context.Context, c Candidate) (Snapshot, error) {
	if c.Harness == "opencode" || c.Harness == "hermes" {
		return databaseSnapshot(ctx, c)
	}
	return fileSnapshot(ctx, c)
}
