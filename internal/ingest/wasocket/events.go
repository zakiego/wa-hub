package wasocket

import (
	"log"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/ingest"
)

// handle translates one whatsmeow event for the ingestor. Receipts,
// presence, calls and everything else not listed are dropped.
func (s *socket) handle(raw any) {
	switch evt := raw.(type) {
	case *events.QR:
		// whatsmeow sends a new QR every 20 s or so; one pairing code per socket.
		if s.qr.CompareAndSwap(false, true) {
			s.emit(ingest.SocketEvent{Type: ingest.EventPairingReady})
		}
	case *events.PairError:
		reason := "unknown"
		if evt.Error != nil {
			reason = evt.Error.Error()
		}
		s.emit(ingest.SocketEvent{Type: ingest.EventPairFailed, Reason: reason})
	case *events.Connected:
		s.emit(ingest.SocketEvent{Type: ingest.EventOpen})
	case *events.LoggedOut:
		// A logout during the session (device_removed) is the phone unlinking
		// this device; on connect, 401 is the same and anything else
		// (403 locked, 406 banned) is forbidden.
		code := 403
		if !evt.OnConnect || evt.Reason == events.ConnectFailureLoggedOut {
			code = 401
		}
		s.closed(code, "logged out: "+evt.Reason.String())
	case *events.StreamReplaced:
		s.closed(440, "replaced")
	case *events.TemporaryBan:
		s.closed(463, evt.String())
	case *events.ConnectFailure:
		s.closed(int(evt.Reason), evt.Message)
	case *events.ClientOutdated:
		s.closed(405, "client outdated")
	case *events.Disconnected:
		s.closed(0, "disconnected")
	case *events.StreamError:
		s.closed(0, "stream error "+evt.Code)
	case *events.ManualLoginReconnect:
		s.closed(515, "restart required")
	case *events.KeepAliveTimeout:
		// A black-holed connection gets no FIN or RST; without this it would
		// read as open until the kernel gives up on it.
		if s.now()-evt.LastSuccess.UnixMilli() > KeepAliveDeadMs {
			s.closed(0, "keepalive timeout")
		}
	case *events.Message:
		s.message(evt)
	case *events.HistorySync:
		s.history(evt.Data)
	case *events.Contact:
		if evt.Action == nil {
			return // removed from the contact book: nothing to store
		}
		s.archive(event.KindContact, event.Contact{
			JID:       jidString(evt.JID),
			LID:       evt.Action.GetLidJID(),
			PN:        evt.Action.GetPnJID(),
			FullName:  evt.Action.GetFullName(),
			FirstName: evt.Action.GetFirstName(),
		}, false)
	case *events.PushName:
		s.archive(event.KindPushName, event.Name{JID: jidString(evt.JID), JIDAlt: jidString(evt.JIDAlt), Name: evt.NewPushName}, false)
	case *events.BusinessName:
		s.archive(event.KindBizName, event.Name{JID: jidString(evt.JID), Name: evt.NewBusinessName}, false)
	case *events.GroupInfo:
		if evt.Name != nil {
			s.archive(event.KindGroup, event.Group{JID: jidString(evt.JID), Subject: evt.Name.Name}, false)
		}
	case *events.JoinedGroup:
		s.archive(event.KindGroup, event.Group{JID: jidString(evt.JID), Subject: evt.Name}, false)
	case *events.MediaRetry:
		s.resolve(evt)
	}
}

func (s *socket) closed(code int, reason string) {
	s.emit(ingest.SocketEvent{Type: ingest.EventClosed, Code: code, Reason: reason})
}

func (s *socket) archive(kind string, v any, onDemand bool) {
	b, err := event.Encode(v)
	if err != nil {
		log.Printf("[ingest] could not encode %s: %s", kind, err)
		return
	}
	s.emit(ingest.SocketEvent{Type: ingest.EventArchive, Kind: kind, Payload: b, OnDemand: onDemand})
}

func infoOf(in types.MessageInfo) event.Info {
	out := event.Info{
		Chat:         jidString(in.Chat),
		Sender:       jidString(in.Sender),
		SenderAlt:    jidString(in.SenderAlt),
		RecipientAlt: jidString(in.RecipientAlt),
		FromMe:       in.IsFromMe,
		Group:        in.IsGroup,
		ID:           in.ID,
		PushName:     in.PushName,
		TimestampMs:  in.Timestamp.UnixMilli(),
	}
	if in.VerifiedName != nil {
		out.VerifiedName = in.VerifiedName.Details.GetVerifiedName()
	}
	return out
}

// message archives a live message. Before one in a LID chat that came with
// no alternate address, the phone number whatsmeow already knows for that
// LID goes first as a wm.lid_mapping, so the store files the message under
// the right chat and replay sees the mapping too.
func (s *socket) message(evt *events.Message) {
	in := evt.Info
	alt := in.SenderAlt
	if in.IsFromMe {
		alt = in.RecipientAlt
	}
	if alt.IsEmpty() {
		s.mapLID(in.Chat)
	}
	m := evt.RawMessage
	if m == nil {
		m = evt.Message
	}
	b, err := event.NewMessage(infoOf(in), m)
	if err != nil {
		log.Printf("[ingest] could not encode a message: %s", err)
		return
	}
	s.emit(ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindMessage, Payload: b})
}

// mapLID archives the phone number whatsmeow knows for a LID chat, as a
// wm.lid_mapping. Nothing for any other chat, or a LID it has no number for.
func (s *socket) mapLID(chat types.JID) {
	if chat.Server != types.HiddenUserServer || s.cli.Store.LIDs == nil {
		return
	}
	pn, err := s.cli.Store.LIDs.GetPNForLID(s.ctx, chat.ToNonAD())
	if err == nil && !pn.IsEmpty() {
		s.archive(event.KindLIDMapping, event.LIDMapping{LID: chat.ToNonAD().String(), PN: pn.String()}, false)
	}
}

// history archives one history blob, split into parts that fit one row.
func (s *socket) history(h *waHistorySync.HistorySync) {
	if h == nil {
		return
	}
	parts, err := event.NewHistory(h)
	if err != nil {
		log.Printf("[ingest] could not encode a history blob: %s", err)
		return
	}
	onDemand := h.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND
	for i, p := range parts {
		// Only the last part tells the backfill its answer is stored.
		s.emit(ingest.SocketEvent{Type: ingest.EventArchive, Kind: event.KindHistory, Payload: p, OnDemand: onDemand && i == len(parts)-1})
	}
	if len(parts) > 1 {
		log.Printf("[ingest] history blob split into %d parts", len(parts))
	}
}
