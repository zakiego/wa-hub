/**
 * Reads a file's contents for a model: a voice note's transcript, a document's text.
 * Optional: without one, get_media returns images and plain text only. The one
 * implementation here calls Cloudflare Workers AI over its REST API (the same
 * models vorneo's Worker used through its AI binding), with an account id and an
 * API token that can run Workers AI. Nothing read is stored: not the bytes, not the text.
 *
 * Env: CF_AI_ACCOUNT_ID, and CF_AI_TOKEN or the Docker secret cf-ai-token.
 */
import { secret } from "../shared/db.ts";

export type MediaReader = {
  transcribe(bytes: Uint8Array, mime: string, language: string): Promise<string>;
  toMarkdown(bytes: Uint8Array, mime: string, filename: string): Promise<string>;
};

export const WHISPER = "@cf/openai/whisper-large-v3-turbo";

export function readerFromEnv(env: NodeJS.ProcessEnv, fetchImpl: typeof fetch = fetch): MediaReader | null {
  const account = env.CF_AI_ACCOUNT_ID?.trim();
  const token = secret(env, "CF_AI_TOKEN", "cf-ai-token");
  if (!account || !token) return null;
  return createWorkersAiReader({ account, token, fetchImpl });
}

export function createWorkersAiReader(cfg: { account: string; token: string; fetchImpl?: typeof fetch }): MediaReader {
  const f = cfg.fetchImpl ?? fetch;
  const base = `https://api.cloudflare.com/client/v4/accounts/${encodeURIComponent(cfg.account)}/ai`;
  const auth = { authorization: `Bearer ${cfg.token}` };
  const failed = async (res: Response, what: string) =>
    new Error(`Workers AI ${what} failed: HTTP ${res.status} ${(await res.text().catch(() => "")).slice(0, 200)}`);
  return {
    async transcribe(bytes, _mime, language) {
      const res = await f(`${base}/run/${WHISPER}`, {
        method: "POST",
        headers: { ...auth, "content-type": "application/json" },
        body: JSON.stringify({ audio: Buffer.from(bytes).toString("base64"), language }),
      });
      if (!res.ok) throw await failed(res, "transcription");
      const body = (await res.json()) as { result?: { text?: string } };
      return body.result?.text?.trim() ?? "";
    },
    async toMarkdown(bytes, mime, filename) {
      const form = new FormData();
      form.append("files", new Blob([Buffer.from(bytes)], { type: mime }), filename);
      const res = await f(`${base}/tomarkdown`, { method: "POST", headers: auth, body: form });
      if (!res.ok) throw await failed(res, "toMarkdown");
      const body = (await res.json()) as { result?: Array<{ format?: string; data?: string; error?: string }> };
      const first = body.result?.[0];
      if (!first || first.format === "error") throw new Error(`the file couldn't be read: ${first?.error ?? "no result"}`);
      return first.data ?? "";
    },
  };
}
