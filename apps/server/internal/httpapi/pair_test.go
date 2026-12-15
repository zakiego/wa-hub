package httpapi

import (
	"net/http"
	"testing"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/tokens"
	w "github.com/zakiego/wa-hub/internal/watest"
)

type pairSetup struct {
	t      *testing.T
	app    http.Handler
	vorneo db.DB
	other  db.DB
	token  string
	logs   *logs
}

// newPairSetup is two accounts behind the dashboard (DevIdentity), with
// vorneo parked as logged out, and a read and triage token for both.
func newPairSetup(t *testing.T) *pairSetup {
	t.Helper()
	v, o := w.FreshDB(t, "vorneo"), w.FreshDB(t, "personal")
	token, rec := tokens.Mint("test", []string{"vorneo", "personal"}, []string{"read", "triage"}, NOW)
	l := &logs{}
	h, err := New(Options{
		Accounts: []AccountCtx{
			{Account: accounts.Of("vorneo", nil), DB: v},
			{Account: accounts.Of("personal", nil), DB: o},
		},
		Tokens:      tokens.Memory([]tokens.Record{rec}),
		DevIdentity: "zaki@example.com",
		Now:         func() int64 { return NOW },
		Log:         l.add,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &pairSetup{t: t, app: h, vorneo: v, other: o, token: token, logs: l}
	s.park(v, pairing.ReasonLoggedOut)
	return s
}

func (s *pairSetup) park(d db.DB, reason string) {
	s.t.Helper()
	if err := store.New(d, true, "all").SetSocket(bg, "parked", &reason, NOW-60_000); err != nil {
		s.t.Fatal(err)
	}
}

func (s *pairSetup) dash(method, query, body string, headers ...string) answer {
	h := map[string]string{"sec-fetch-site": "same-origin"}
	for i := 0; i+1 < len(headers); i += 2 {
		h[headers[i]] = headers[i+1]
	}
	return serve(s.app, method, "/app/api/accounts/vorneo/pair"+query, h, body)
}

func TestPairIsDashboardOnly(t *testing.T) {
	s := newPairSetup(t)
	bearer := map[string]string{"authorization": "Bearer " + s.token, "x-actor": "bot"}
	for _, m := range []string{"GET", "POST", "DELETE"} {
		r := serve(s.app, m, "/v1/accounts/vorneo/pair", bearer, `{"phone":"6285123456789"}`)
		want(t, m+" over /v1", r.status, 404)
	}
	if p, _ := pairing.Get(bg, s.vorneo, "vorneo"); p != nil {
		t.Fatal("a bearer token started a pairing")
	}
	// The status a token reads carries no code either.
	if _, ok := serve(s.app, "GET", "/v1/accounts/vorneo/status", bearer, "").body["pair"]; ok {
		t.Error("status exposes the pair request")
	}
}

func TestPairStartReadCancel(t *testing.T) {
	s := newPairSetup(t)
	g := s.dash("GET", "", "")
	want(t, "get", g.status, 200)
	want(t, "relinkable", g.body["relinkable"], true)
	want(t, "no pair yet", g.body["pair"], nil)

	r := s.dash("POST", "", `{"phone":"0851-2345-6789"}`)
	want(t, "start", r.status, 201)
	p := r.body["pair"].(map[string]any)
	want(t, "normalized", p["phone"], "6285123456789")
	want(t, "status", p["status"], "requested")
	want(t, "actor", p["actor"], "zaki@example.com")
	want(t, "deadline", p["expiresAt"], float64(NOW+pairing.RequestTTLMs))
	if !s.logs.has("[pair] vorneo: pairing requested by zaki@example.com for 62…6789") {
		t.Errorf("logs %v", s.logs.lines)
	}
	if s.logs.has("6285123456789") {
		t.Error("the full number reached the log")
	}

	// The ingest writes a code; the dashboard reads it.
	id := p["id"].(string)
	if _, err := pairing.Take(bg, s.vorneo, "vorneo", NOW); err != nil {
		t.Fatal(err)
	}
	if err := pairing.SetCode(bg, s.vorneo, "vorneo", id, "ABCD-EFGH", NOW); err != nil {
		t.Fatal(err)
	}
	got := s.dash("GET", "", "").body["pair"].(map[string]any)
	want(t, "code", got["code"], "ABCD-EFGH")

	// "Minta kode baru" while one is in flight replaces it, even though the
	// health row no longer reads relinkable once the ingest took it.
	if err := store.New(s.vorneo, true, "all").SetSocket(bg, "connecting", nil, NOW); err != nil {
		t.Fatal(err)
	}
	again := s.dash("POST", "", `{"phone":"+62 851 2345 6789"}`)
	want(t, "again", again.status, 201)
	newID := again.body["pair"].(map[string]any)["id"].(string)
	if newID == id {
		t.Fatal("same id")
	}

	want(t, "cancel old", s.dash("DELETE", "?id="+id, "").status, 404)
	want(t, "cancel without id", s.dash("DELETE", "", "").status, 400)
	want(t, "cancel", s.dash("DELETE", "?id="+newID, "").status, 200)
	cur, _ := pairing.Get(bg, s.vorneo, "vorneo")
	if cur.Status != pairing.StatusCancelled || cur.Phone != nil {
		t.Fatalf("after cancel %+v", cur)
	}
}

func TestPairRefusals(t *testing.T) {
	s := newPairSetup(t)
	want(t, "bad number", s.dash("POST", "", `{"phone":"halo"}`).body["code"], "phone")
	want(t, "cross-site", s.dash("POST", "", `{"phone":"6285123456789"}`, "sec-fetch-site", "cross-site").status, 403)
	want(t, "cross-site cancel", s.dash("DELETE", "?id=x", "", "sec-fetch-site", "same-site").status, 403)
	want(t, "foreign origin", serve(s.app, "POST", "/app/api/accounts/vorneo/pair", map[string]string{"origin": "https://evil.example"}, `{"phone":"6285123456789"}`).status, 403)
	want(t, "text/plain", serve(s.app, "POST", "/app/api/accounts/vorneo/pair", map[string]string{"sec-fetch-site": "same-origin", "content-type": "text/plain"}, "").status, 415)

	// Another account holds the number: never two of ours on one number.
	if err := store.New(s.other, true, "all").SetMe(bg, "6285123456789@s.whatsapp.net", ""); err != nil {
		t.Fatal(err)
	}
	r := s.dash("POST", "", `{"phone":"0851 2345 6789"}`)
	want(t, "in use", r.status, 409)
	want(t, "in use code", r.body["code"], "number_in_use")
	// Or is pairing it right now.
	if _, err := pairing.Create(bg, s.other, "personal", "6285100000000", "x", NOW); err != nil {
		t.Fatal(err)
	}
	want(t, "being paired", s.dash("POST", "", `{"phone":"6285100000000"}`).body["code"], "number_in_use")

	// The archive was linked to another number: confirm first.
	if err := store.New(s.vorneo, true, "all").SetMe(bg, "6285111111111@s.whatsapp.net", ""); err != nil {
		t.Fatal(err)
	}
	d := s.dash("POST", "", `{"phone":"6285122222222"}`)
	want(t, "differs", d.body["code"], "number_differs")
	want(t, "previous", d.body["previous"], "6285111111111")
	want(t, "confirmed", s.dash("POST", "", `{"phone":"6285122222222","newNumber":true}`).status, 201)
	want(t, "the same number needs no confirm", s.dash("POST", "", `{"phone":"6285111111111"}`).status, 201)

	// Parked for a reason a pairing doesn't fix, with nothing in flight.
	t2 := newPairSetup(t)
	t2.park(t2.vorneo, "forbidden: the account may be restricted or banned")
	r = t2.dash("POST", "", `{"phone":"6285123456789"}`)
	want(t, "restricted", r.status, 409)
	want(t, "restricted code", r.body["code"], "not_relinkable")
	want(t, "restricted get", t2.dash("GET", "", "").body["relinkable"], false)
}

func TestPairReadExpiresAndClearsTheNumber(t *testing.T) {
	s := newPairSetup(t)
	if _, err := pairing.Create(bg, s.vorneo, "vorneo", "6285123456789", "zaki", NOW-pairing.RequestTTLMs); err != nil {
		t.Fatal(err)
	}
	p := s.dash("GET", "", "").body["pair"].(map[string]any)
	want(t, "expired", p["status"], "expired")
	want(t, "number cleared", p["phone"], nil)
}
