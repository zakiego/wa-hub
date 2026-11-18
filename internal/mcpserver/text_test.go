package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/queries"
)

// Node (mcp.test.ts): "picks a plan from the mime type".
func TestMediaPlanFromMime(t *testing.T) {
	for mime, want := range map[string]string{
		"image/jpeg":             PlanImage,
		"audio/ogg; codecs=opus": PlanAudio,
		"application/pdf":        PlanDocument,
		"text/csv":               PlanText,
		"video/mp4":              PlanNone,
		"":                       PlanNone,
		" IMAGE/PNG ; x=y":       PlanImage,
	} {
		if got := MediaPlan(mime); got != want {
			t.Errorf("%q: %s, want %s", mime, got, want)
		}
	}
	if BaseMime("Audio/OGG; codecs=opus") != "audio/ogg" {
		t.Fatal(BaseMime("Audio/OGG; codecs=opus"))
	}
}

func TestClipTextCountsUTF16(t *testing.T) {
	if ClipText("short") != "short" {
		t.Fatal("short text stays")
	}
	long := strings.Repeat("😀", 20_001) // 40,002 units
	got := ClipText(long)
	if !strings.HasPrefix(got, strings.Repeat("😀", 20_000)+"\n\n[cut: 40002 characters, these are the first 40000]") {
		t.Fatalf("%q", got[len(got)-60:])
	}
}

func s(v string) *string { return &v }

func TestChatName(t *testing.T) {
	group := "group"
	for _, c := range []struct {
		chat queries.ChatItem
		want string
	}{
		{queries.ChatItem{SavedName: s("Bu Rahmah"), ProfileName: s("Rahmah")}, "Bu Rahmah"},
		{queries.ChatItem{ProfileName: s("Rahmah"), WaID: s("628")}, "Rahmah"},
		{queries.ChatItem{Title: s("Arisan")}, "Arisan"},
		{queries.ChatItem{WaID: s("6280000000101")}, "+6280000000101"},
		{queries.ChatItem{Lid: s("1900")}, "lid 1900"},
		{queries.ChatItem{Kind: &group}, "Unnamed group"},
		{queries.ChatItem{}, "Unknown"},
	} {
		if got := ChatName(c.chat); got != c.want {
			t.Errorf("%s, want %s", got, c.want)
		}
	}
}

func TestFitRowsDropsWholeRows(t *testing.T) {
	rows := make([]string, 100)
	for i := range rows {
		rows[i] = strings.Repeat("x", 1000)
	}
	var lastCut int
	out := FitRows(rows, func(r []string, cut int) string {
		lastCut = cut
		return strings.Join(r, "\n")
	})
	if len(out) > MaxText || lastCut != 100-len(strings.Split(out, "\n")) {
		t.Fatalf("%d chars, cut %d", len(out), lastCut)
	}
}

func TestDurAndPad(t *testing.T) {
	ms := func(v int64) *int64 { return &v }
	for _, c := range []struct {
		in   *int64
		want string
	}{{nil, "-"}, {ms(90_000), "2 min"}, {ms(30_000), "1 min"}, {ms(3_600_000), "1.0 h"}, {ms(5_580_000), "1.6 h"}} {
		if got := dur(c.in); got != c.want {
			t.Errorf("%v: %s, want %s", c.in, got, c.want)
		}
	}
	if padStart(7, 3) != "  7" || padStart(1234, 3) != "1234" {
		t.Fatal("padStart")
	}
}

func TestArgsDefaultsAndStrictness(t *testing.T) {
	params := []param{accountParam, {name: "limit", kind: "integer", min: f(1), max: f(100), def: int64(30)}, {name: "cursor", kind: "string", max: f(100), optional: true}}
	got, err := parse(json.RawMessage(`{"account":"vorneo"}`), params)
	if err != nil || got["limit"] != int64(30) || got["cursor"] != nil {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{`{}`, `{"account":""}`, `{"account":"vorneo","limit":1.5}`, `{"account":"vorneo","limit":0}`, `{"account":"vorneo","x":1}`, `{"account":3}`} {
		if _, err := parse(json.RawMessage(bad), params); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	sch := schema(params)
	if sch["additionalProperties"] != false || len(sch["required"].([]string)) != 1 {
		t.Fatalf("%v", sch)
	}
}
