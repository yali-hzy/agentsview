package evidence

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, b, 0600))
}
func count(s Snapshot, kind string) int {
	n := 0
	for _, e := range s.Events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}
func single(t *testing.T, h, root string) Candidate {
	t.Helper()
	d, e := Discover(t.Context(), []Source{{Harness: h, Roots: []string{root}}})
	require.NoError(t, e)
	require.Len(t, d.Sessions, 1, "%v", d.Diagnostics)
	return d.Sessions[0]
}
func TestReadableRootWithUnresolvableAncestor(t *testing.T) {
	root := t.TempDir()
	got, err := resolvedRoot(root, "", os.ErrNotExist)
	require.NoError(t, err)
	original, err := os.Stat(root)
	require.NoError(t, err)
	resolved, err := os.Stat(got)
	require.NoError(t, err)
	assert.True(t, os.SameFile(original, resolved))
}

func TestDiscoveryRootLinks(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	put(t, filepath.Join(root, "demo.jsonl"), []byte("{\"type\":\"session\",\"id\":\"demo\"}\n"))
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("creating a directory symlink requires OS support: %v", err)
	}
	missing := filepath.Join(dir, "missing")
	broken := filepath.Join(dir, "broken")
	require.NoError(t, os.Symlink(missing, broken))
	result, err := Discover(t.Context(), []Source{{Harness: "pi", Roots: []string{root, alias, missing, broken}}})
	require.NoError(t, err)
	require.Len(t, result.Sessions, 1)
	assert.Equal(t, "demo", result.Sessions[0].ID)
	require.Len(t, result.Diagnostics, 1)
	assert.Equal(t, broken, result.Diagnostics[0].Path)
}

