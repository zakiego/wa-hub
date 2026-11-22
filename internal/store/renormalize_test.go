package store

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/db"
	w "github.com/zakiego/wa-hub/internal/watest"
)

// inAlbum wraps m the way WhatsApp sends an album's photos and videos.
func inAlbum(m w.Msg) w.Msg {
	m.Message = &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: m.Message}}
	return m
}

// albumFixture stores an album header and a wrapped photo live, and a
// wrapped voice note, a group invite and a text from history, then puts the rows
// back the way the normalizer stored them before it knew albums: unsupported,
// no body, no media.
func albumFixture(t *testing.T, media string) *fixture {
	f := freshWith(t, "vorneo", true, media)
	ts := w.At("2026-11-09T10:00:00Z")
	header := w.Text(w.DMPN(false), "", ts)
	header.Message = &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(1), ExpectedVideoCount: proto.Uint32(1)}}
	invite := w.Text(w.DMPN(false), "", ts-50)
	invite.Message = &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{}}
	f.live(header, inAlbum(w.Image(w.DMPN(false), "Front", ts+1)))
	f.history(w.History([]w.Msg{inAlbum(w.Voice(w.DMPN(false), ts-100)), invite, w.Text(w.DMPN(true), "Hi", ts-200)}, w.HistoryOpts{}))
	f.run("DELETE FROM media")
	f.run("UPDATE messages SET type = 'unsupported', body = NULL WHERE type IN ('album', 'image', 'audio')")
	eq(t, "unsupported before", f.n("SELECT count(*) AS n FROM messages WHERE type = 'unsupported'"), int64(4))
	return f
}

func TestRenormalizeDryRunWritesNothing(t *testing.T) {
	f := albumFixture(t, "all")
	res, err := f.store.RenormalizeUnsupported(bg, false)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "checked", res.Checked, 4)
	eq(t, "would change", len(res.Changed), 3)
	eq(t, "still unsupported", f.n("SELECT count(*) AS n FROM messages WHERE type = 'unsupported'"), int64(4))
	eq(t, "no media", f.n("SELECT count(*) AS n FROM media"), int64(0))
}

func TestRenormalizeRestoresAlbumsAndQueuesTheirMedia(t *testing.T) {
	f := albumFixture(t, "all")
	res, err := f.store.RenormalizeUnsupported(bg, true)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "checked", res.Checked, 4)
	eq(t, "changed", len(res.Changed), 3)
	eq(t, "queued", len(res.Queued), 2)

	header := f.get("SELECT type, body FROM messages WHERE type = 'album'")
	eq(t, "album body", db.Str(header, "body"), "1 photo, 1 video")
	photo := f.get("SELECT m.body, md.status, md.kind, md.source IS NOT NULL AS has_source FROM messages m JOIN media md ON md.message_id = m.id WHERE m.type = 'image'")
	eq(t, "photo caption", db.Str(photo, "body"), "Front")
	eq(t, "photo status", db.Str(photo, "status"), "pending")
	eq(t, "photo source", db.Int(photo, "has_source"), int64(1))
	eq(t, "voice note from history", db.Str(f.get("SELECT md.status FROM messages m JOIN media md ON md.message_id = m.id WHERE m.type = 'audio'"), "status"), "pending")
	eq(t, "the group invite stays unsupported", f.n("SELECT count(*) AS n FROM messages WHERE type = 'unsupported'"), int64(1))

	again, err := f.store.RenormalizeUnsupported(bg, true)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "a second run checks the one left", again.Checked, 1)
	eq(t, "and changes nothing", len(again.Changed), 0)
	eq(t, "media rows", f.n("SELECT count(*) AS n FROM media"), int64(2))
}

func TestRenormalizeFollowsTheMediaPolicy(t *testing.T) {
	f := albumFixture(t, "on-demand")
	res, err := f.store.RenormalizeUnsupported(bg, true)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "nothing queued", len(res.Queued), 0)
	eq(t, "deferred", f.n("SELECT count(*) AS n FROM media WHERE status = 'deferred'"), int64(2))
}
