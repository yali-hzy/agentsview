package evidence

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"time"
)

var view = template.Must(template.New("captures").Funcs(template.FuncMap{
	"pretty": func(v any) string { b, _ := json.MarshalIndent(v, "", "  "); return string(b) },
	"when": func(ms int64) string {
		if ms <= 0 {
			return "—"
		}
		return time.UnixMilli(ms).Format(time.RFC3339)
	},
}).Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>本机会话导出</title><style>body{font:16px/1.55 system-ui,sans-serif;max-width:76rem;margin:2rem auto;padding:0 1rem;color:#20262c}nav,form{display:flex;gap:1em;flex-wrap:wrap}table{width:100%;text-align:left;border-collapse:collapse}td,th,details{padding:.5rem;border-bottom:1px solid #ddd}pre{white-space:pre-wrap;overflow-wrap:anywhere}code{overflow-wrap:anywhere}input{max-width:12rem}</style>
<nav><a href="/captures">已导出会话</a><a href="/">AgentsView 搜索与浏览</a></nav>
{{if .Snapshot}}<h1>{{.Snapshot.Session.ID}}</h1><p>{{.Snapshot.Session.Harness}} · {{.Snapshot.Session.Project}} · <code>{{.Snapshot.Selected}}</code></p>
<a href="/captures?session={{.Snapshot.Session.Key}}">历史快照</a> · <a href="/sessions/{{.Snapshot.Session.Key}}">在 AgentsView 中查看</a>
{{range .Snapshot.Diagnostics}}<p>{{.Path}} · {{.Reason}}</p>{{end}}
{{range $i,$a:=.Snapshot.Artifacts}}<p><a href="/captures?id={{$.ID}}&amp;artifact={{$i}}">下载 {{$a.Format}}</a> · {{$a.Path}}</p>{{end}}
{{range .Snapshot.Events}}<details><summary>{{.Order}} · <b>{{.Kind}}</b> · {{.NativeType}}{{with index $.Notes .Order}} · {{.}}{{end}}</summary><pre>{{pretty .Payload}}</pre><a href="/captures?id={{$.ID}}&amp;record={{.Record}}">查看源记录 {{.Record}}</a>{{range .AlsoRecorded}} · <a href="/captures?id={{$.ID}}&amp;record={{.}}">源记录 {{.}}</a>{{end}}</details>{{end}}
{{else}}<h1>已导出会话</h1><form><label>Harness <input name="harness" value="{{.Filter.Harness}}"></label><label>项目 <input name="project" value="{{.Filter.Project}}"></label><label>来源 <input name="source" value="{{.Filter.Source}}"></label><label>搜索 <input name="q" value="{{.Filter.Query}}"></label><button>筛选</button></form>
<table><tr><th>会话</th><th>Harness / 项目</th><th>最近活动</th><th>状态</th></tr>{{range .Entries}}<tr><td><a href="/captures?id={{.Snapshot}}">{{if .Title}}{{.Title}}{{else}}{{.NativeID}}{{end}}</a></td><td>{{.Harness}} · {{.Project}}</td><td>{{when .Activity}}</td><td>{{if .Partial}}部分{{else}}可读取{{end}}</td></tr>{{end}}</table>{{end}}</html>`))

func View(dir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		id := q.Get("id")
		ctx := r.Context()
		f := Filter{q.Get("harness"), q.Get("source"), q.Get("project"), q.Get("q"), q.Get("session")}
		var page struct {
			Entries  []Entry
			Snapshot *Snapshot
			ID       string
			Filter   Filter
			Notes    map[int]string
		}
		page.Filter = f
		page.ID = id
		var err error
		if id == "" {
			page.Entries, err = List(ctx, dir, f)
		} else if q.Has("artifact") {
			i, e := strconv.Atoi(q.Get("artifact"))
			if e != nil {
				http.Error(w, "invalid artifact", 400)
				return
			}
			_, b, e := Original(ctx, dir, id, i)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment")
			_, _ = w.Write(b)
			return
		} else {
			var raw []byte
			raw, err = Manifest(ctx, dir, id)
			if err == nil {
				page.Snapshot = &Snapshot{}
				d := json.NewDecoder(bytes.NewReader(raw))
				d.UseNumber()
				err = d.Decode(page.Snapshot)
				if err == nil {
					page.Notes = eventNotes(page.Snapshot.Events)
				}
			}
			if err == nil && q.Has("record") {
				n, e := strconv.Atoi(q.Get("record"))
				if e != nil || n < 0 || n >= len(page.Snapshot.Records) {
					http.Error(w, "invalid record", 400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				_ = enc.Encode(page.Snapshot.Records[n])
				return
			}
		}
		if err != nil {
			http.Error(w, fmt.Sprint(err), 404)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = view.Execute(w, page)
	}
}
