package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"time"
)

// short formats a duration as "45m", "3h", or "1h20m".
func short(d time.Duration) string {
	d = d.Round(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	default:
		return fmt.Sprintf("%dh%dm", h, m)
	}
}

var page = template.Must(template.New("page").Funcs(template.FuncMap{
	"ago": func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		d := time.Since(t)
		switch {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return short(d/time.Minute*time.Minute) + " ago"
		case d < 48*time.Hour:
			return short(d/time.Hour*time.Hour) + " ago"
		default:
			return t.Format("2006-01-02 15:04")
		}
	},
	"until": func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		d := time.Until(t)
		if d < 30*time.Second {
			return "now"
		}
		return "in " + short(d)
	},
	"iso": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(time.RFC3339)
	},
}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="60">
<title>DreamDNS Updater</title>
<style>
:root { --bg:#f7f7f8; --fg:#1d1d1f; --muted:#6e6e73; --card:#fff; --line:#e3e3e6; --ok:#1a7f37; --warn:#9a6700; --err:#cf222e; }
@media (prefers-color-scheme: dark) { :root { --bg:#111214; --fg:#e8e8ea; --muted:#9a9aa0; --card:#1b1c1f; --line:#2c2d31; --ok:#3fb950; --warn:#d29922; --err:#f85149; } }
* { box-sizing:border-box; }
body { margin:0; background:var(--bg); color:var(--fg); font:15px/1.45 system-ui,-apple-system,Segoe UI,sans-serif; }
main { max-width:900px; margin:0 auto; padding:24px 16px; }
h1 { font-size:20px; margin:0 0 4px; }
.meta { color:var(--muted); margin-bottom:16px; display:flex; flex-wrap:wrap; gap:4px 18px; align-items:center; }
.meta b { color:var(--fg); font-family:ui-monospace,monospace; font-weight:600; }
.card { background:var(--card); border:1px solid var(--line); border-radius:10px; overflow-x:auto; }
table { width:100%; border-collapse:collapse; }
th, td { text-align:left; padding:10px 14px; border-bottom:1px solid var(--line); white-space:nowrap; }
tr:last-child td { border-bottom:0; }
th { font-size:12px; text-transform:uppercase; letter-spacing:.04em; color:var(--muted); font-weight:600; }
td.ip { font-family:ui-monospace,monospace; }
td.num { text-align:right; font-variant-numeric:tabular-nums; }
.st { font-weight:600; }
.ok, .updated, .created { color:var(--ok); }
.pending { color:var(--warn); }
.error { color:var(--err); }
.err { color:var(--err); font-size:13px; white-space:normal; padding-top:0; }
.banner { background:var(--card); border:1px solid var(--err); color:var(--err); border-radius:10px; padding:10px 14px; margin-bottom:16px; }
button { font:inherit; padding:4px 12px; border-radius:6px; border:1px solid var(--line); background:var(--card); color:var(--fg); cursor:pointer; }
</style>
</head>
<body><main>
<h1>DreamDNS Updater</h1>
<div class="meta">
  <span>Public IP: <b>{{if .PublicIP}}{{.PublicIP}}{{else}}unknown{{end}}</b></span>
  <span title="{{iso .LastRun}}">Last check: {{ago .LastRun}}</span>
  <span title="{{iso .NextRun}}">Next check: {{until .NextRun}}</span>
  <form method="post" action="check"><button type="submit">Check now</button></form>
</div>
{{if .LastError}}<div class="banner">{{.LastError}}</div>{{end}}
<div class="card"><table>
<thead><tr><th>Hostname</th><th>Points to</th><th class="num">Changes</th><th>Last changed</th><th>Status</th></tr></thead>
<tbody>
{{range .Records}}
<tr>
  <td>{{.FQDN}}</td>
  <td class="ip">{{if .CurrentIP}}{{.CurrentIP}}{{else}}—{{end}}</td>
  <td class="num">{{.Changes}}</td>
  <td title="{{iso .LastChange}}">{{ago .LastChange}}</td>
  <td class="st {{.Status}}">{{.Status}}</td>
</tr>
{{if .Error}}<tr><td colspan="5" class="err">{{.Error}}</td></tr>{{end}}
{{end}}
</tbody>
</table></div>
</main></body>
</html>`))

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = page.Execute(w, a.state.Snapshot(a.order))
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(a.state.Snapshot(a.order))
	})
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		a.requestCheck()
		http.Redirect(w, r, "./", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}
