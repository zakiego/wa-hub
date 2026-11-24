package mcpserver

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zakiego/wa-hub/internal/jsstr"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/tz"
)

// MaxText is about 64 KB of text per result, as Lumbung's MCP caps it.
const MaxText = 64_000

// MediaTextMax is where read text is cut, under the 50,000 characters Claude
// Code hands a model whole.
const MediaTextMax = 40_000

// Largest file each plan reads. An image past 3.75 MB is past the API's 5 MB
// once in base64.
const (
	MaxImageBytes    = 3_750_000
	MaxDocumentBytes = 10_000_000
	MaxTextBytes     = 1_000_000
	MaxAudioBytes    = 10_000_000
)

// The plans: how get_media reads a file.
const (
	PlanImage    = "image"
	PlanDocument = "document"
	PlanText     = "text"
	PlanAudio    = "audio"
	PlanNone     = "none"
)

// MaxBytes is each plan's limit.
var MaxBytes = map[string]int64{PlanImage: MaxImageBytes, PlanDocument: MaxDocumentBytes, PlanText: MaxTextBytes, PlanAudio: MaxAudioBytes}

var (
	ImageMimes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}
	// DocumentMimes are what Workers AI's toMarkdown reads.
	DocumentMimes = map[string]bool{
		"application/pdf": true,
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": true,
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       true,
		"application/vnd.ms-excel":                       true,
		"application/vnd.oasis.opendocument.text":        true,
		"application/vnd.oasis.opendocument.spreadsheet": true,
	}
)

// BaseMime is the type without parameters, lowercased.
func BaseMime(mime string) string {
	return strings.ToLower(queries.TrimJS(strings.SplitN(mime, ";", 2)[0]))
}

// MediaPlan picks how to read a file from its type.
func MediaPlan(mime string) string {
	m := BaseMime(mime)
	switch {
	case ImageMimes[m]:
		return PlanImage
	case DocumentMimes[m]:
		return PlanDocument
	case strings.HasPrefix(m, "text/") || m == "application/json":
		return PlanText
	case strings.HasPrefix(m, "audio/"):
		return PlanAudio
	}
	return PlanNone
}

// ClipText cuts read text at MediaTextMax and says so.
func ClipText(text string) string {
	if n := jsstr.Len(text); n > MediaTextMax {
		return jsstr.Slice(text, 0, MediaTextMax) + "\n\n[cut: " + strconv.Itoa(n) + " characters, these are the first " + strconv.Itoa(MediaTextMax) + "]"
	}
	return text
}

// timeIn is "2026-11-13 09:05" in the zone, "-" for none.
func timeIn(zone string, t *int64) string {
	if t == nil {
		return "-"
	}
	off, _ := tz.OffsetMs(zone, *t)
	return time.UnixMilli(*t + off).UTC().Format("2006-01-02 15:04")
}

func at(zone string, t int64) string { return timeIn(zone, &t) }

// ChatName is how a chat is called, best first.
func ChatName(c queries.ChatItem) string {
	switch {
	case c.SavedName != nil:
		return *c.SavedName
	case c.ProfileName != nil:
		return *c.ProfileName
	case c.Title != nil:
		return *c.Title
	case c.WaID != nil && *c.WaID != "":
		return "+" + *c.WaID
	case c.Lid != nil && *c.Lid != "":
		return "lid " + *c.Lid
	case c.Kind != nil && *c.Kind == "group":
		return "Unnamed group"
	}
	return "Unknown"
}

