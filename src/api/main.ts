/**
 * The app container: REST, MCP and the dashboard over every account in the registry.
 *
 * Env:
 *   WA_HUB_ACCOUNTS     the registry file, default ./accounts.json
 *   WA_HUB_TOKENS       the token file (tokens.ts), else the Docker secret
 *                       /run/secrets/wa-hub-tokens; none means /v1 and /mcp answer 503
 *   ACCESS_TEAM_DOMAIN, ACCESS_AUD, ACCESS_EMAILS
 *                       Cloudflare Access for /app (access.ts); unset turns /app/api off
 *   WA_HUB_DEV_IDENTITY dev only: an email /app/api trusts without Access
 *   CF_AI_ACCOUNT_ID, CF_AI_TOKEN (or the secret cf-ai-token)
 *                       Workers AI for MCP get_media's documents and voice notes (../mcp/reader.ts)
 *   PORT                default 3000
 *   HOST                default 0.0.0.0
 *   LUMBUNG_URL         the engine's base URL. Unset: local files under DATA_DIR/<account>/.
 *   LUMBUNG_TOKEN_<ID>  per account, else the Docker secret /run/secrets/lumbung-token-<id>
 *   DATA_DIR            default /data, only used without LUMBUNG_URL
 */
import { existsSync } from "node:fs";
import { serve } from "@hono/node-server";
import { loadRegistry } from "../shared/accounts.ts";
import { dbConfigFor, openDb } from "../shared/db.ts";
import { objectStoreFor } from "../shared/objects.ts";
import { accessFromEnv } from "./access.ts";
import { createApp, type AccountCtx } from "./app.ts";
import { readerFromEnv } from "../mcp/reader.ts";
import { fileTokens } from "./tokens.ts";

const env = process.env;
const registry = loadRegistry(env);
const accounts: AccountCtx[] = [];
for (const account of registry.accounts) {
  const db = await openDb(dbConfigFor(env, account), account);
  accounts.push({ account, db, objects: objectStoreFor(env, account) });
}
const tokenFile = env.WA_HUB_TOKENS || "/run/secrets/wa-hub-tokens";
const access = accessFromEnv(env);
const app = createApp({
  accounts,
  tokens: fileTokens(tokenFile),
  access,
  devIdentity: access ? null : env.WA_HUB_DEV_IDENTITY || null,
  reader: readerFromEnv(env),
});
const port = Number(env.PORT) || 3000;
const hostname = env.HOST ?? "0.0.0.0";

const server = serve({ fetch: app.fetch, port, hostname }, (info) => {
  console.log(`[app] listening on ${info.address}:${info.port}`);
  for (const a of accounts) console.log(`[app] ${a.account.id}: database ${a.db.label}; media ${a.objects?.label}`);
  console.log(`[app] tokens: ${existsSync(tokenFile) ? tokenFile : "none"}; access: ${access ? "on" : env.WA_HUB_DEV_IDENTITY ? "dev identity" : "off"}`);
});

function shutdown() {
  server.close(() => {
    for (const a of accounts) a.db.close();
    process.exit(0);
  });
  setTimeout(() => process.exit(0), 5_000).unref();
}
process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);
