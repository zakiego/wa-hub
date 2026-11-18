package reader

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Node (mcp.test.ts): "calls Whisper and toMarkdown over the REST API".
func TestWhisperAndToMarkdownOverREST(t *testing.T) {
	var urls []string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())
		if r.Header.Get("authorization") != "Bearer tok" {
			t.Errorf("auth %q", r.Header.Get("authorization"))
		}
		rec := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, "/tomarkdown") {
			_, params, _ := mime.ParseMediaType(r.Header.Get("content-type"))
			part, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
			if err != nil || part.FormName() != "files" || part.FileName() != "a.pdf" || part.Header.Get("content-type") != "application/pdf" {
				t.Errorf("form part: %v %+v", err, part)
			}
			json.NewEncoder(rec).Encode(map[string]any{"result": []map[string]any{{"format": "markdown", "data": "# a.pdf\n\nIsi kontrak"}}})
		} else {
			var body map[string]string
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &body)
			if body["language"] != "id" || body["audio"] != "AQ==" {
				t.Errorf("body %v", body)
			}
			json.NewEncoder(rec).Encode(map[string]any{"result": map[string]any{"text": " halo "}})
		}
		return rec.Result(), nil
	})}
	r := NewWorkersAI("acc", "tok", client)
	ctx := context.Background()
	if got, err := r.Transcribe(ctx, []byte{1}, "audio/ogg", "id"); err != nil || got != "halo" {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := r.ToMarkdown(ctx, []byte{1}, "application/pdf", "a.pdf"); err != nil || got != "# a.pdf\n\nIsi kontrak" {
		t.Fatalf("%q %v", got, err)
	}
	want := []string{
		"https://api.cloudflare.com/client/v4/accounts/acc/ai/run/@cf/openai/whisper-large-v3-turbo",
		"https://api.cloudflare.com/client/v4/accounts/acc/ai/tomarkdown",
	}
	if strings.Join(urls, " ") != strings.Join(want, " ") {
		t.Fatalf("%v", urls)
	}
}

func TestErrorsNameTheCall(t *testing.T) {
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, "/tomarkdown") {
			json.NewEncoder(rec).Encode(map[string]any{"result": []map[string]any{{"format": "error", "error": "encrypted"}}})
		} else {
			rec.WriteHeader(403)
			io.WriteString(rec, "nope")
		}
		return rec.Result(), nil
	})}
	r := NewWorkersAI("acc", "tok", client)
	if _, err := r.Transcribe(context.Background(), nil, "audio/ogg", "id"); err == nil || err.Error() != "Workers AI transcription failed: HTTP 403 nope" {
		t.Fatal(err)
	}
	if _, err := r.ToMarkdown(context.Background(), nil, "application/pdf", "a.pdf"); err == nil || err.Error() != "the file couldn't be read: encrypted" {
		t.Fatal(err)
	}
}

func TestFromEnv(t *testing.T) {
	env := map[string]string{"CF_AI_ACCOUNT_ID": " acc "}
	get := func(k string) string { return env[k] }
	if FromEnv(get, nil) != nil {
		t.Fatal("no token, no reader")
	}
	env["CF_AI_TOKEN"] = "tok"
	r, ok := FromEnv(get, nil).(*workersAI)
	if !ok || !strings.Contains(r.base, "/accounts/acc/ai") {
		t.Fatalf("%+v", r)
	}
}
