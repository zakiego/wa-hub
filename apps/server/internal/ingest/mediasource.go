package ingest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/zakiego/wa-hub/internal/normalize"
)

// Source is what a media row keeps until its bytes are stored: enough to
// download the file, or to ask the phone to upload it again. It has the
// flat JSON shape the normalizer writes (normalize.Source).
type Source normalize.Source

// JSON is s in the flat {"v":1,...} form.
func (s Source) JSON() []byte {
	s.V = 1
	b, _ := json.Marshal(normalize.Source(s))
	return b
}

// ParseSource reads a media.source in either form: the flat one the Go
// normalizer writes, or the Baileys message Node kept, which rows waiting at
// cutover still hold.
func ParseSource(b []byte) (Source, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return Source{}, err
	}
	if _, ok := probe["v"]; ok {
		var s normalize.Source
		if err := json.Unmarshal(b, &s); err != nil {
			return Source{}, err
		}
		if s.V != 1 {
			return Source{}, fmt.Errorf("unknown source version %d", s.V)
		}
		if s.DirectPath == "" || len(s.MediaKey) == 0 {
			return Source{}, errors.New("source has no directPath or mediaKey")
		}
		return Source(s), nil
	}
	if _, ok := probe["key"]; ok {
		return parseBaileys(b)
	}
	return Source{}, errors.New("neither the flat nor the Baileys source form")
}

// The media fields of a Baileys message, as Node's toJson stored them.
type baileysMedia struct {
	DirectPath    string          `json:"directPath"`
	MediaKey      json.RawMessage `json:"mediaKey"`
	FileEncSha256 json.RawMessage `json:"fileEncSha256"`
	FileSha256    json.RawMessage `json:"fileSha256"`
	FileLength    json.RawMessage `json:"fileLength"`
	Mimetype      string          `json:"mimetype"`
}

type baileysMessage map[string]json.RawMessage

// The wrappers normalize.ts:85-92 strips, in its order.
var baileysWrappers = []string{
	"ephemeralMessage", "viewOnceMessage", "viewOnceMessageV2", "viewOnceMessageV2Extension",
	"documentWithCaptionMessage", "deviceSentMessage", "editedMessage",
}

var baileysKinds = []struct{ field, kind string }{
	{"imageMessage", "image"},
	{"videoMessage", "video"},
	{"ptvMessage", "video"},
	{"audioMessage", "audio"},
	{"documentMessage", "document"},
	{"stickerMessage", "sticker"},
}

func parseBaileys(b []byte) (Source, error) {
	var raw struct {
		Key struct {
			RemoteJID   string `json:"remoteJid"`
			FromMe      bool   `json:"fromMe"`
			ID          string `json:"id"`
			Participant string `json:"participant"`
		} `json:"key"`
		Message baileysMessage `json:"message"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return Source{}, err
	}
	m := raw.Message
	for i := 0; i < 5 && m != nil; i++ {
		var inner baileysMessage
		for _, w := range baileysWrappers {
			v, ok := m[w]
			if !ok || isNull(v) {
				continue
			}
			var wrapper struct {
				Message baileysMessage `json:"message"`
			}
			if json.Unmarshal(v, &wrapper) == nil && wrapper.Message != nil {
				inner = wrapper.Message
				break
			}
		}
		if inner == nil {
			break
		}
		m = inner
	}
	for _, k := range baileysKinds {
		v, ok := m[k.field]
		if !ok || isNull(v) {
			continue
		}
		var bm baileysMedia
		if err := json.Unmarshal(v, &bm); err != nil {
			return Source{}, fmt.Errorf("%s: %w", k.field, err)
		}
		s := Source{
			V:          1,
			Chat:       raw.Key.RemoteJID,
			FromMe:     raw.Key.FromMe,
			Group:      strings.HasSuffix(raw.Key.RemoteJID, "@g.us"),
			ID:         raw.Key.ID,
			Kind:       k.kind,
			DirectPath: bm.DirectPath,
			Mime:       bm.Mimetype,
		}
		s.Sender = raw.Key.Participant
		if s.Sender == "" {
			s.Sender = raw.Key.RemoteJID
		}
		var err error
		if s.MediaKey, err = bufferOf(bm.MediaKey); err != nil {
			return Source{}, fmt.Errorf("mediaKey: %w", err)
		}
		if s.FileEncSha256, err = bufferOf(bm.FileEncSha256); err != nil {
			return Source{}, fmt.Errorf("fileEncSha256: %w", err)
		}
		if s.FileSha256, err = bufferOf(bm.FileSha256); err != nil {
			return Source{}, fmt.Errorf("fileSha256: %w", err)
		}
		if s.FileLength, err = longOf(bm.FileLength); err != nil {
			return Source{}, fmt.Errorf("fileLength: %w", err)
		}
		if s.DirectPath == "" || len(s.MediaKey) == 0 {
			return Source{}, errors.New("source has no directPath or mediaKey")
		}
		return s, nil
	}
	return Source{}, errors.New("no media in the Baileys message")
}

func isNull(v json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(v), []byte("null")) }

// bufferOf reads bytes as Node's toJson wrote them: {"type":"Buffer","data":
// "<base64>"}. A data array of numbers (Buffer.toJSON) and a bare base64
// string are read too. Missing is nil.
func bufferOf(v json.RawMessage) ([]byte, error) {
	if len(v) == 0 || isNull(v) {
		return nil, nil
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		return base64.StdEncoding.DecodeString(s)
	}
	var obj struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(v, &obj); err != nil {
		return nil, err
	}
	if len(obj.Data) == 0 {
		// A plain object of index to byte, as JSON.stringify writes a Uint8Array.
		var idx map[string]int
		if err := json.Unmarshal(v, &idx); err != nil {
			return nil, err
		}
		out := make([]byte, len(idx))
		for k, n := range idx {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(out) {
				return nil, fmt.Errorf("bad byte index %q", k)
			}
			out[i] = byte(n)
		}
		return out, nil
	}
	if json.Unmarshal(obj.Data, &s) == nil {
		return base64.StdEncoding.DecodeString(s)
	}
	var arr []int
	if err := json.Unmarshal(obj.Data, &arr); err != nil {
		return nil, errors.New("buffer data is neither base64 nor an array")
	}
	out := make([]byte, len(arr))
	for i, n := range arr {
		out[i] = byte(n)
	}
	return out, nil
}

// longOf reads a length as a number, a decimal string, or a protobuf Long
// {low, high}. Missing is 0.
func longOf(v json.RawMessage) (int64, error) {
	if len(v) == 0 || isNull(v) {
		return 0, nil
	}
	var f float64
	if json.Unmarshal(v, &f) == nil {
		return int64(math.Trunc(f)), nil
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		return strconv.ParseInt(s, 10, 64)
	}
	var l struct {
		Low  int64 `json:"low"`
		High int64 `json:"high"`
	}
	if err := json.Unmarshal(v, &l); err != nil {
		return 0, err
	}
	return l.High<<32 | int64(uint32(l.Low)), nil
}