// collapse is .replace(/\s+/g, " ").
func collapse(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if queries.IsJSSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// previewOf is a chat's last message as one short line ("me: ok", "[image]").
func previewOf(c queries.ChatItem) string {
	preview := ""
	if p := c.LastPreview; p != nil {
		switch {
		case p.Direction == "out":
			preview = "me: "
		case p.SenderName != nil && *p.SenderName != "" && c.Kind != nil && *c.Kind == "group":
			preview = *p.SenderName + ": "
		}
		if p.Revoked {
			preview += "(deleted)"
		} else {
			body := ""
			switch {
			case p.Body != nil:
				body = *p.Body
			case p.VoiceNote:
				body = "[voice note]"
			default:
				body = "[" + p.Type + "]"
			}
			preview += jsstr.Slice(collapse(body), 0, 120)
		}
	}
	return preview
}

func chatLine(c queries.ChatItem, zone string) string {
	preview := previewOf(c)
	var flags []string
	if c.Kind != nil && *c.Kind == "group" {
		flags = append(flags, "group")
	}
	if c.NeedsReply {
		flags = append(flags, "waiting since "+timeIn(zone, c.AwaitingSince)+" ("+strconv.FormatInt(c.UnansweredCount, 10)+")")
	}
	if c.State != "open" {
		f := c.State
		if c.SnoozedUntil != nil && *c.SnoozedUntil != 0 {
			f += " until " + timeIn(zone, c.SnoozedUntil)
		}
		flags = append(flags, f)
	}
	line := "- [chat " + strconv.FormatInt(c.ID, 10) + "] " + ChatName(c)
	if c.WaID != nil && *c.WaID != "" {
		line += " (+" + *c.WaID + ")"
	}
	line += " · " + timeIn(zone, c.LastMessageAt)
	if len(flags) > 0 {
		line += " · " + strings.Join(flags, " · ")
	}
	return line + "\n  " + preview
}

func messageLine(m queries.MessageItem, chat queries.ChatItem, zone string) string {
	who := "me"
	if m.Direction != "out" {
		switch {
		case m.SenderName != nil:
			who = *m.SenderName
		case chat.Kind != nil && *chat.Kind == "dm":
			who = ChatName(chat)
		case m.SenderJid != nil:
			who = *m.SenderJid
		default:
			who = "someone"
		}
	}
	media := ""
	if md := m.Media; md != nil {
		kind := md.Kind
		if md.VoiceNote {
			kind = "voice note"
		}
		media = " [" + kind
		if md.Filename != nil && *md.Filename != "" {
			media += ` "` + *md.Filename + `"`
		}
		media += ", " + md.Status
		if md.Status == "stored" || md.Status == "deferred" {
			media += ": get_media message_id=" + strconv.FormatInt(m.ID, 10)
		}
		media += "]"
	}
	body := ""
	switch {
	case m.RevokedAt != nil && *m.RevokedAt != 0:
		body = "(deleted)"
	case m.Body != nil:
		body = *m.Body
	case m.Media == nil:
		body = "[" + m.Type + "]"
	}
	var extra []string
	if m.EditedAt != nil && *m.EditedAt != 0 {
		extra = append(extra, "edited")
	}
	if q := m.Quoted; q != nil {
		extra = append(extra, quoteLine(*q))
	}
	if len(m.Reactions) > 0 {
		var e strings.Builder
		for _, r := range m.Reactions {
			e.WriteString(r.Emoji)
		}
		extra = append(extra, e.String())
	}
	line := "[" + strconv.FormatInt(m.ID, 10) + "] " + at(zone, m.SentAt) + " " + who + ":" + media + " " + body
	if len(extra) > 0 {
		line += " (" + strings.Join(extra, "; ") + ")"
	}
	return line
}

// quoteLine names the message a reply quotes by its [<message id>], so a
// reader can open it, plus its type when it isn't text, a document's file
// name, and the start of its text or caption:
//
//	replying to [8128] document "Offer.pdf"
//	replying to [7904] "Is it still available?"
func quoteLine(q queries.Quoted) string {
	if q.ID == nil {
		return "replying to a message that isn't in the archive"
	}
	out := "replying to [" + strconv.FormatInt(*q.ID, 10) + "]"
	if q.Type != nil && *q.Type != "text" {
		out += " " + *q.Type
	}
	if q.Filename != nil && *q.Filename != "" {
		out += ` "` + *q.Filename + `"`
	}
	if q.Body != nil && *q.Body != "" {
		out += ` "` + jsstr.Slice(*q.Body, 0, 60) + `"`
	}
	return out
}

// FitRows drops rows from the end until the text fits in MaxText, and tells
// render how many were cut.
func FitRows[T any](rows []T, render func(rows []T, cut int) string) string {
	n := len(rows)
	out := render(rows, 0)
	for jsstr.Len(out) > MaxText && n > 1 {
		n = (n + 1) / 2
		out = render(rows[:n], len(rows)-n)
	}
	return out
}

// lines joins the non-empty lines, as [...].filter(Boolean).join("\n").
func lines(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "\n")
}

// dur is a duration for the stats table.
func dur(ms *int64) string {
	if ms == nil {
		return "-"
	}
	if *ms < 3_600_000 {
		return strconv.FormatInt(roundHalfUp(float64(*ms)/60_000), 10) + " min"
	}
	return strconv.FormatFloat(float64(*ms)/3_600_000, 'f', 1, 64) + " h"
}

func roundHalfUp(f float64) int64 {
	i := int64(f)
	if f < 0 && float64(i) != f {
		i--
	}
	if f-float64(i) >= 0.5 {
		i++
	}
	return i
}

// padStart is String(n).padStart(w).
func padStart(n int64, w int) string {
	s := strconv.FormatInt(n, 10)
	if len(s) < w {
		s = strings.Repeat(" ", w-len(s)) + s
	}
	return s
}

var (
	manyNewlines = regexp.MustCompile(`\n{3,}`)
	markRe       = regexp.MustCompile("[\u0002\u0003]")
)
