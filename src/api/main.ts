/**
 * The wa-api container.
 *
 * Env:
 *   ACCOUNT_ID        required: which account in accounts.json it serves
 *   WA_HUB_ACCOUNTS   the registry file, default ./accounts.json
 *   PORT              default 3000
 *   HOST              default 0.0.0.0
 *   WA_API_TOKEN      the bearer vorneo's Worker sends, else the Docker secret
 *                     /run/secrets/wa-api-token; neither answers 503
 *   LUMBUNG_URL       the engine's base URL. Unset: a local file (DATA_DIR/inbox.db)
 *                     and local media (DATA_DIR/media-store), for dev.
 *   LUMBUNG_DATABASE  default vorneo-wa, always its main branch
 *   LUMBUNG_BUCKET    default vorneo-wa
 *   LUMBUNG_TOKEN     else the Docker secret /run/secrets/lumbung-token
 *   DATA_DIR          default /data, only used without LUMBUNG_URL
 */
import { serve } from "@hono/node-server";
import { loadRegistry } from "../shared/accounts.ts";
import { dbConfigFor, openDb, secret } from "../shared/db.ts";
import { objectStoreFor } from "../shared/objects.ts";
import { createApp } from "./app.ts";

const account = loadRegistry(process.env).require(process.env.ACCOUNT_ID);
const db = await openDb(dbConfigFor(process.env, account), account);
const objects = objectStoreFor(process.env, account);
const app = createApp({ db, objects, policy: account.policy, token: secret(process.env, "WA_API_TOKEN", "wa-api-token") });
const port = Number(process.env.PORT) || 3000;
const hostname = process.env.HOST ?? "0.0.0.0";

const server = serve({ fetch: app.fetch, port, hostname }, (info) => {
  console.log(`[api] listening on ${info.address}:${info.port}; database: ${db.label}; media: ${objects.label}`);
});

function shutdown() {
  server.close(() => {
    db.close();
    process.exit(0);
  });
  setTimeout(() => process.exit(0), 5_000).unref();
}
process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);
