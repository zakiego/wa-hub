package ingest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/outbox"
	"github.com/zakiego/wa-hub/internal/store"
	w "github.com/zakiego/wa-hub/internal/watest"
)

func outboxChat(t *testing.T) (db.DB, int64) {
	t.Helper()
	d := w.FreshDB(t, "vorneo")
	if _, err := store.New(d, true, "all").Ingest(bg, event.KindMessage, w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T01:00:00Z")).Payload(t), 1); err != nil {
		t.Fatal(err)
	}
	r, _ := d.Get(bg, "SELECT id FROM chats")
	return d, db.Int(r, "id")
}

func TestOutboxSendsQueuedTextsOneAtATime(t *testing.T) {
	d, id := outboxChat(t)
	now := w.At("2026-11-13T06:00:00Z")
	sock := &fakeSocket{}
	b := NewOutbox(OutboxOptions{
		DB: d, Account: "vorneo", Now: func() int64 { return now }, Log: func(string) {},
		Request: func() SendRequest { return sock.SendText },
	})
	outbox.Enqueue(bg, d, "vorneo", id, "satu", "a", now)
	outbox.Enqueue(bg, d, "vorneo", id, "dua", "a", now)
	for i := 0; i < 2; i++ {
		if sent, err := b.RunOnce(bg); !sent || err != nil {
			t.Fatalf("run %d: %v %v", i, sent, err)
		}
	}
	if sent, err := b.RunOnce(bg); sent || err != nil {
		t.Fatalf("sent with nothing queued: %v %v", sent, err)
	}
	if len(sock.texts) != 2 || sock.texts[0] != [2]string{w.CustomerPNJID, "satu"} || sock.texts[1][1] != "dua" {
		t.Fatalf("socket got %v", sock.texts)
	}
	list, _ := outbox.ForChat(bg, d, id, now)
	for _, it := range list {
		if it.Status != outbox.StatusSent || it.WaMessageID == nil {
			t.Fatalf("row %+v", it)
		}
	}
}

func TestOutboxRecordsAFailedSendAndNeverRetriesIt(t *testing.T) {
	d, id := outboxChat(t)
	now := w.At("2026-11-13T06:00:00Z")
	sock := &fakeSocket{sendFn: func(string, string) (string, error) { return "", errors.New("timed out waiting for the ack") }}
	b := NewOutbox(OutboxOptions{
		DB: d, Account: "vorneo", Now: func() int64 { return now }, Log: func(string) {},
		Request: func() SendRequest { return sock.SendText },
	})
	outbox.Enqueue(bg, d, "vorneo", id, "halo", "a", now)
	if sent, err := b.RunOnce(bg); !sent || err != nil {
		t.Fatalf("%v %v", sent, err)
	}
	b.RunOnce(bg)
	if len(sock.texts) != 1 {
		t.Fatalf("asked the socket %d times", len(sock.texts))
	}
	list, _ := outbox.ForChat(bg, d, id, now)
	if list[0].Status != outbox.StatusFailed || list[0].Error == nil {
		t.Fatalf("row %+v", list[0])
	}
}

func TestOutboxTakesNothingWhileTheSocketIsDown(t *testing.T) {
	d, id := outboxChat(t)
	now := w.At("2026-11-13T06:00:00Z")
	clock := now
	b := NewOutbox(OutboxOptions{
		DB: d, Account: "vorneo", Now: func() int64 { return clock }, Log: func(string) {},
		Request: func() SendRequest { return nil },
	})
	outbox.Enqueue(bg, d, "vorneo", id, "halo", "a", now)
	if sent, err := b.RunOnce(bg); sent || err != nil {
		t.Fatalf("%v %v", sent, err)
	}
	if list, _ := outbox.ForChat(bg, d, id, clock); list[0].Status != outbox.StatusQueued {
		t.Fatalf("status %s", list[0].Status)
	}
	// Still down two minutes on: the text is dropped, never sent late.
	clock = now + outbox.StaleMs
	b.RunOnce(bg)
	if list, _ := outbox.ForChat(bg, d, id, clock); list[0].Status != outbox.StatusFailed {
		t.Fatalf("status %s", list[0].Status)
	}
}

func TestOutboxStopsCleanly(t *testing.T) {
	d, _ := outboxChat(t)
	ctx, cancel := context.WithCancel(bg)
	b := NewOutbox(OutboxOptions{
		DB: d, Account: "vorneo", Now: func() int64 { return 1 }, Log: func(string) {},
		Request: func() SendRequest { return nil },
		Sleep:   func(context.Context, int64) { cancel() },
	})
	b.Run(ctx) // returns once the first sleep cancels it
}

// Review fix: a send that timed out after it left may have reached the person,
// so it is marked uncertain, never plain "not sent".
func TestATimedOutSendIsMarkedUncertain(t *testing.T) {
	d, id := outboxChat(t)
	now := w.At("2026-11-13T06:00:00Z")
	for _, sendErr := range []error{context.DeadlineExceeded, fmt.Errorf("%w: timed out", ErrSendUnconfirmed)} {
		sock := &fakeSocket{sendFn: func(string, string) (string, error) { return "", sendErr }}
		b := NewOutbox(OutboxOptions{DB: d, Account: "vorneo", Now: func() int64 { return now }, Log: func(string) {}, Request: func() SendRequest { return sock.SendText }})
		outbox.Enqueue(bg, d, "vorneo", id, "halo", "a", now)
		b.RunOnce(bg)
	}
	list, _ := outbox.ForChat(bg, d, id, now)
	for _, it := range list {
		if it.Status != outbox.StatusFailed || !it.Uncertain || *it.Error != outbox.ReasonUnconfirmed {
			t.Fatalf("row %+v", it)
		}
	}
}
