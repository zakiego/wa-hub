package outbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

var (
	bg  = context.Background()
	now = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).UnixMilli()
)

// chat is a fresh database with one DM in it.
func chat(t *testing.T) (db.DB, int64) {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	if _, err := store.New(d, true, "all").Ingest(bg, event.KindMessage, w.Text(w.DMPN(false), "Halo", now-60_000).Payload(t), now); err != nil {
		t.Fatal(err)
	}
	r, err := d.Get(bg, "SELECT id FROM chats")
	if err != nil || r == nil {
		t.Fatal("no chat")
	}
	return d, db.Int(r, "id")
}

func TestATextGoesOutOnce(t *testing.T) {
	d, id := chat(t)
	it, err := Enqueue(bg, d, "vorneo", id, "  Siap, kak  ", "owner@vorneo.id", now)
	if err != nil {
		t.Fatal(err)
	}
	if it.Body != "Siap, kak" || it.Status != StatusQueued || it.Actor != "owner@vorneo.id" {
		t.Fatalf("queued %+v", it)
	}
	job, err := Take(bg, d, "vorneo", now+500)
	if err != nil || job == nil {
		t.Fatalf("take: %v %v", job, err)
	}
	if job.ID != it.ID || job.Body != "Siap, kak" || job.ChatJID != w.CustomerPNJID {
		t.Fatalf("job %+v", job)
	}
	// Taken means sending: a second ingest, or a second poll, finds nothing.
	if again, err := Take(bg, d, "vorneo", now+600); err != nil || again != nil {
		t.Fatalf("took it twice: %v %v", again, err)
	}
	if err := Sent(bg, d, job.ID, "3EB0ABC", now+900); err != nil {
		t.Fatal(err)
	}
	list, err := ForChat(bg, d, id, now+1_000)
	if err != nil || len(list) != 1 || list[0].Status != StatusSent || list[0].WaMessageID == nil || *list[0].WaMessageID != "3EB0ABC" {
		t.Fatalf("list %+v %v", list, err)
	}
	// A settled row leaves the list once it is no longer news.
	if list, _ := ForChat(bg, d, id, now+RecentMs+2_000); len(list) != 0 {
		t.Fatalf("still listed: %+v", list)
	}
}

func TestAStaleTextIsNeverSent(t *testing.T) {
	d, id := chat(t)
	if _, err := Enqueue(bg, d, "vorneo", id, "telat", "a", now); err != nil {
		t.Fatal(err)
	}
	job, err := Take(bg, d, "vorneo", now+StaleMs)
	if err != nil || job != nil {
		t.Fatalf("a stale row was taken: %v %v", job, err)
	}
	list, _ := ForChat(bg, d, id, now+StaleMs)
	if len(list) != 1 || list[0].Status != StatusFailed || list[0].Error == nil || *list[0].Error != ReasonStale {
		t.Fatalf("list %+v", list)
	}
}

func TestAnInterruptedSendEndsAsFailed(t *testing.T) {
	d, id := chat(t)
	Enqueue(bg, d, "vorneo", id, "satu", "a", now)
	if job, _ := Take(bg, d, "vorneo", now); job == nil {
		t.Fatal("not taken")
	}
	n, err := Recover(bg, d, "vorneo", now+5_000)
	if err != nil || n != 1 {
		t.Fatalf("recover: %d %v", n, err)
	}
	list, _ := ForChat(bg, d, id, now+5_000)
	if list[0].Status != StatusFailed || *list[0].Error != ReasonInterrupted {
		t.Fatalf("list %+v", list)
	}
	// Failed is final: nothing takes it again.
	if job, _ := Take(bg, d, "vorneo", now+6_000); job != nil {
		t.Fatalf("a failed row was taken: %+v", job)
	}
	// And Sent can't flip a row that isn't sending.
	Sent(bg, d, list[0].ID, "3EB0X", now+7_000)
	if list, _ := ForChat(bg, d, id, now+7_000); list[0].Status != StatusFailed {
		t.Fatalf("flipped to %s", list[0].Status)
	}
}

func TestRefusesEmptyLongAndTooMany(t *testing.T) {
	d, id := chat(t)
	if _, err := Enqueue(bg, d, "vorneo", id, " \n ", "a", now); !errors.Is(err, ErrEmpty) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := Enqueue(bg, d, "vorneo", id, strings.Repeat("é", MaxBody+1), "a", now); !errors.Is(err, ErrTooLong) {
		t.Fatalf("long: %v", err)
	}
	if _, err := Enqueue(bg, d, "vorneo", id, strings.Repeat("é", MaxBody), "a", now); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	for i := 1; i < PerMinute; i++ {
		if _, err := Enqueue(bg, d, "vorneo", id, "x", "a", now+int64(i)); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if _, err := Enqueue(bg, d, "vorneo", id, "x", "a", now+100); !errors.Is(err, ErrRate) {
		t.Fatalf("over the minute cap: %v", err)
	}
	// A minute later the minute cap has room again.
	if _, err := Enqueue(bg, d, "vorneo", id, "x", "a", now+61_000); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
}
