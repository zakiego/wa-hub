package pairing

import (
	"context"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var bg = context.Background()

const now int64 = 1_800_000_000_000

func str(s string) *string { return &s }

func TestNormalizePhone(t *testing.T) {
	ok := map[string]string{
		"0851-2345-6789":      "6285123456789",
		"0851 2345 6789":      "6285123456789",
		"+62 851 2345 6789":   "6285123456789",
		"+62 (851) 2345.6789": "6285123456789",
		"6285123456789":       "6285123456789",
		"851 2345 6789":       "6285123456789",
		"0062 851 2345 6789":  "6285123456789",
		"+852 9123 4567":      "85291234567",
		"  0812345678 ":       "62812345678",
	}
	for in, want := range ok {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "08123", "+0851 2345 6789", "0851-2345-678x", "62 851 2345 6789 0123", "phone"} {
		if got, err := NormalizePhone(in); err == nil {
			t.Errorf("NormalizePhone(%q) = %q, want an error", in, got)
		}
	}
}

func TestRelinkable(t *testing.T) {
	yes := []string{ReasonLoggedOut, ReasonNotPaired, "not paired: set WA_PAIR_NUMBER to the account's number and restart its ingest container", "pairing failed 5 times; ...", ReasonExpired, ReasonCancelled}
	for _, r := range yes {
		if !Relinkable("parked", str(r)) {
			t.Errorf("parked %q should be relinkable", r)
		}
	}
	no := []string{"forbidden: the account may be restricted or banned", "client outdated: update whatsmeow and redeploy", "replaced: another session took over this device", "temporarily restricted by WhatsApp (463)"}
	for _, r := range no {
		if Relinkable("parked", str(r)) {
			t.Errorf("parked %q should not be relinkable", r)
		}
	}
	if Relinkable("open", str(ReasonLoggedOut)) || Relinkable("closed", nil) || Relinkable("parked", nil) {
		t.Error("only a parked socket is relinkable")
	}
}

func fresh(t *testing.T) db.DB { return w.FreshDB(t, "vorneo") }

func TestCreateTakeCodePaired(t *testing.T) {
	d := fresh(t)
	if r, err := Get(bg, d, "vorneo"); err != nil || r != nil {
		t.Fatalf("Get on an empty table = %v, %v", r, err)
	}
	r, err := Create(bg, d, "vorneo", "6285123456789", "zaki@example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != StatusRequested || *r.Phone != "6285123456789" || r.ExpiresAt != now+RequestTTLMs || len(r.ID) != 24 {
		t.Fatalf("created %+v", r)
	}
	q := Queue{DB: d}
	got, err := q.Take(bg, now+1)
	if err != nil || got == nil || got.ID != r.ID || got.Status != StatusTaken {
		t.Fatalf("Take = %+v, %v", got, err)
	}
	if err := q.SetCode(bg, r.ID, "ABCD-EFGH", now+2); err != nil {
		t.Fatal(err)
	}
	cur, _ := q.Current(bg, now+3)
	if cur.Status != StatusCode || *cur.Code != "ABCD-EFGH" || *cur.CodeExpiresAt != now+2+CodeTTLMs {
		t.Fatalf("after SetCode %+v", cur)
	}
	if err := q.Finish(bg, r.ID, StatusPaired, "", now+4); err != nil {
		t.Fatal(err)
	}
	cur, _ = q.Current(bg, now+5)
	if cur.Status != StatusPaired || cur.Phone != nil || cur.Code != nil || cur.Active() {
		t.Fatalf("after Finish %+v", cur)
	}
	// An ended request is never taken again.
	if again, _ := q.Take(bg, now+6); again != nil {
		t.Fatalf("took an ended request: %+v", again)
	}
}

func TestSweepExpiresAndClearsTheNumber(t *testing.T) {
	d := fresh(t)
	r, _ := Create(bg, d, "vorneo", "6285123456789", "zaki", now)
	_ = SetCode(bg, d, "vorneo", r.ID, "X", now) // not taken: no effect
	if cur, _ := Sweep(bg, d, "vorneo", now+RequestTTLMs-1); cur.Status != StatusRequested || cur.Code != nil {
		t.Fatalf("before the deadline %+v", cur)
	}
	cur, err := Sweep(bg, d, "vorneo", now+RequestTTLMs)
	if err != nil || cur.Status != StatusExpired || cur.Phone != nil || *cur.Detail != ReasonExpired {
		t.Fatalf("after the deadline %+v, %v", cur, err)
	}
	if got, _ := Take(bg, d, "vorneo", now+RequestTTLMs); got != nil {
		t.Fatal("took an expired request")
	}
}

func TestCreateSupersedesAndStaleWritesMiss(t *testing.T) {
	d := fresh(t)
	first, _ := Create(bg, d, "vorneo", "6285123456789", "zaki", now)
	_, _ = Take(bg, d, "vorneo", now)
	second, _ := Create(bg, d, "vorneo", "6285123456780", "zaki", now+10)
	if second.ID == first.ID || second.Status != StatusRequested || second.Code != nil {
		t.Fatalf("second %+v", second)
	}
	// The first request's writes land nowhere.
	_ = SetCode(bg, d, "vorneo", first.ID, "OLD", now+11)
	_ = Finish(bg, d, "vorneo", first.ID, StatusFailed, "x", now+11)
	if ok, _ := Cancel(bg, d, "vorneo", first.ID, now+11); ok {
		t.Error("cancelled a superseded request")
	}
	cur, _ := Get(bg, d, "vorneo")
	if cur.ID != second.ID || cur.Status != StatusRequested || cur.Code != nil || *cur.Phone != "6285123456780" {
		t.Fatalf("after stale writes %+v", cur)
	}
	if n := db.Int(must(d.Get(bg, "SELECT count(*) AS n FROM pair_requests")), "n"); n != 1 {
		t.Errorf("%d rows, want one per account", n)
	}
}

func TestCancelAndRetake(t *testing.T) {
	d := fresh(t)
	r, _ := Create(bg, d, "vorneo", "6285123456789", "zaki", now)
	ok, err := Cancel(bg, d, "vorneo", r.ID, now+1)
	if !ok || err != nil {
		t.Fatalf("Cancel = %v, %v", ok, err)
	}
	cur, _ := Get(bg, d, "vorneo")
	if cur.Status != StatusCancelled || cur.Phone != nil {
		t.Fatalf("after Cancel %+v", cur)
	}
	if ok, _ := Cancel(bg, d, "vorneo", r.ID, now+2); ok {
		t.Error("cancelled twice")
	}
	// A request a stopped ingest had taken is taken again by the next one.
	r, _ = Create(bg, d, "vorneo", "6285123456789", "zaki", now+3)
	_, _ = Take(bg, d, "vorneo", now+3)
	_ = SetCode(bg, d, "vorneo", r.ID, "ABCD-EFGH", now+4)
	again, _ := Take(bg, d, "vorneo", now+5)
	if again == nil || again.ID != r.ID || again.Status != StatusTaken || again.Code != nil {
		t.Fatalf("retake %+v", again)
	}
	if err := Waiting(bg, d, "vorneo", r.ID, "pairing did not complete (attempt 1)", now+6); err != nil {
		t.Fatal(err)
	}
	if cur, _ := Get(bg, d, "vorneo"); cur.Status != StatusTaken || *cur.Detail != "pairing did not complete (attempt 1)" {
		t.Fatalf("after Waiting %+v", cur)
	}
	if err := Finish(bg, d, "vorneo", r.ID, StatusCancelled, "", now); err == nil {
		t.Error("Finish took cancelled")
	}
}

func must(r db.Row, err error) db.Row {
	if err != nil {
		panic(err)
	}
	return r
}
