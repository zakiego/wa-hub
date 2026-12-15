// Package normalize turns whatsmeow messages into plain rows. Pure: no
// database, no client, so tests drive it with protobufs built by hand.
// Ported from src/ingest/normalize.ts; the decisions are the same, read off
// whatsmeow's shapes instead of Baileys' loose objects.
package normalize

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/jid"
)

// Out kinds.
const (
	KindMessage = "message"
	KindEdit    = "edit"
	KindRevoke  = "revoke"
	KindSkip    = "skip"
)

// ChatRef says which chat a message belongs to. A dm carries the phone and or
// LID digits of the person; a group carries its JID.
type ChatRef struct {
	Kind string // dm or group
	PN   string
	LID  string
	JID  string
}

// Media is what the archive knows about an attachment before downloading it.
type Media struct {
	Kind      string // image, video, audio, document, sticker
	Mime      *string
	Filename  *string
	Bytes     *int64
	Seconds   *int64
	Width     *int64
	Height    *int64
	VoiceNote bool
	// Source is the flat JSON the media queue downloads from (see Source).
	Source []byte
}

// Message is one row for the messages table.
type Message struct {
	WaMessageID   string
	Chat          ChatRef
	FromMe        bool
	SenderJID     *string
	SenderName    *string
	SenderPN      string // phone and LID digits of the sender when known: a mapping
	SenderLID     string
	Type          string
	Body          *string
	Quoted        *string
	ReactionEmoji *string
	ReactionTo    *string
	SentAt        int64
	Revoked       bool
	Media         *Media
}

// Out is what one message turns into: a row, a patch of another row, or
// nothing (with the reason).
type Out struct {
	Kind     string
	Message  *Message
	TargetID string
	Chat     ChatRef
	Body     *string
	At       int64
	Reason   string
}

// SentAt is the time Out sorts by: when the message was sent, or when the
// patch was made.
func (o Out) SentAt() int64 {
	switch o.Kind {
	case KindMessage:
		return o.Message.SentAt
	case KindEdit, KindRevoke:
		return o.At
	}
	return 0
}

// Source is the flat JSON a media row keeps until its bytes are stored, so
// the media queue can download without protobufs. Bytes are standard base64.
type Source struct {
	V             int    `json:"v"`
	Chat          string `json:"chat"`
	Sender        string `json:"sender"`
	FromMe        bool   `json:"fromMe"`
	Group         bool   `json:"group"`
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	DirectPath    string `json:"directPath"`
	MediaKey      []byte `json:"mediaKey"`
	FileEncSha256 []byte `json:"fileEncSha256"`
	FileSha256    []byte `json:"fileSha256"`
	FileLength    int64  `json:"fileLength"`
	Mime          string `json:"mime"`
}

// Unwrap strips the wrappers WhatsApp puts around content (ephemeral, view
// once, ...), up to 5 deep, in the order Node checked them.
func Unwrap(m *waE2E.Message) *waE2E.Message {
	for i := 0; i < 5 && m != nil; i++ {
		var inner *waE2E.Message
		switch {
		case m.GetEphemeralMessage().GetMessage() != nil:
			inner = m.GetEphemeralMessage().GetMessage()
		case m.GetViewOnceMessage().GetMessage() != nil:
			inner = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2().GetMessage() != nil:
			inner = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension().GetMessage() != nil:
			inner = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetDocumentWithCaptionMessage().GetMessage() != nil:
			inner = m.GetDocumentWithCaptionMessage().GetMessage()
		case m.GetDeviceSentMessage().GetMessage() != nil:
			inner = m.GetDeviceSentMessage().GetMessage()
		case m.GetEditedMessage().GetMessage() != nil:
			inner = m.GetEditedMessage().GetMessage()
		case m.GetAssociatedChildMessage().GetMessage() != nil:
			// An album's photos and videos arrive wrapped like this.
			inner = m.GetAssociatedChildMessage().GetMessage()
		}
		if inner == nil {
			break
		}
		m = inner
	}
	return m
}

