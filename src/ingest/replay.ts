/**
 * Rebuilds an inbox from raw_events: after a normalizer fix, or to check that a
 * restored snapshot still replays.
 *
 *   ACCOUNT_ID=<id> node src/ingest/replay.ts <source> <target>
 *
 * Each side is a file path, or `lumbung:<branch>` on the account's own database at
 * LUMBUNG_URL (token from LUMBUNG_TOKEN_<ID> or the Docker secret). Replay into a
 * fresh branch, never into one the ingest process writes. Both sides belong to the
 * one account named by ACCOUNT_ID (ADR 0002).
 *
 * The target gets every raw event again, in order, with its original received_at.
 * Triage state (done, snoozed, notes) is people's work and isn't in raw_events, so a
 * rebuilt inbox starts with every chat open.
 */
import { pathToFileURL } from "node:url";
import { fromJson } from "../shared/bufferJson.ts";
import { loadRegistry, type Account } from "../shared/accounts.ts";
import { dbConfigFor, openDb, type Db, type DbConfig } from "../shared/db.ts";
import { HANDLED_EVENTS, Store, type EventKind } from "./store.ts";

export async function replayAll(source: Db, target: Db): Promise<number> {
  const store = new Store(target);
  let n = 0;
  let after = 0;
  // One row per request: a history payload can be megabytes, and Lumbung caps
  // what one request returns.
  for (;;) {
    const row = await source.get<{ id: number; kind: string; received_at: number; payload: string }>(
      "SELECT id, kind, received_at, payload FROM raw_events WHERE id > ? ORDER BY id LIMIT 1",
      [after],
    );
    if (!row) break;
    after = row.id;
    if (!HANDLED_EVENTS.includes(row.kind as EventKind)) continue;
    await store.ingest(row.kind as EventKind, fromJson(row.payload), row.received_at);
    n++;
  }
  return n;
}

function configOf(spec: string, account: Account): DbConfig | string {
  const m = /^lumbung:(.+)$/.exec(spec);
  if (!m) return spec;
  if (!process.env.LUMBUNG_URL) throw new Error(`${spec} needs LUMBUNG_URL`);
  return dbConfigFor(process.env, account, { branch: m[1] });
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const [from, to] = process.argv.slice(2);
  if (!from || !to || from === to) {
    console.error("usage: ACCOUNT_ID=<id> node src/ingest/replay.ts <source> <target>  (file paths or lumbung:<branch>, two different ones)");
    process.exit(1);
  }
  if (to === "lumbung:main") {
    console.error("refusing to replay into main, where the ingest process writes: use a fresh branch");
    process.exit(1);
  }
  const account = loadRegistry(process.env).require(process.env.ACCOUNT_ID);
  const source = await openDb(configOf(from, account), account);
  const target = await openDb(configOf(to, account), account);
  const n = await replayAll(source, target);
  console.log(`replayed ${n} events from ${source.label} into ${target.label}`);
  source.close();
  target.close();
}
