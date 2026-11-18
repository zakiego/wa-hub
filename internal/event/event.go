// Package event defines what the Go ingest stores in raw_events: the kinds,
// all prefixed wm., and the JSON payload of each. Protobufs are stored as
// protojson inside a small envelope, so replay can decode them again with the
// same whatsmeow types (ADR 0007).
//
// Replay depends on these shapes forever. Never change what a payload means:
// add a new kind instead.
package event

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	KindMessage    = "wm.message"      // one live message
	KindHistory    = "wm.history_sync" // one history blob, or one part of a split one
	KindContact    = "wm.contact"      // a saved contact from app state
	KindPushName   = "wm.push_name"    // the name a person set on WhatsApp
	KindBizName    = "wm.business_name"
	KindGroup      = "wm.group" // a group's subject
	KindLIDMapping = "wm.lid_mapping"
)

// Handled is every kind the ingest stores and replay applies.
var Handled = []string{KindMessage, KindHistory, KindContact, KindPushName, KindBizName, KindGroup, KindLIDMapping}

// IsHandled says whether kind is one of Handled. Baileys kinds are not.
func IsHandled(kind string) bool {
	for _, k := range Handled {
		if k == kind {
			return true
		}
	}
	return false
}

// Info is the part of whatsmeow's types.MessageInfo the archive reads. JIDs
// are full strings, device suffix included as whatsmeow gave them.
type Info struct {
	Chat         string `json:"chat"`
	Sender       string `json:"sender"`
	SenderAlt    string `json:"senderAlt,omitempty"`
	RecipientAlt string `json:"recipientAlt,omitempty"`
	FromMe       bool   `json:"fromMe"`
	Group        bool   `json:"group"`
	ID           string `json:"id"`
	PushName     string `json:"pushName,omitempty"`
	VerifiedName string `json:"verifiedName,omitempty"`
	TimestampMs  int64  `json:"timestampMs"`
}

// Message is the wm.message payload: the info and the raw waE2E.Message as
// protojson, still wrapped (ephemeral, view once, ...).
type Message struct {
	Info    Info            `json:"info"`
	Message json.RawMessage `json:"message"`
}

// History is the wm.history_sync payload: a waHistorySync.HistorySync as
// protojson, and which part of the blob it is (1 based).
type History struct {
	Sync  json.RawMessage `json:"sync"`
	Part  int             `json:"part"`
	Parts int             `json:"parts"`
}

// Contact is the wm.contact payload: a contact from the phone's address book.
type Contact struct {
	JID       string `json:"jid"`
	LID       string `json:"lid,omitempty"`
	PN        string `json:"pn,omitempty"`
	FullName  string `json:"fullName,omitempty"`
	FirstName string `json:"firstName,omitempty"`
}

// Name is the wm.push_name and wm.business_name payload.
type Name struct {
	JID    string `json:"jid"`
	JIDAlt string `json:"jidAlt,omitempty"`
	Name   string `json:"name"`
}

// Group is the wm.group payload.
type Group struct {
	JID     string `json:"jid"`
	Subject string `json:"subject"`
}

// LIDMapping is the wm.lid_mapping payload. Each side is digits or a full JID.
type LIDMapping struct {
	LID string `json:"lid"`
	PN  string `json:"pn"`
}

var (
	marshal   = protojson.MarshalOptions{AllowPartial: true}
	unmarshal = protojson.UnmarshalOptions{AllowPartial: true, DiscardUnknown: true}
)

// Proto is a protobuf as compact protojson. protojson adds random spaces on
// purpose; compacting them keeps a payload's bytes stable.
func Proto(m proto.Message) (json.RawMessage, error) {
	b, err := marshal.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Compact(&out, b); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Encode is the stored bytes of a payload. A protobuf is encoded as protojson
// (field names in lowerCamel, unset fields left out); anything else as JSON.
func Encode(v any) ([]byte, error) {
	if m, ok := v.(proto.Message); ok {
		return Proto(m)
	}
	return json.Marshal(v)
}

// NewMessage builds a wm.message payload.
func NewMessage(info Info, m *waE2E.Message) ([]byte, error) {
	raw := json.RawMessage("null")
	if m != nil {
		var err error
		if raw, err = Proto(m); err != nil {
			return nil, err
		}
	}
	return json.Marshal(Message{Info: info, Message: raw})
}

// DecodeMessage reads a wm.message payload. A null message decodes to nil.
func DecodeMessage(b []byte) (Info, *waE2E.Message, error) {
	var env Message
	if err := json.Unmarshal(b, &env); err != nil {
		return Info{}, nil, fmt.Errorf("wm.message: %w", err)
	}
	if len(env.Message) == 0 || string(env.Message) == "null" {
		return env.Info, nil, nil
	}
	m := &waE2E.Message{}
	if err := unmarshal.Unmarshal(env.Message, m); err != nil {
		return Info{}, nil, fmt.Errorf("wm.message: %w", err)
	}
	return env.Info, m, nil
}

// DecodeHistory reads a wm.history_sync payload: the blob, its part and the
// number of parts.
func DecodeHistory(b []byte) (*waHistorySync.HistorySync, int, int, error) {
	var env History
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, 0, 0, fmt.Errorf("wm.history_sync: %w", err)
	}
	h := &waHistorySync.HistorySync{}
	if err := unmarshal.Unmarshal(env.Sync, h); err != nil {
		return nil, 0, 0, fmt.Errorf("wm.history_sync: %w", err)
	}
	if env.Part == 0 {
		env.Part, env.Parts = 1, 1
	}
	return h, env.Part, env.Parts, nil
}