// chatOf is the chat an address belongs to, or false for statuses,
// newsletters and broadcasts. alts are other addresses of the same person.
func chatOf(remote string, alts ...string) (ChatRef, bool) {
	switch jid.Kind(remote) {
	case jid.KindGroup:
		return ChatRef{Kind: "group", JID: remote}, true
	case jid.KindPN, jid.KindLID:
		pn, lid := jid.Identity(append([]string{remote}, alts...)...)
		return ChatRef{Kind: "dm", PN: pn, LID: lid}, true
	}
	return ChatRef{}, false
}

// common is what Live and Historical read off their own shapes.
type common struct {
	id         string
	chat       ChatRef
	fromMe     bool
	sentAt     int64
	senderJID  *string
	senderName *string
	senderPN   string
	senderLID  string
	content    *waE2E.Message
	media      Source // the address half of a media source
}

// Live normalizes one message whatsmeow handed over as it arrived.
func Live(info event.Info, m *waE2E.Message, now int64) Out {
	if info.ID == "" {
		return skip("no key id")
	}
	var alts []string
	if info.FromMe {
		alts = []string{info.RecipientAlt}
	} else if jid.Kind(info.Chat) != jid.KindGroup {
		alts = []string{info.Sender, info.SenderAlt}
	}
	chat, ok := chatOf(info.Chat, alts...)
	if !ok {
		return skip("not a chat: " + info.Chat)
	}
	sentAt := info.TimestampMs
	if sentAt == 0 {
		sentAt = now
	}
	c := common{id: info.ID, chat: chat, fromMe: info.FromMe, sentAt: sentAt, content: Unwrap(m)}
	c.media = Source{V: 1, Chat: info.Chat, Sender: info.Sender, FromMe: info.FromMe, Group: chat.Kind == "group", ID: info.ID}
	if chat.Kind == "group" {
		c.senderJID = person(info.Sender, info.SenderAlt)
		c.senderPN, c.senderLID = jid.Identity(info.Sender, info.SenderAlt)
	} else {
		c.senderPN, c.senderLID = chat.PN, chat.LID
	}
	if !info.FromMe {
		c.senderName = firstNonEmpty(info.PushName, info.VerifiedName)
	}
	return build(c, 0, nil)
}

// Historical normalizes one message from a history blob, in the conversation
// chatJID.
func Historical(chatJID string, w *waWeb.WebMessageInfo, now int64) Out {
	key := w.GetKey()
	if key.GetID() == "" {
		return skip("no key id")
	}
	remote := chatJID
	if remote == "" {
		remote = key.GetRemoteJID()
	}
	chat, ok := chatOf(remote)
	if !ok {
		return skip("not a chat: " + remote)
	}
	sentAt := int64(w.GetMessageTimestamp()) * 1000
	if sentAt == 0 {
		sentAt = now
	}
	fromMe := key.GetFromMe()
	c := common{id: key.GetID(), chat: chat, fromMe: fromMe, sentAt: sentAt, content: Unwrap(w.GetMessage())}
	participant := w.GetParticipant()
	if participant == "" {
		participant = key.GetParticipant()
	}
	sender := participant
	if chat.Kind != "group" && !fromMe {
		sender = remote
	}
	c.media = Source{V: 1, Chat: remote, Sender: sender, FromMe: fromMe, Group: chat.Kind == "group", ID: key.GetID()}
	if chat.Kind == "group" {
		c.senderJID = person(participant)
		c.senderPN, c.senderLID = jid.Identity(participant)
	} else {
		c.senderPN, c.senderLID = chat.PN, chat.LID
	}
	if !fromMe {
		c.senderName = firstNonEmpty(w.GetPushName(), w.GetVerifiedBizName())
	}
	return build(c, int32(w.GetMessageStubType()), w.GetMessageStubParameters())
}

