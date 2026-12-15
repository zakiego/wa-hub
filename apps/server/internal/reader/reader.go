// Package reader reads a file's contents for a model: a voice note's
// transcript, a document's text. Optional: without one, MCP's get_media
// returns images and plain text only. The one implementation calls
// Cloudflare Workers AI over its REST API with an account id and an API
// token that can run Workers AI. Nothing read is stored. Ported from
// src/mcp/reader.ts.
//
// Env: CF_AI_ACCOUNT_ID, and CF_AI_TOKEN or the Docker secret cf-ai-token.
package reader

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/jsstr"
)

// Whisper is the speech model.
const Whisper = "@cf/openai/whisper-large-v3-turbo"

// Reader reads files for a model.
type Reader interface {
	Transcribe(ctx context.Context, b []byte, mime, language string) (string, error)
	ToMarkdown(ctx context.Context, b []byte, mime, filename string) (string, error)
}

// FromEnv is the Workers AI reader the environment configures, or nil.
func FromEnv(getenv func(string) string, c *http.Client) Reader {
	account := strings.TrimSpace(getenv("CF_AI_ACCOUNT_ID"))
	token := db.Secret(getenv, "CF_AI_TOKEN", "cf-ai-token")
	if account == "" || token == "" {
		return nil
	}
	return NewWorkersAI(account, token, c)
}

type workersAI struct {
	base, token string
	http        *http.Client
}

// NewWorkersAI reads through Workers AI's REST API; a nil client is
// http.DefaultClient.
func NewWorkersAI(account, token string, c *http.Client) Reader {
	if c == nil {
		c = http.DefaultClient
	}
	return &workersAI{base: "https://api.cloudflare.com/client/v4/accounts/" + url.PathEscape(account) + "/ai", token: token, http: c}
}

func (r *workersAI) post(ctx context.Context, what, u, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "Bearer "+r.token)
	req.Header.Set("content-type", contentType)
	res, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("Workers AI %s failed: HTTP %d %s", what, res.StatusCode, jsstr.Slice(string(b), 0, 200))
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func (r *workersAI) Transcribe(ctx context.Context, b []byte, _ string, language string) (string, error) {
	payload, _ := json.Marshal(map[string]string{"audio": base64.StdEncoding.EncodeToString(b), "language": language})
	var out struct {
		Result *struct {
			Text *string `json:"text"`
		} `json:"result"`
	}
	if err := r.post(ctx, "transcription", r.base+"/run/"+Whisper, "application/json", bytes.NewReader(payload), &out); err != nil {
		return "", err
	}
	if out.Result == nil || out.Result.Text == nil {
		return "", nil
	}
	return strings.TrimSpace(*out.Result.Text), nil
}

func (r *workersAI) ToMarkdown(ctx context.Context, b []byte, mime, filename string) (string, error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename=%q`, filename))
	h.Set("Content-Type", mime)
	part, err := form.CreatePart(h)
	if err != nil {
		return "", err
	}
	part.Write(b)
	form.Close()
	var out struct {
		Result []struct {
			Format string  `json:"format"`
			Data   *string `json:"data"`
			Error  *string `json:"error"`
		} `json:"result"`
	}
	if err := r.post(ctx, "toMarkdown", r.base+"/tomarkdown", form.FormDataContentType(), &buf, &out); err != nil {
		return "", err
	}
	if len(out.Result) == 0 || out.Result[0].Format == "error" {
		reason := "no result"
		if len(out.Result) > 0 && out.Result[0].Error != nil {
			reason = *out.Result[0].Error
		}
		return "", fmt.Errorf("the file couldn't be read: %s", reason)
	}
	if out.Result[0].Data == nil {
		return "", nil
	}
	return *out.Result[0].Data, nil
}