// MaxPart is the most JSON one history part may hold. Lumbung caps one value
// at 16 MiB; 4 MiB keeps a part well under it and a request small.
const MaxPart = 4 << 20

// NewHistory builds the wm.history_sync payloads of one blob: one, or more
// when it is bigger than MaxPart.
func NewHistory(h *waHistorySync.HistorySync) ([][]byte, error) {
	return SplitHistory(h, MaxPart)
}

// SplitHistory splits a blob by conversations into parts of at most limit
// bytes of JSON each. The mappings, push names and every other field of the
// blob ride on part 1 only; syncType, progress and chunkOrder ride on every
// part. A conversation too big for one part is split by messages, its own
// fields copied onto each piece.
func SplitHistory(h *waHistorySync.HistorySync, limit int) ([][]byte, error) {
	whole, err := wrapHistory(h, 1, 1)
	if err != nil {
		return nil, err
	}
	if len(whole) <= limit {
		return [][]byte{whole}, nil
	}

	head := proto.CloneOf(h)
	head.Conversations = nil
	base := func(first bool) *waHistorySync.HistorySync {
		if first {
			return proto.CloneOf(head)
		}
		return &waHistorySync.HistorySync{SyncType: h.SyncType, Progress: h.Progress, ChunkOrder: h.ChunkOrder}
	}

	// Units are what a part is packed from: whole conversations, or pieces of
	// one that alone would not fit.
	var units []*waHistorySync.Conversation
	for _, c := range h.Conversations {
		size, err := protoSize(c)
		if err != nil {
			return nil, err
		}
		if size+envelopeSlack(head) <= limit {
			units = append(units, c)
			continue
		}
		pieces, err := splitConversation(c, limit-envelopeSlack(head))
		if err != nil {
			return nil, err
		}
		units = append(units, pieces...)
	}

	var parts []*waHistorySync.HistorySync
	cur := base(true)
	curSize, err := protoSize(cur)
	if err != nil {
		return nil, err
	}
	for _, u := range units {
		size, err := protoSize(u)
		if err != nil {
			return nil, err
		}
		if len(cur.Conversations) > 0 && curSize+size+1+envelopeSlack(nil) > limit {
			parts = append(parts, cur)
			cur = base(false)
			if curSize, err = protoSize(cur); err != nil {
				return nil, err
			}
		}
		cur.Conversations = append(cur.Conversations, u)
		curSize += size + 1
	}
	parts = append(parts, cur)

	out := make([][]byte, len(parts))
	for i, p := range parts {
		b, err := wrapHistory(p, i+1, len(parts))
		if err != nil {
			return nil, err
		}
		if len(b) > limit {
			return nil, fmt.Errorf("wm.history_sync: part %d is %d bytes, over %d", i+1, len(b), limit)
		}
		out[i] = b
	}
	return out, nil
}

// envelopeSlack is room for the envelope around the sync and the key it sits
// under, generously rounded.
func envelopeSlack(head *waHistorySync.HistorySync) int {
	n := 256
	if head != nil {
		if s, err := protoSize(head); err == nil {
			n += s
		}
	}
	return n
}

func splitConversation(c *waHistorySync.Conversation, limit int) ([]*waHistorySync.Conversation, error) {
	shell := proto.CloneOf(c)
	shell.Messages = nil
	shellSize, err := protoSize(shell)
	if err != nil {
		return nil, err
	}
	var out []*waHistorySync.Conversation
	cur := proto.CloneOf(shell)
	curSize := shellSize + len(`,"messages":[]`)
	for _, m := range c.Messages {
		size, err := protoSize(m)
		if err != nil {
			return nil, err
		}
		if shellSize+size+32 > limit {
			return nil, errors.New("wm.history_sync: one message is bigger than a part")
		}
		if len(cur.Messages) > 0 && curSize+size+1 > limit {
			out = append(out, cur)
			cur = proto.CloneOf(shell)
			curSize = shellSize + len(`,"messages":[]`)
		}
		cur.Messages = append(cur.Messages, m)
		curSize += size + 1
	}
	return append(out, cur), nil
}

// protoSize is the bytes m takes inside a stored part. json.Marshal escapes
// <, > and & in an embedded RawMessage as \u003c and the like, so the size
// is measured after that escaping: measured before it, a blob of chat text
// full of links packs parts that come out over the limit.
func protoSize(m proto.Message) (int, error) {
	b, err := Proto(m)
	if err != nil {
		return 0, err
	}
	esc, err := json.Marshal(b)
	return len(esc), err
}

func wrapHistory(h *waHistorySync.HistorySync, part, parts int) ([]byte, error) {
	raw, err := Proto(h)
	if err != nil {
		return nil, err
	}
	return json.Marshal(History{Sync: raw, Part: part, Parts: parts})
}
