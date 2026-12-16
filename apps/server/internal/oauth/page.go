package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
)

type pageAccount struct {
	ID      string
	Label   string
	Checked bool
}

type pageData struct {
	Client   string
	Host     string
	Email    string
	Request  string
	Accounts []pageAccount
	Error    string
	// Unknown is a redirect host that isn't Claude's or loopback.
	Unknown bool
}

// submitOnce stops a double click from spending the one-use request twice.
const submitOnce = `document.querySelector("form").addEventListener("submit",function(e){if(this.dataset.sent)e.preventDefault();this.dataset.sent="1"})`

var csp = func() string {
	sum := sha256.Sum256([]byte(submitOnce))
	return "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; frame-ancestors 'none'; base-uri 'none'"
}()

// The consent page. Server-rendered so the authorize query never passes
// through the dashboard's client router. Colors are the dashboard's tokens
// (web/src/styles.css); copy is Indonesian like the dashboard.
var pageTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<meta name="referrer" content="same-origin">
<title>{{if .Request}}Izinkan {{.Client}}{{else}}Tidak bisa melanjutkan{{end}} · wa-hub</title>
<link rel="icon" href="/app/favicon.svg" type="image/svg+xml">
<style>
:root {
  color-scheme: light dark;
  --canvas: light-dark(#f5f5f6, #08090a);
  --base: light-dark(#fff, #0f1011);
  --control: light-dark(#fff, #141516);
  --tint: light-dark(#f0f0f2, #18191b);
  --line: light-dark(#e2e2e5, #23252a);
  --hairline: light-dark(#ececef, #1b1c1e);
  --strong: light-dark(#1b1c1f, #f7f8f8);
  --text: light-dark(#282a30, #e2e4e7);
  --label: light-dark(#3c4149, #b4b9c1);
  --subtle: light-dark(#6b6a73, #8a8f98);
  --brand: #5e6ad2;
  --brand-hover: light-dark(#4f5bc4, #535fc6);
  --bad-text: light-dark(#c42b2b, #f28b8b);
  --warn-text: light-dark(#a8530a, #f2a368);
  --ease-out: cubic-bezier(0.215, 0.61, 0.355, 1);
  --shade: light-dark(#0000000f, #00000066);
}
* { box-sizing: border-box; }
html, body { margin: 0; }
html { -webkit-tap-highlight-color: transparent; }
body {
  min-height: 100dvh;
  display: grid;
  place-items: center;
  padding: 24px 16px;
  background: var(--canvas);
  color: var(--text);
  font: 13px/1.5 "Inter Variable", Inter, ui-sans-serif, system-ui, -apple-system, sans-serif;
  -webkit-font-smoothing: antialiased;
}
main {
  width: 100%;
  max-width: 400px;
  background: var(--base);
  border: 1px solid var(--line);
  border-radius: 12px;
  box-shadow: 0 4px 24px var(--shade), 0 1px 2px var(--shade);
  padding: 24px;
}
.brand { display: flex; align-items: center; gap: 8px; color: var(--strong); font-size: 13px; font-weight: 590; }
.brand svg { width: 20px; height: 20px; }
h1 { margin: 16px 0 4px; color: var(--strong); font-size: 18px; line-height: 24px; font-weight: 590; letter-spacing: -0.012em; text-wrap: balance; overflow-wrap: anywhere; }
.meta { margin: 0; color: var(--subtle); overflow-wrap: anywhere; }
.meta b { color: var(--label); font-weight: 510; }
fieldset { margin: 20px 0 0; padding: 0; border: 0; }
legend { padding: 0; margin-bottom: 8px; color: var(--label); font-weight: 510; }
.accounts { display: flex; flex-direction: column; gap: 4px; }
label.acc {
  display: flex; align-items: center; gap: 10px;
  min-height: 40px; padding: 8px 12px;
  border: 1px solid var(--line); border-radius: 8px;
  background: var(--control); cursor: pointer;
  touch-action: manipulation; user-select: none;
  transition: background-color 150ms var(--ease-out);
}
label.acc span { min-width: 0; flex: 1; color: var(--text); overflow-wrap: anywhere; }
input[type=checkbox] { width: 16px; height: 16px; margin: 0; accent-color: var(--brand); flex: none; }
input[type=checkbox]:focus-visible, button:focus-visible { outline: 2px solid var(--brand); outline-offset: 2px; }
.note { margin: 12px 0 0; color: var(--subtle); }
.error { margin: 12px 0 0; color: var(--bad-text); font-weight: 510; }
.warn { margin: 12px 0 0; color: var(--warn-text); font-weight: 510; }
.actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 24px; }
button {
  height: 32px; padding: 0 14px;
  border-radius: 6px; border: 1px solid transparent;
  font: inherit; font-weight: 510; cursor: pointer;
  touch-action: manipulation; user-select: none;
  transition: background-color 150ms var(--ease-out), transform 100ms var(--ease-out);
}
button:active { transform: scale(0.97); }
.secondary { background: var(--control); border-color: var(--line); color: var(--text); }
.primary { background: var(--brand); color: #fff; }
@media (hover: hover) and (pointer: fine) {
  label.acc:hover { background: var(--tint); transition-duration: 0ms; }
  button:hover { transition-duration: 0ms, 100ms; }
  .secondary:hover { background: var(--tint); }
  .primary:hover { background: var(--brand-hover); }
}
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
</style>
</head>
<body>
<main>
  <div class="brand">
    <svg viewBox="0 0 32 32" aria-hidden="true"><rect width="32" height="32" rx="8" fill="var(--strong)"/><path fill="var(--base)" d="M9 10h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2h-7l-4 3.5V21H9a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2Z"/></svg>
    wa-hub
  </div>
{{- if .Request}}
  <h1>Izinkan {{.Client}} membaca arsip WhatsApp</h1>
  <p class="meta">Sebagai <b>{{.Email}}</b> · kembali ke <b>{{.Host}}</b></p>
  <form method="post" action="/app/oauth/authorize">
    <input type="hidden" name="request" value="{{.Request}}">
    <fieldset>
      <legend>Akun</legend>
      <div class="accounts">
      {{- range .Accounts}}
        <label class="acc"><input type="checkbox" name="account" value="{{.ID}}"{{if .Checked}} checked{{end}}><span>{{.Label}}</span></label>
      {{- end}}
      </div>
    </fieldset>
    {{- if .Unknown}}
    <p class="warn">Bukan Claude. Lanjutkan hanya jika kamu yang memulai.</p>
    {{- end}}
    {{- if .Error}}
    <p class="error" role="alert">{{.Error}}</p>
    {{- else if not .Unknown}}
    <p class="note">Hanya baca.</p>
    {{- end}}
    <div class="actions">
      <button class="secondary" type="submit" name="action" value="deny" formnovalidate>Batal</button>
      <button class="primary" type="submit" name="action" value="allow">Izinkan</button>
    </div>
  </form>
  <script>{{.Script}}</script>
{{- else}}
  <h1>Tidak bisa melanjutkan</h1>
  <p class="meta" role="alert">{{.Error}}</p>
{{- end}}
</main>
</body>
</html>
`))

func (s *Server) page(w http.ResponseWriter, status int, d pageData) error {
	h := w.Header()
	h.Set("content-type", "text/html; charset=utf-8")
	h.Set("cache-control", "no-store")
	h.Set("x-frame-options", "DENY")
	h.Set("content-security-policy", csp)
	w.WriteHeader(status)
	return pageTmpl.Execute(w, struct {
		pageData
		Script template.JS
	}{d, template.JS(submitOnce)})
}