func build(c common, stub int32, stubParams []string) Out {
	content := c.content

	// Protocol messages patch another row instead of becoming one.
	if p := content.GetProtocolMessage(); p != nil {
		target := p.GetKey().GetID()
		typ := int32(-1)
		if p.Type != nil {
			typ = int32(p.GetType())
		}
		if target != "" && typ == int32(waE2E.ProtocolMessage_REVOKE) {
			return Out{Kind: KindRevoke, TargetID: target, Chat: c.chat, At: c.sentAt}
		}
		if target != "" && typ == int32(waE2E.ProtocolMessage_MESSAGE_EDIT) {
			var body *string
			if edited := Unwrap(p.GetEditedMessage()); edited != nil {
				body = textOf(edited)
			}
			at := c.sentAt
			if p.TimestampMS != nil {
				at = p.GetTimestampMS()
			}
			return Out{Kind: KindEdit, TargetID: target, Chat: c.chat, Body: body, At: at}
		}
		return skip(fmt.Sprintf("protocol %d", typ))
	}

	m := &Message{
		WaMessageID: c.id,
		Chat:        c.chat,
		FromMe:      c.fromMe,
		SenderJID:   c.senderJID,
		SenderName:  c.senderName,
		SenderPN:    c.senderPN,
		SenderLID:   c.senderLID,
		SentAt:      c.sentAt,
	}

	// History hands over revoked messages as an empty stub with the original key.
	if content == nil && stub == int32(waWeb.WebMessageInfo_REVOKE) {
		m.Type, m.Revoked = "text", true
		return message(m)
	}
	if content == nil {
		if stub != 0 {
			body := fmt.Sprintf("stub %d", stub)
			if len(stubParams) > 0 {
				body += ": " + strings.Join(stubParams, ", ")
			}
			m.Type, m.Body = "system", &body
			return message(m)
		}
		return skip("no content")
	}

	if r := content.GetReactionMessage(); r != nil {
		emoji := r.GetText()
		m.Type, m.ReactionEmoji = "reaction", &emoji
		if id := r.GetKey().GetID(); id != "" {
			m.ReactionTo = &id
		}
		return message(m)
	}

	if media := mediaOf(content, c.media); media != nil {
		m.Type, m.Body, m.Media, m.Quoted = media.Kind, textOf(content), media, quotedOf(content)
		return message(m)
	}

	m.Type, m.Body = describe(content)
	if m.Type == "unsupported" && plumbingOnly(content) {
		return skip("plumbing only")
	}
	m.Quoted = quotedOf(content)
	return message(m)
}

func message(m *Message) Out { return Out{Kind: KindMessage, Message: m} }
func skip(reason string) Out { return Out{Kind: KindSkip, Reason: reason} }

func person(jids ...string) *string {
	for _, j := range jids {
		if p := jid.Person(j); p != "" {
			return &p
		}
	}
	return nil
}

func firstNonEmpty(ss ...string) *string {
	for _, s := range ss {
		if s != "" {
			return &s
		}
	}
	return nil
}

// textOf is the text or caption: the first one set, and an empty one is none.
func textOf(c *waE2E.Message) *string {
	var t *string
	switch {
	case c.Conversation != nil:
		t = c.Conversation
	case c.ExtendedTextMessage != nil && c.ExtendedTextMessage.Text != nil:
		t = c.ExtendedTextMessage.Text
	case c.ImageMessage != nil && c.ImageMessage.Caption != nil:
		t = c.ImageMessage.Caption
	case c.VideoMessage != nil && c.VideoMessage.Caption != nil:
		t = c.VideoMessage.Caption
	case c.DocumentMessage != nil && c.DocumentMessage.Caption != nil:
		t = c.DocumentMessage.Caption
	}
	if t == nil || *t == "" {
		return nil
	}
	s := *t
	return &s
}

// quotedOf is the first quoted message id found on any sub-message that has
// a context info, in field number order.
func quotedOf(c *waE2E.Message) *string {
	r := c.ProtoReflect()
	type set struct {
		num protoreflect.FieldNumber
		msg protoreflect.Message
	}
	var subs []set
	r.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() {
			subs = append(subs, set{fd.Number(), v.Message()})
		}
		return true
	})
	sort.Slice(subs, func(i, j int) bool { return subs[i].num < subs[j].num })
	for _, s := range subs {
		ctx := s.msg.Descriptor().Fields().ByName("contextInfo")
		if ctx == nil || ctx.Kind() != protoreflect.MessageKind || !s.msg.Has(ctx) {
			continue
		}
		ci := s.msg.Get(ctx).Message()
		sid := ci.Descriptor().Fields().ByName("stanzaID")
		if sid == nil || !ci.Has(sid) {
			continue
		}
		if id := ci.Get(sid).String(); id != "" {
			return &id
		}
	}
	return nil
}

