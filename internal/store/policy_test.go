package store

import (
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/normalize"
	w "github.com/zakiego/wa-hub/internal/watest"
)

func normalizeRef() normalize.ChatRef { return normalize.ChatRef{Kind: "dm", PN: w.OtherPN} }

/* ------------------------------------ per-account policy at ingest (isolation.test.ts) */

// Node: "drops group chats when groups are off, keeps DMs"
func TestGroupsOffDropsGroupChats(t *testing.T) {
	f := freshWith(t, "quiet", false, "all")
	f.live(
		w.Text(w.Key{Chat: w.Group, Participant: "6280000000556@s.whatsapp.net"}, "Grup", w.At("2026-11-13T02:00:00Z")),
		w.Text(w.DMPN(false), "Halo", w.At("2026-11-13T02:01:00Z")),
	)
	chats := f.chats()
	if len(chats) != 1 || db.Str(chats[0], "kind") != "dm" {
		t.Errorf("chats %v", chats)
	}
	eq(t, "messages", f.n("SELECT count(*) AS n FROM messages"), 1)
}

// Node: "queues media at once with `all`"
func TestMediaAllQueuesAtOnce(t *testing.T) {
	f := freshWith(t, "vorneo", true, "all")
	r := f.ingest(event.KindMessage, w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:00:00Z")).Payload(t))
	eq(t, "queued", len(r.Media), 1)
	eq(t, "status", db.Str(f.get("SELECT status FROM media"), "status"), "pending")
}

// Node: "defers media with `on-demand` until someone asks" (the asking half,
// requestMedia, is C4's).
func TestMediaOnDemandDefers(t *testing.T) {
	f := freshWith(t, "personal", true, "on-demand")
	r := f.history(w.History([]w.Msg{w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:00:00Z"))}, w.HistoryOpts{}))
	eq(t, "nothing wakes the queue", len(r.Media), 0)
	row := f.get("SELECT status, source, priority FROM media")
	eq(t, "status", db.Str(row, "status"), "deferred")
	if db.Str(row, "source") == "" {
		t.Error("the source is kept so it can be fetched later")
	}
	eq(t, "priority", db.Int(row, "priority"), 1)
}

// Node: "keeps only the facts with `none`"
func TestMediaNoneKeepsTheFacts(t *testing.T) {
	f := freshWith(t, "vorneo", true, "none")
	f.live(w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:00:00Z")))
	row := f.get("SELECT status, source, kind, error FROM media")
	eq(t, "status", db.Str(row, "status"), "placeholder")
	eq(t, "source", row["source"], nil)
	eq(t, "kind", db.Str(row, "kind"), "image")
	eq(t, "error", db.Str(row, "error"), "not kept: the account's media policy is none")
}

// A skipped kind keeps only the facts, as none does, and the rest follow media.
func TestMediaSkipKeepsTheFacts(t *testing.T) {
	f := freshWith(t, "vorneo", true, "on-demand")
	f.store.SkipKinds([]string{"video"})
	f.live(
		w.Video(w.DMPN(false), w.At("2026-11-13T02:00:00Z")),
		w.Image(w.DMPN(false), "Foto", w.At("2026-11-13T02:01:00Z")),
	)
	video := f.get("SELECT status, source, error FROM media WHERE kind = 'video'")
	eq(t, "video status", db.Str(video, "status"), "placeholder")
	eq(t, "video source", video["source"], nil)
	eq(t, "video error", db.Str(video, "error"), "not kept: the account's media policy skips video")
	eq(t, "image status", db.Str(f.get("SELECT status FROM media WHERE kind = 'image'"), "status"), "deferred")
}

/* -------------------------------------------------------- replyState.test.ts */

func i64(n int64) *int64 { return &n }

// Node: "nothing pending means answered, and the triage state is kept"
func TestDeriveNothingPending(t *testing.T) {
	got := Derive(Inputs{Kind: "dm", State: "snoozed", StateAt: i64(1)})
	if got.AwaitingSince != nil || got.NeedsReply != 0 || got.UnansweredCount != 0 || got.State != "snoozed" {
		t.Errorf("got %+v", got)
	}
}

// Node: "pending inbound waits since the first of it"
func TestDerivePendingWaits(t *testing.T) {
	got := Derive(Inputs{Kind: "dm", State: "open", Pending: Pending{First: i64(10), Last: i64(30), Count: 3}})
	if got.AwaitingSince == nil || *got.AwaitingSince != 10 || got.NeedsReply != 1 || got.UnansweredCount != 3 {
		t.Errorf("got %+v", got)
	}
}

// Node: "groups never wait"
func TestDeriveGroupsNeverWait(t *testing.T) {
	got := Derive(Inputs{Kind: "group", State: "open", Pending: Pending{First: i64(10), Last: i64(30), Count: 3}})
	eq(t, "needs_reply", got.NeedsReply, 0)
}

// Node: "done reopens only for a message sent after it was marked"
func TestDeriveDoneReopensOnlyForNewer(t *testing.T) {
	p := Pending{First: i64(10), Last: i64(30), Count: 2}
	eq(t, "marked after", Derive(Inputs{Kind: "dm", State: "done", StateAt: i64(40), Pending: p}).State, "done")
	eq(t, "marked before", Derive(Inputs{Kind: "dm", State: "done", StateAt: i64(20), Pending: p}).State, "open")
}
