package stats

import (
	"context"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

const (
	witaMs = 8 * 3_600_000
	hour   = 3_600_000
)

var (
	bg   = context.Background()
	NOW  = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).UnixMilli() // 14:00 WITA
	wita = Options{Timezone: "Asia/Makassar", Open: 8, Close: 21}
)

func witaAt(s string) int64 {
	t, err := time.Parse("2006-01-02T15:04:05-07:00", s+"+08:00")
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

// Node (api.test.ts): "business hours count 08:00 to 21:00 WITA only".
func TestBusinessHoursWITA(t *testing.T) {
	bms := func(a, b string) int64 { return BusinessMs(witaAt(a), witaAt(b), 8, 21, witaMs) }
	if got := bms("2026-11-13T09:00:00", "2026-11-13T09:30:00"); got != 30*60_000 {
		t.Fatal(got)
	}
	// 20:30 to 08:30 next day: 30 min that evening, 30 min next morning.
	if got := bms("2026-11-13T20:30:00", "2026-11-14T08:30:00"); got != 60*60_000 {
		t.Fatal(got)
	}
	if got := bms("2026-11-13T22:00:00", "2026-11-14T07:00:00"); got != 0 {
		t.Fatal(got)
	}
	if got := LocalDay(witaAt("2026-11-13T23:30:00"), witaMs); got != "2026-11-13" {
		t.Fatal(got)
	}
	if got := *Median([]int64{5, 1, 3}); got != 3 {
		t.Fatal(got)
	}
	if got := *Median([]int64{4, 1, 3, 2}); got != 3 {
		t.Fatal(got)
	}
	if Median(nil) != nil {
		t.Fatal("no median of nothing")
	}
}

// Node (api.test.ts): "response gaps start at the first message of a burst".
func TestResponseGapsStartAtTheBurst(t *testing.T) {
	m := func(dir string, at int64, typ string) Msg {
		return Msg{ChatID: 1, Direction: dir, Type: typ, SentAt: at}
	}
	got := ResponseGaps([]Msg{m("in", 10, "text"), m("in", 20, "text"), m("in", 25, "reaction"), m("out", 50, "text"), m("out", 60, "text"), m("in", 70, "text")})
	if len(got) != 1 || got[0] != (Gap{10, 50}) {
		t.Fatalf("%+v", got)
	}
}

type fix struct {
	t     *testing.T
	db    db.DB
	store *store.Store
}

func setup(t *testing.T, account string) *fix {
	d := w.FreshDB(t, account)
	return &fix{t: t, db: d, store: store.New(d, true, "all")}
}

func (f *fix) live(msgs ...w.Msg) {
	f.t.Helper()
	for _, m := range msgs {
		if _, err := f.store.Ingest(bg, event.KindMessage, m.Payload(f.t), NOW); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fix) history(msgs ...w.Msg) {
	f.t.Helper()
	for _, p := range w.HistoryPayloads(f.t, w.History(msgs, w.HistoryOpts{})) {
		if _, err := f.store.Ingest(bg, event.KindHistory, p, NOW); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fix) stats(o Options) Result {
	f.t.Helper()
	r, err := Stats(bg, f.db, f.db.Account(), o)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func with(o Options, days float64, now int64) Options {
	o.Days, o.Now = days, now
	return o
}

// Node (api.test.ts): "stats per WITA day".
func TestStatsPerWITADay(t *testing.T) {
	f := setup(t, "vorneo")
	// 09:00 WITA question, 09:20 WITA answer.
	f.live(
		w.Text(w.DMPN(false), "Tanya", w.At("2026-11-13T01:00:00Z")),
		w.Text(w.DMPN(true), "Jawab", w.At("2026-11-13T01:20:00Z")),
		w.Text(w.Key{Chat: "6280000000777@s.whatsapp.net"}, "Belum dijawab", w.At("2026-11-13T02:00:00Z")),
	)
	s := f.stats(with(wita, 7, NOW))
	if len(s.Series) != 7 {
		t.Fatal(len(s.Series))
	}
	today := s.Series[6]
	if today.Day != "2026-11-13" || today.In != 2 || today.Out != 1 || today.NewChats != 2 {
		t.Fatalf("%+v", today)
	}
	if s.HistoryPending != 0 || *s.Totals.MedianResponseMs != 20*60_000 || s.Totals.WaitingOver2h != 1 {
		t.Fatalf("%+v", s.Totals)
	}
	if s.Series[0].MedianResponseMs != nil {
		t.Fatal("a day with no reply has a null median")
	}
}

// Node (api.test.ts): "leaves a chat known only from history out of new chats until its backfill is done".
func TestHistoryOnlyChatIsNotNewUntilBackfilled(t *testing.T) {
	f := setup(t, "vorneo")
	f.history(w.Text(w.DMPN(false), "Lama", w.At("2026-11-12T01:00:00Z")))
	s := f.stats(with(wita, 7, NOW))
	if s.Totals.NewChats != 0 || s.HistoryPending != 1 {
		t.Fatalf("%+v %d", s.Totals, s.HistoryPending)
	}
	f.db.Run(bg, "UPDATE chats SET backfill = 'done'")
	s = f.stats(with(wita, 7, NOW))
	if s.Totals.NewChats != 1 || s.HistoryPending != 0 {
		t.Fatalf("%+v %d", s.Totals, s.HistoryPending)
	}
}

// Node (api.test.ts): "keeps an old chat that writes again live as unknown, not new".
func TestOldChatWritingAgainIsNotNew(t *testing.T) {
	f := setup(t, "vorneo")
	f.history(w.Text(w.DMPN(false), "Lama", w.At("2026-11-12T01:00:00Z")))
	f.live(w.Text(w.DMPN(false), "Masih ada?", w.At("2026-11-13T01:00:00Z")))
	s := f.stats(with(wita, 7, NOW))
	if s.Totals.NewChats != 0 || s.HistoryPending != 1 {
		t.Fatalf("%+v %d", s.Totals, s.HistoryPending)
	}
}

// Node (policy.test.ts): "counts response time only inside the account's business hours, and days in its zone".
func TestResponseTimeInTheAccountsZone(t *testing.T) {
	f := setup(t, "personal")
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC).UnixMilli()
	// 23:30 UTC on the 12th: still the 12th in UTC, already the 13th in WITA.
	f.live(
		w.Text(w.DMPN(false), "Malam", w.At("2026-11-12T23:30:00Z")),
		w.Text(w.DMPN(true), "Pagi", w.At("2026-11-13T09:30:00Z")),
	)
	ws := f.stats(with(wita, 2, now))
	if ws.Series[0].Day != "2026-11-12" || ws.Series[0].In != 0 || ws.Series[1].Day != "2026-11-13" || ws.Series[1].In != 1 {
		t.Fatalf("%+v", ws.Series)
	}
	// 07:30 to 17:30 WITA, counted from 08:00: 9.5 h.
	if *ws.Totals.MedianResponseMs != 9.5*hour || ws.BusinessHours.Tz != "Asia/Makassar" {
		t.Fatalf("%+v", ws)
	}
	us := f.stats(Options{Days: 2, Now: now, Timezone: "UTC", Open: 9, Close: 17})
	if us.Series[0].In != 1 || us.Series[1].In != 0 {
		t.Fatalf("%+v", us.Series)
	}
	// 23:30 to 09:30 UTC, open from 09:00: 0.5 h.
	if *us.Totals.MedianResponseMs != 0.5*hour || us.BusinessHours != (Hours{9, 17, "UTC"}) {
		t.Fatalf("%+v", us)
	}
}

// Node (isolation.test.ts), the stats half of "never see each other's chats,
// messages, search hits or stats".
func TestStatsStayInTheirAccount(t *testing.T) {
	v := setup(t, "vorneo")
	p := setup(t, "personal")
	v.live(w.Text(w.DMPN(false), "Rumah di Banjarbaru masih ada?", w.At("2026-11-13T01:00:00Z")))
	p.live(w.Text(w.Key{Chat: "6280000000777@s.whatsapp.net"}, "Jadi makan siang?", w.At("2026-11-13T02:00:00Z")))
	if s := v.stats(with(wita, 1, NOW)); s.Totals.In != 1 {
		t.Fatal(s.Totals)
	}
	if s := p.stats(with(wita, 1, NOW)); s.Totals.In != 1 {
		t.Fatal(s.Totals)
	}
	if s, _ := Stats(bg, v.db, "personal", with(wita, 1, NOW)); s.Totals.In != 0 {
		t.Fatal("personal's id against vorneo's database")
	}
}

func TestDaysAreClamped(t *testing.T) {
	f := setup(t, "vorneo")
	for in, want := range map[float64]int{0.5: 1, -3: 1, 7.9: 7, 500: 180} {
		if got := f.stats(with(wita, in, NOW)).Days; got != want {
			t.Errorf("days %v: %d, want %d", in, got, want)
		}
	}
}