// plumbingOnly says the message carries nothing to show: only a context info
// and or a sender key.
func plumbingOnly(c *waE2E.Message) bool {
	only := true
	c.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		switch fd.Name() {
		case "messageContextInfo", "senderKeyDistributionMessage":
			return true
		}
		only = false
		return false
	})
	return only
}

type mediaFields interface {
	GetMimetype() string
	GetFileLength() uint64
	GetMediaKey() []byte
	GetFileEncSHA256() []byte
	GetFileSHA256() []byte
	GetDirectPath() string
}

func mediaOf(c *waE2E.Message, src Source) *Media {
	var (
		f       mediaFields
		kind    string
		mime    *string
		length  *uint64
		name    *string
		seconds *uint32
		width   *uint32
		height  *uint32
		voice   bool
	)
	switch {
	case c.ImageMessage != nil:
		x := c.ImageMessage
		f, kind, mime, length, width, height = x, "image", x.Mimetype, x.FileLength, x.Width, x.Height
	case c.VideoMessage != nil:
		x := c.VideoMessage
		f, kind, mime, length, seconds, width, height = x, "video", x.Mimetype, x.FileLength, x.Seconds, x.Width, x.Height
	case c.PtvMessage != nil:
		x := c.PtvMessage
		f, kind, mime, length, seconds, width, height = x, "video", x.Mimetype, x.FileLength, x.Seconds, x.Width, x.Height
	case c.AudioMessage != nil:
		x := c.AudioMessage
		f, kind, mime, length, seconds, voice = x, "audio", x.Mimetype, x.FileLength, x.Seconds, x.GetPTT()
	case c.DocumentMessage != nil:
		x := c.DocumentMessage
		f, kind, mime, length, name = x, "document", x.Mimetype, x.FileLength, x.FileName
	case c.StickerMessage != nil:
		x := c.StickerMessage
		f, kind, mime, length, width, height = x, "sticker", x.Mimetype, x.FileLength, x.Width, x.Height
	default:
		return nil
	}
	src.Kind = kind
	src.DirectPath = f.GetDirectPath()
	src.MediaKey = f.GetMediaKey()
	src.FileEncSha256 = f.GetFileEncSHA256()
	src.FileSha256 = f.GetFileSHA256()
	src.FileLength = int64(f.GetFileLength())
	src.Mime = f.GetMimetype()
	b, _ := json.Marshal(src)
	return &Media{
		Kind:      kind,
		Mime:      copyStr(mime),
		Filename:  copyStr(name),
		Bytes:     u64(length),
		Seconds:   u32(seconds),
		Width:     u32(width),
		Height:    u32(height),
		VoiceNote: voice,
		Source:    b,
	}
}

func copyStr(p *string) *string {
	if p == nil {
		return nil
	}
	s := *p
	return &s
}

// u64 and u32 read a number the way Node's toNumber did: unset is null, and
// zero is kept as zero.
func u64(p *uint64) *int64 {
	if p == nil {
		return nil
	}
	n := int64(*p)
	return &n
}

func u32(p *uint32) *int64 {
	if p == nil {
		return nil
	}
	n := int64(*p)
	return &n
}

