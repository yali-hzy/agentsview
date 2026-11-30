// Package evidence preserves the native records behind selected local sessions.
package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

type Object = map[string]any
type Candidate struct {
	Key        string
	Harness    string
	ID         string
	Source     string
	Paths      []string
	Project    string
	Title      string
	Activity   int64
	TimeSource string
	Client     string
}
type Diagnostic struct{ Path, Reason string }
type Discovery struct {
	Sessions    []Candidate
	Diagnostics []Diagnostic
}
type Artifact struct {
	Path, Format, Hash string
	Original           []byte `json:"-"`
}
type Record struct {
	Source         string
	Line           int               `json:",omitempty"`
	Table          string            `json:",omitempty"`
	Key            any               `json:",omitempty"`
	Fields         Object            `json:",omitempty"`
	StorageClasses map[string]string `json:",omitempty"`
	Raw            string            `json:",omitempty"`
}
type Event struct {
	Session      string
	Order        int
	NativeType   string
	Time         any
	Record       int
	AlsoRecorded []int `json:",omitempty"`
	Node, Parent any
	Kind         string
	Payload      payload
}
type Snapshot struct {
	Version     int
	Session     Candidate
	Selected    string
	Artifacts   []Artifact
	Records     []Record
	Events      []Event
	Diagnostics []Diagnostic
}

type Message struct {
	Role    string
	Content any
}
type Reasoning struct{ Content any }
type Attachment struct{ Reference any }
type ToolCall struct{ ID, Name, Arguments any }
type ToolResult struct{ ID, Output, Status any }
type FileChange struct{ Changes, Stage any }
type Permission struct{ Details any }
type Branch struct{ Details any }
type Compaction struct{ Details any }
type Usage struct{ Counters any }
type Error struct{ Details any }
type Unknown struct{ NativeType string }

type payload interface{ kind() string }

// UnmarshalJSON restores the concrete payload for archived events.
func (e *Event) UnmarshalJSON(b []byte) error {
	type fields Event
	var wire struct {
		*fields
		Payload json.RawMessage
	}
	wire.fields = (*fields)(e)
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&wire); err != nil {
		return err
	}
	switch e.Kind {
	case "message":
		e.Payload = &Message{}
	case "reasoning":
		e.Payload = &Reasoning{}
	case "attachment":
		e.Payload = &Attachment{}
	case "tool_call":
		e.Payload = &ToolCall{}
	case "tool_result":
		e.Payload = &ToolResult{}
	case "file_change":
		e.Payload = &FileChange{}
	case "permission":
		e.Payload = &Permission{}
	case "branch":
		e.Payload = &Branch{}
	case "compaction":
		e.Payload = &Compaction{}
	case "usage":
		e.Payload = &Usage{}
	case "error":
		e.Payload = &Error{}
	case "unknown":
		e.Payload = &Unknown{}
	default:
		return fmt.Errorf("unsupported event kind %q", e.Kind)
	}
	p := json.NewDecoder(bytes.NewReader(wire.Payload))
	p.UseNumber()
	return p.Decode(e.Payload)
}

func (Message) kind() string    { return "message" }
func (Reasoning) kind() string  { return "reasoning" }
func (Attachment) kind() string { return "attachment" }
func (ToolCall) kind() string   { return "tool_call" }
func (ToolResult) kind() string { return "tool_result" }
func (FileChange) kind() string { return "file_change" }
func (Permission) kind() string { return "permission" }
func (Branch) kind() string     { return "branch" }
func (Compaction) kind() string { return "compaction" }
func (Usage) kind() string      { return "usage" }
func (Error) kind() string      { return "error" }
func (Unknown) kind() string    { return "unknown" }

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func object(a any) Object  { v, _ := a.(map[string]any); return v }
func str(a any) string     { s, _ := a.(string); return s }
func first(m Object, keys ...string) any {
	for _, k := range keys {
		if v := m[k]; v != nil {
			return v
		}
	}
	return nil
}
func milliseconds(v any) int64 {
	if s, ok := v.(string); ok {
		if t, e := time.Parse(time.RFC3339Nano, s); e == nil {
			return t.UnixMilli()
		}
	}
	n, e := strconv.ParseFloat(fmt.Sprint(v), 64)
	if e != nil || n <= 0 {
		return 0
	}
	if n < 1e11 {
		return int64(n * 1000)
	}
	return int64(n)
}
func (s *Snapshot) event(ref int, native string, stamp any, node Object, p payload) {
	s.Events = append(s.Events, Event{Session: s.Session.Key, Order: len(s.Events) + 1, NativeType: native, Time: stamp, Record: ref, Node: node["id"], Parent: node["parentId"], Kind: p.kind(), Payload: p})
	if ms := milliseconds(stamp); ms > 0 && (s.Session.TimeSource != "event" || ms > s.Session.Activity) {
		s.Session.Activity = ms
		s.Session.TimeSource = "event"
	}
}
func parseJSON(data []byte) (Object, error) {
	var v Object
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !json.Valid(data) {
		return nil, fmt.Errorf("invalid JSON")
	}
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if v == nil {
		return nil, fmt.Errorf("expected object")
	}
	return v, nil
}