func TestFileEvidence(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "中文", "rollout-test.jsonl")
	orig := []byte(strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"first","cwd":"project"}}`,
		`{"type":"response_item","timestamp":"2024-01-02T00:00:00Z","payload":{"id":"item-1","role":"user","type":"message","content":[{"type":"input_text","text":"diff example"}]}}`,
		`{"type":"event_msg","payload":{"type":"user_message","item_id":"item-1","message":"diff example"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"a","input":"patch bytes"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"a","output":"failed","status":"failed"}}`,
		`{"type":"event_msg","payload":{"type":"item_started","item":{"type":"FileChange","changes":[],"status":"inProgress"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","changes":[],"status":"declined"}}}`,
		`{"type":"future","extra":1234567890123456789}`, `{"broken"`}, "\n"))
	put(t, p, orig)
	c := single(t, "codex", dir)
	s, e := Read(t.Context(), c)
	require.NoError(t, e)
	assert.Equal(t, 1, count(s, "message"))
	assert.Equal(t, 1, count(s, "tool_call"))
	assert.Equal(t, 2, count(s, "file_change"))
	assert.Equal(t, 1, count(s, "tool_result"))
	require.Len(t, s.Diagnostics, 1)
	assert.Contains(t, s.Diagnostics[0].Reason, "line 9")
	fixtureInfo, err := os.Stat(p)
	require.NoError(t, err)
	sourceInfo, err := os.Stat(c.Source)
	require.NoError(t, err)
	require.True(t, os.SameFile(fixtureInfo, sourceInfo))
	for _, ev := range s.Events {
		assert.Equal(t, c.Source, s.Records[ev.Record].Source)
	}
	assert.Equal(t, "failed", s.Events[3].Payload.(ToolResult).Status)
	assert.Equal(t, []int{2}, s.Events[1].AlsoRecorded)
	out := t.TempDir()
	id, e := Save(t.Context(), out, s)
	require.NoError(t, e)
	again, e := Save(t.Context(), out, s)
	require.NoError(t, e)
	assert.Equal(t, id, again)
	_, b, e := Original(t.Context(), out, id, 0)
	require.NoError(t, e)
	assert.Equal(t, orig, b)
	put(t, p, append(orig, []byte("\n{\"type\":\"new\"}\n")...))
	s, e = Read(t.Context(), c)
	require.NoError(t, e)
	id2, e := Save(t.Context(), out, s)
	require.NoError(t, e)
	assert.NotEqual(t, id, id2)
	hist, e := List(t.Context(), out, Filter{Session: c.Key})
	require.NoError(t, e)
	require.Len(t, hist, 2)
	assert.Equal(t, hist[0].Activity, hist[1].Activity)
	r := httptest.NewRequest("GET", "/captures?id="+id+"&record=7", nil)
	w := httptest.NewRecorder()
	View(out)(w, r)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), "1234567890123456789")
}
func TestSharedFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "rollout-mixed.jsonl")
	put(t, p, []byte(`{"type":"session_meta","payload":{"id":"one"}}
{"type":"response_item","payload":{"type":"message","content":"chosen"}}
{"type":"session_meta","payload":{"id":"two"}}
{"type":"response_item","payload":{"type":"message","content":"other-secret"}}
`))
	d, e := Discover(t.Context(), []Source{{Harness: "codex", Roots: []string{dir, dir}}})
	require.NoError(t, e)
	require.Len(t, d.Sessions, 2)
	for _, c := range d.Sessions {
		if c.ID != "one" {
			continue
		}
		s, e := Read(t.Context(), c)
		require.NoError(t, e)
		require.Len(t, s.Artifacts, 1)
		assert.Equal(t, "selected-lines", s.Artifacts[0].Format)
		assert.NotContains(t, string(s.Artifacts[0].Original), "other-secret")
		require.Len(t, s.Records, 2)
	}
}
func TestDatabasesAndWAL(t *testing.T) {
	for _, h := range []string{"hermes", "opencode"} {
		t.Run(h, func(t *testing.T) {
			dir := t.TempDir()
			file := map[string]string{"hermes": "state.db", "opencode": "opencode.db"}[h]
			path := filepath.Join(dir, file)
			db, e := sql.Open("sqlite3", uri(path))
			require.NoError(t, e)
			defer db.Close()
			_, e = db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0")
			require.NoError(t, e)
			var ddl string
			if h == "hermes" {
				ddl = `create table sessions(id text primary key,title text,source text,parent_session_id text);
 create table messages(id integer primary key,session_id text,role text,content text,timestamp real,extra blob);
 insert into sessions values('a','title','cli','parent'),('b','other-secret','cli',null);
 insert into messages values(1,'a','user','hi',1700000000,X'00FF'),(2,'b','user','other-secret',1700000002,null);`
			} else {
				ddl = `create table session(id text primary key,title text);
 create table session_v2(id text primary key,title text);
 create table session_message(id text primary key,session_id text,type text,seq int,data text);
 create table part(id text primary key,session_id text,data text);
 insert into session values('a','legacy'),('b','other-secret');
 insert into session_v2 values('a','title');
 insert into session_message values('m','a','assistant',1,'{"content":[{"type":"tool","id":"c","name":"edit","state":{"status":"error","input":{"from":"old"},"error":"missing"}}]}');
 insert into part values('p','a','{"type":"future","extra":123}'),('q','b','other-secret');`
			}
			_, e = db.Exec(ddl)
			require.NoError(t, e)
			before, e := os.ReadFile(path)
			require.NoError(t, e)
			d, e := Discover(t.Context(), []Source{{Harness: h, Roots: []string{dir}}})
			require.NoError(t, e)
			require.Len(t, d.Sessions, 2, "%v", d.Diagnostics)
			for _, c := range d.Sessions {
				if c.ID != "a" {
					continue
				}
				s, e := Read(t.Context(), c)
				require.NoError(t, e)
				b, e := json.Marshal(s)
				require.NoError(t, e)
				assert.NotContains(t, string(b), "other-secret")
				if h == "hermes" {
					assert.Contains(t, string(b), "parent_session_id")
					assert.Contains(t, string(b), "AP8=")
				} else {
					assert.Contains(t, string(b), "legacy")
					assert.Equal(t, 1, count(s, "tool_call"))
					assert.Equal(t, 1, count(s, "tool_result"))
					var buf bytes.Buffer
					require.NoError(t, WriteOpenCode(t.Context(), &buf, path, "a"))
					assert.NotContains(t, buf.String(), "other-secret")
				}
			}
			after, e := os.ReadFile(path)
			require.NoError(t, e)
			assert.Equal(t, before, after)
		})
	}
}
func TestDSHGenerations(t *testing.T) {
	dir := t.TempDir()
	enc, e := zstd.NewWriter(nil)
	require.NoError(t, e)
	defer enc.Close()
	for n := 0; n <= 4; n++ {
		name := "session.jsonl"
		if n > 0 {
			name = fmt.Sprintf("session.v%d.jsonl", n)
		}
		b := []byte(fmt.Sprintf("{\"type\":\"session\",\"version\":%d,\"id\":\"d\",\"cwd\":\"project\"}\n{\"type\":\"tool/call\",\"data\":{\"callId\":\"x\",\"name\":\"edit\"}}\n", n))
		if n == 3 {
			b = enc.EncodeAll(b, nil)
			name += ".zstd"
		}
		if n == 4 {
			b = append(b, '{')
		}
		put(t, filepath.Join(dir, name), b)
	}
	c := single(t, "dsh", dir)
	s, e := Read(t.Context(), c)
	require.NoError(t, e)
	require.Len(t, s.Artifacts, 5)
	assert.Equal(t, "session.v3.jsonl.zstd", filepath.Base(s.Selected))
	assert.Equal(t, 1, count(s, "tool_call"))
}
func TestPiAndAntigravity(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "pi", "p.jsonl"), []byte(`{"type":"session","id":"pi","version":3}
{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"hello"}}
{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":"a"}}
{"type":"message","id":"n3","parentId":"n1","message":{"role":"assistant","content":"b"}}
`))
	p := single(t, "pi", filepath.Join(dir, "pi"))
	s, e := Read(t.Context(), p)
	require.NoError(t, e)
	assert.Equal(t, "n1", s.Events[3].Parent)
	logs := filepath.Join(dir, "brain", "agy-id", ".system_generated", "logs")
	regular := []byte(`{"type":"USER_INPUT","step_index":0,"content":"ok"}`)
	put(t, filepath.Join(logs, "transcript.jsonl"), regular)
	put(t, filepath.Join(logs, "transcript_full.jsonl"), append(regular, []byte("\n{\"type\":\"PLANNER_RESPONSE\",\"step_index\":1,\"tool_calls\":[{\"name\":\"edit\"}]}\n{\"type\":\"GENERIC\",\"step_index\":2,\"error\":\"failed\"}")...))
	put(t, filepath.Join(dir, "conversations", "opaque.pb"), []byte{0, 1})
	d, e := Discover(t.Context(), []Source{{Harness: "antigravity", Roots: []string{dir}}})
	require.NoError(t, e)
	require.Len(t, d.Diagnostics, 1)
	require.Len(t, d.Sessions, 1)
	s, e = Read(t.Context(), d.Sessions[0])
	require.NoError(t, e)
	assert.Equal(t, "transcript_full.jsonl", filepath.Base(s.Selected))
	assert.Equal(t, 1, count(s, "tool_call"))
	assert.Equal(t, 1, count(s, "tool_result"))
	require.Len(t, s.Artifacts, 2)
	missing, e := Discover(t.Context(), []Source{{Harness: "pi", Roots: []string{filepath.Join(dir, "absent")}}})
	require.NoError(t, e)
	assert.Empty(t, missing.Diagnostics)
	assert.Empty(t, missing.Sessions)
}
func TestExternalCorpora(t *testing.T) {
	root := os.Getenv("HARNESS_TEST_CORPORA")
	if root == "" {
		t.Skip("set HARNESS_TEST_CORPORA to the pinned public fixture checkouts")
	}
	for _, tc := range []struct {
		h, path, name string
		calls         int
	}{{"codex", "agentminutes/harness/codex/testdata/probes.jsonl", "rollout-probes.jsonl", 4}, {"antigravity", "agentminutes/harness/antigravity/testdata/probes.jsonl", "transcript.jsonl", 6}, {"codex", "bench/Resources/Fixtures/stage0/agents/codex/small.jsonl", "rollout-small.jsonl", -1}} {
		b, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.path)))
		require.NoError(t, e)
		dir := t.TempDir()
		put(t, filepath.Join(dir, tc.name), b)
		if tc.calls < 0 {
			d, e := Discover(t.Context(), []Source{{Harness: tc.h, Roots: []string{dir}}})
			require.NoError(t, e)
			require.Len(t, d.Sessions, 2)
			lines := map[int]string{}
			for _, c := range d.Sessions {
				s, e := Read(t.Context(), c)
				require.NoError(t, e)
				require.Equal(t, "selected-lines", s.Artifacts[0].Format)
				for _, r := range s.Records {
					require.NotContains(t, lines, r.Line)
					lines[r.Line] = r.Raw
				}
			}
			var rebuilt strings.Builder
			for i := 1; i <= len(lines); i++ {
				rebuilt.WriteString(lines[i])
			}
			assert.Equal(t, b, []byte(rebuilt.String()))
			continue
		}
		s, e := Read(t.Context(), single(t, tc.h, dir))
		require.NoError(t, e)
		assert.Equal(t, b, s.Artifacts[0].Original)
		assert.NotEmpty(t, s.Events)
		if tc.calls >= 0 {
			assert.Equal(t, tc.calls, count(s, "tool_call"))
			assert.Equal(t, tc.calls, count(s, "tool_result"))
		}
	}
}
func TestRawTimestamp(t *testing.T) {
	assert.Equal(t, time.UnixMilli(1700000000000).UnixMilli(), milliseconds(json.Number("1700000000")))
}