// jsNumber prints a float the way JavaScript's String(n) does for the values
// a location carries. An unset coordinate is NaN, as Number(undefined) is.
func jsNumber(p *float64) string {
	if p == nil || math.IsNaN(*p) {
		return "NaN"
	}
	if math.IsInf(*p, 1) {
		return "Infinity"
	}
	if math.IsInf(*p, -1) {
		return "-Infinity"
	}
	if *p == 0 {
		return "0"
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

// describe is the type and body of a content message that isn't media or a
// protocol message.
func describe(c *waE2E.Message) (string, *string) {
	if c.Conversation != nil || c.ExtendedTextMessage != nil {
		return "text", textOf(c)
	}
	if loc := c.LocationMessage; loc != nil {
		return "location", locationBody([]string{loc.GetName(), loc.GetAddress()}, loc.DegreesLatitude, loc.DegreesLongitude)
	}
	if loc := c.LiveLocationMessage; loc != nil {
		return "location", locationBody(nil, loc.DegreesLatitude, loc.DegreesLongitude)
	}
	if x := c.ContactMessage; x != nil {
		return "contacts", x.DisplayName
	}
	if x := c.ContactsArrayMessage; x != nil {
		var names []string
		for _, ct := range x.GetContacts() {
			if n := ct.GetDisplayName(); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			s := strings.Join(names, ", ")
			return "contacts", &s
		}
		return "contacts", firstNonEmpty(x.GetDisplayName())
	}
	poll := c.PollCreationMessage
	if poll == nil {
		poll = c.PollCreationMessageV2
	}
	if poll == nil {
		poll = c.PollCreationMessageV3
	}
	if poll != nil {
		lines := []string{poll.GetName()}
		for _, o := range poll.GetOptions() {
			if n := o.GetOptionName(); n != "" {
				lines = append(lines, "- "+n)
			}
		}
		s := strings.Join(lines, "\n")
		return "poll", &s
	}
	if s := interactiveOf(c); s != nil {
		return "interactive", s
	}
	if a := c.AlbumMessage; a != nil {
		return "album", albumBody(a.GetExpectedImageCount(), a.GetExpectedVideoCount())
	}
	return "unsupported", nil
}

// albumBody counts what an album header announces, as "3 photos, 1 video".
// The photos and videos themselves arrive as their own messages after it.
func albumBody(images, videos uint32) *string {
	var parts []string
	if images > 0 {
		parts = append(parts, plural(images, "photo"))
	}
	if videos > 0 {
		parts = append(parts, plural(videos, "video"))
	}
	if len(parts) == 0 {
		return nil
	}
	s := strings.Join(parts, ", ")
	return &s
}

func plural(n uint32, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.FormatUint(uint64(n), 10) + " " + noun + "s"
}

func locationBody(parts []string, lat, lng *float64) *string {
	var label []string
	for _, p := range parts {
		if p != "" {
			label = append(label, p)
		}
	}
	s := fmt.Sprintf("(%s, %s)", jsNumber(lat), jsNumber(lng))
	if len(label) > 0 {
		s = strings.Join(label, ", ") + " " + s
	}
	return &s
}

// interactiveOf is the visible text of buttons, lists, templates and the
// replies to them: the first field set, even when empty.
func interactiveOf(c *waE2E.Message) *string {
	var p *string
	tpl := c.GetTemplateMessage().GetHydratedTemplate()
	body := c.GetInteractiveMessage().GetBody()
	switch {
	case c.ButtonsMessage != nil && c.ButtonsMessage.ContentText != nil:
		p = c.ButtonsMessage.ContentText
	case tpl != nil && tpl.HydratedContentText != nil:
		p = tpl.HydratedContentText
	case c.ListMessage != nil && c.ListMessage.Description != nil:
		p = c.ListMessage.Description
	case body != nil && body.Text != nil:
		p = body.Text
	case buttonsResponseText(c) != nil:
		p = buttonsResponseText(c)
	case c.ListResponseMessage != nil && c.ListResponseMessage.Title != nil:
		p = c.ListResponseMessage.Title
	case c.TemplateButtonReplyMessage != nil && c.TemplateButtonReplyMessage.SelectedDisplayText != nil:
		p = c.TemplateButtonReplyMessage.SelectedDisplayText
	}
	return copyStr(p)
}

func buttonsResponseText(c *waE2E.Message) *string {
	if r, ok := c.GetButtonsResponseMessage().GetResponse().(*waE2E.ButtonsResponseMessage_SelectedDisplayText); ok {
		return &r.SelectedDisplayText
	}
	return nil
}
