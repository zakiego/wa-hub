package httpapi

import (
	"net/url"
	"testing"
)

type feedItem struct {
	id, account, chatKind, sentAt, text, media string
	sender                                     any
}

func feedItems(t *testing.T, a answer) []feedItem {
	t.Helper()
	var out []feedItem
	for _, raw := range a.arr("items") {
		it := raw.(map[string]any)
		if it["kind"] != "message" || it["deleted"] != false {
			t.Fatalf("item: %v", it)
		}
		d := it["data"].(map[string]any)
		s := func(k string) string { v, _ := d[k].(string); return v }
		out = append(out, feedItem{id: it["id"].(string), account: s("account"), chatKind: s("chatKind"), sentAt: s("sentAt"), text: s("text"), media: s("media"), sender: d["sender"]})
	}
	return out
}

func feedPage(h *hub, token, query string) answer {
	return h.call("GET", "/api/v1/changes"+query, token, "")
}

func TestChangesFeedReadsEveryAccountTheTokenHolds(t *testing.T) {
	h := newHub(t)
	r := feedPage(h, h.every, "")
	want(t, "status", r.status, 200)
	items := feedItems(t, r)
	if len(items) != 3 {
		t.Fatalf("items: %s", r.raw)
	}
	want(t, "hasMore", r.body["hasMore"], false)
	seen := map[string]int{}
	for _, it := range items {
		seen[it.account]++
	}
	want(t, "vorneo", seen["vorneo"], 1)
	want(t, "personal", seen["personal"], 2)
	for _, it := range items {
		if it.text == "Foto" {
			want(t, "media", it.media, "image")
			want(t, "sentAt", it.sentAt, "2026-11-13T02:05:00.000Z")
		}
	}

	// Read to the end: the next page is empty and says so.
	again := feedPage(h, h.every, "?cursor="+url.QueryEscape(r.body["nextCursor"].(string)))
	want(t, "again", again.status, 200)
	want(t, "again items", len(again.arr("items")), 0)
	want(t, "again hasMore", again.body["hasMore"], false)
}

func TestChangesFeedPagesWithoutRepeats(t *testing.T) {
	h := newHub(t)
	ids := map[string]bool{}
	cursor := ""
	for page := 0; page < 10; page++ {
		q := "?limit=1"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		r := feedPage(h, h.every, q)
		want(t, "status", r.status, 200)
		for _, it := range feedItems(t, r) {
			if ids[it.id] {
				t.Fatalf("repeat %s", it.id)
			}
			ids[it.id] = true
		}
		cursor = r.body["nextCursor"].(string)
		if r.body["hasMore"] == false {
			break
		}
	}
	want(t, "seen", len(ids), 3)
}

func TestChangesFeedStaysInsideTheTokensAccounts(t *testing.T) {
	h := newHub(t)
	items := feedItems(t, feedPage(h, h.vorneoRead, ""))
	want(t, "count", len(items), 1)
	want(t, "account", items[0].account, "vorneo")
	want(t, "text", items[0].text, "Rumah masih ada?")
	if items[0].sender == nil {
		t.Fatal("an inbound message names its sender")
	}
}

func TestChangesFeedSinceIsAFloor(t *testing.T) {
	h := newHub(t)
	r := feedPage(h, h.every, "?since=2026-11-13T01:30:00Z")
	items := feedItems(t, r)
	want(t, "count", len(items), 2)
	for _, it := range items {
		want(t, "account", it.account, "personal")
	}
	// The default floor is 30 days back, so everything here is in.
	want(t, "default", len(feedItems(t, feedPage(h, h.every, ""))), 3)
	// A floor after every message leaves nothing.
	want(t, "late", len(feedItems(t, feedPage(h, h.every, "?since=2026-11-14"))), 0)
}

func TestChangesFeedRejectsBadInput(t *testing.T) {
	h := newHub(t)
	r := feedPage(h, h.every, "?cursor=nope")
	want(t, "cursor", r.status, 400)
	want(t, "cursor error", r.body["error"], "bad_cursor")
	want(t, "since", feedPage(h, h.every, "?since=yesterday").status, 400)
	want(t, "no token", serve(h.app, "GET", "/api/v1/changes", nil, "").status, 401)
	want(t, "post", h.call("POST", "/api/v1/changes", h.every, "").status, 404)
}
