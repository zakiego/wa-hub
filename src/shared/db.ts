import { AsyncLocalStorage } from "node:async_hooks";
import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { createClient, type Client, type InValue, type ResultSet, type Transaction } from "@libsql/client";
import type { Account } from "./accounts.ts";
import { MIGRATIONS } from "./schema.ts";

export type Row = Record<string, unknown>;
export type Arg = InValue | undefined | null;

/** The statements every caller needs, the same over the client and a transaction. */
export type Sql = {
  get<T = Row>(sql: string, args?: Arg[]): Promise<T | undefined>;
  all<T = Row>(sql: string, args?: Arg[]): Promise<T[]>;
  run(sql: string, args?: Arg[]): Promise<{ changes: number; lastId: number | null }>;
};

export type Db = Sql & {
  readonly client: Client;
  /** The one account this database holds (ADR 0002). */
  readonly account: string;
  /** Where it points, for logs: the Lumbung database and branch, or the file. */
  readonly label: string;
  readonly remote: boolean;
  close(): void;
};

export type DbConfig = {
  url: string;
  authToken?: string;
  label: string;
  remote: boolean;
  /** Requests a second this process may send to Lumbung (see Pace). */
  maxRps?: number;
};

/** A secret: the env var when set (dev), else the Docker secret compose mounts
 *  at /run/secrets/<file> (the mini, where no secret sits in an env file). */
export function secret(env: NodeJS.ProcessEnv, name: string, file: string): string | null {
  const v = env[name]?.trim();
  if (v) return v;
  const path = `/run/secrets/${file}`;
  if (existsSync(path)) return readFileSync(path, "utf8").trim() || null;
  return null;
}

/** The env var for an account's Lumbung token: LUMBUNG_TOKEN_PERSONAL for `personal`. */
export function tokenEnvName(account: string): string {
  return `LUMBUNG_TOKEN_${account.toUpperCase().replace(/-/g, "_")}`;
}

/**
 * An account's Lumbung token (ADR 0002: one token per account): LUMBUNG_TOKEN_<ID>,
 * else the Docker secret lumbung-token-<id>, else LUMBUNG_TOKEN for dev.
 */
export function lumbungToken(env: NodeJS.ProcessEnv, account: string): string | null {
  return secret(env, tokenEnvName(account), `lumbung-token-${account}`) ?? secret(env, "LUMBUNG_TOKEN", "lumbung-token");
}

/**
 * The account's Lumbung database when LUMBUNG_URL is set, a local file under
 * DATA_DIR/<account>/ otherwise (dev and tests). `branch` exists for replay and the
 * live store tests, which must never touch main.
 */
export function dbConfigFor(env: NodeJS.ProcessEnv, account: Account, opts: { branch?: string } = {}): DbConfig {
  if (env.LUMBUNG_URL) {
    const branch = opts.branch ?? "main";
    return {
      // The trailing slash matters: the client resolves its paths against it, and
      // without it the branch is dropped.
      url: `${env.LUMBUNG_URL.replace(/\/+$/, "")}/libsql/${encodeURIComponent(account.database)}/${encodeURIComponent(branch)}/`,
      authToken: lumbungToken(env, account.id) ?? undefined,
      label: `lumbung ${account.database}/${branch}`,
      remote: true,
      maxRps: Number(env.LUMBUNG_MAX_RPS) || 20,
    };
  }
  return fileConfig(`${env.DATA_DIR ?? "/data"}/${account.id}/inbox.db`);
}

export function fileConfig(path: string): DbConfig {
  const abs = resolve(path);
  return { url: `file:${abs}`, label: abs, remote: false };
}

/**
 * One lock per Db. Everything this process does to the database queues on it: a
 * transaction for its whole life, a single statement for its round trip. Two
 * interleaved transactions from one process would otherwise wait on each other
 * (Lumbung has one writer per branch, and a second local connection gets
 * SQLITE_BUSY). Statements issued from inside a transaction's async context run
 * on that transaction instead of queueing behind it, so a nested call can't
 * deadlock.
 */
class Lock {
  private tail: Promise<unknown> = Promise.resolve();
  run<T>(fn: () => Promise<T>): Promise<T> {
    const out = this.tail.then(fn, fn);
    this.tail = out.then(
      () => undefined,
      () => undefined,
    );
    return out;
  }
}

/**
 * Lumbung rate limits each token (LUMBUNG_RATE_LIMIT, 50 requests a second by
 * default, burst 100), and every statement here is one request. Each process
 * paces itself below that, so a history sync slows down instead of failing.
 * ingest and wa-api share one token, so each takes part of the budget
 * (LUMBUNG_MAX_RPS, default 20). File mode doesn't pace.
 */
class Pace {
  private next = 0;
  private readonly gapMs: number;
  constructor(gapMs: number) {
    this.gapMs = gapMs;
  }
  async wait(): Promise<void> {
    const now = Date.now();
    const at = Math.max(now, this.next);
    this.next = at + this.gapMs;
    if (at > now) await new Promise((r) => setTimeout(r, at - now));
  }
}

/** Errors that mean "not now": Lumbung refused before running anything. */
function retryable(err: unknown): boolean {
  const code = (err as { code?: string })?.code;
  return code === "rate_limited" || code === "busy";
}

const RETRIES = 5;
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** Runs fn again after a rate limit or a busy writer, backing off 1, 2, 4, 8 s. */
async function withRetry<T>(fn: () => Promise<T>): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    try {
      return await fn();
    } catch (err) {
      if (!retryable(err) || attempt >= RETRIES - 1) throw err;
      await sleep(1000 * 2 ** attempt);
    }
  }
}

type Scope = { db: Db; q: Sql };
const scope = new AsyncLocalStorage<Scope>();
const locks = new WeakMap<Db, Lock>();
const paces = new WeakMap<Db, Pace>();

/**
 * JS numbers go over Lumbung's HTTP protocol as floats, and SQLite wants integers
 * for LIMIT, OFFSET and rowid comparisons, so whole numbers are sent as integers.
 */
function arg(v: Arg): InValue {
  if (v === undefined || v === null) return null;
  if (typeof v === "number" && Number.isSafeInteger(v)) return BigInt(v);
  return v;
}

function rows(rs: ResultSet): Row[] {
  return rs.rows.map((r) => {
    const o: Row = {};
    rs.columns.forEach((c, i) => {
      o[c] = r[i];
    });
    return o;
  });
}

function sqlOver(exec: (sql: string, args: InValue[]) => Promise<ResultSet>): Sql {
  return {
    async get<T>(sql: string, args: Arg[] = []) {
      return rows(await exec(sql, args.map(arg)))[0] as T | undefined;
    },
    async all<T>(sql: string, args: Arg[] = []) {
      return rows(await exec(sql, args.map(arg))) as T[];
    },
    async run(sql: string, args: Arg[] = []) {
      const rs = await exec(sql, args.map(arg));
      return { changes: rs.rowsAffected, lastId: rs.lastInsertRowid == null ? null : Number(rs.lastInsertRowid) };
    },
  };
}

function overTransaction(t: Transaction, pace: Pace | undefined): Sql {
  return sqlOver(async (sql, args) => {
    await pace?.wait();
    return t.execute({ sql, args });
  });
}

/** Opens one account's database and brings its schema up to date. */
export async function openDb(cfg: DbConfig | string, account: Pick<Account, "id" | "label">): Promise<Db> {
  const c = typeof cfg === "string" ? fileConfig(cfg) : cfg;
  if (!c.remote) mkdirSync(dirname(c.url.slice("file:".length)), { recursive: true });
  const client = createClient({
    url: c.url,
    authToken: c.authToken,
    // File mode only: the ingest and api processes share one file in dev, and a
    // busy timeout makes the second writer wait instead of failing. The client
    // applies it to every connection it opens, including a transaction's.
    timeout: c.remote ? undefined : 5_000,
  });
  const lock = new Lock();
  const pace = c.remote ? new Pace(1000 / (c.maxRps ?? 20)) : undefined;
  const direct = sqlOver((sql, args) =>
    withRetry(async () => {
      await pace?.wait();
      return client.execute({ sql, args });
    }),
  );
  const queued = (pick: (q: Sql) => Promise<unknown>) => {
    const s = scope.getStore();
    if (s && s.db === db) return pick(s.q);
    return lock.run(() => pick(direct));
  };
  const db: Db = {
    client,
    account: account.id,
    label: c.label,
    remote: c.remote,
    get: (sql, args) => queued((q) => q.get(sql, args)) as never,
    all: (sql, args) => queued((q) => q.all(sql, args)) as never,
    run: (sql, args) => queued((q) => q.run(sql, args)) as never,
    close: () => client.close(),
  };
  locks.set(db, lock);
  if (pace) paces.set(db, pace);
  // Persistent in the file, so once is enough: readers never block the writer.
  if (!c.remote) await db.run("PRAGMA journal_mode = WAL");
  await migrate(db, account.label);
  return db;
}

/**
 * Runs fn in one write transaction through the client's own transaction API:
 * Lumbung refuses BEGIN and COMMIT as raw SQL outside it. A write transaction
 * takes Lumbung's single writer (or BEGIN IMMEDIATE on a file) at its first
 * statement and holds it until commit, so keep them short. Inside an open one, a
 * nested call joins it.
 */
export async function tx<T>(db: Db, fn: (q: Sql) => Promise<T>): Promise<T> {
  const outer = scope.getStore();
  if (outer && outer.db === db) return fn(outer.q);
  const lock = locks.get(db);
  if (!lock) throw new Error("tx() needs a Db from openDb()");
  const pace = paces.get(db);
  // A refused statement rolls the whole transaction back, so running fn again
  // from the start is always safe: nothing of the first attempt was kept.
  return lock.run(() =>
    withRetry(async () => {
      const t = await db.client.transaction("write");
      try {
        const q = overTransaction(t, pace);
        const out = await scope.run({ db, q }, () => fn(q));
        await pace?.wait();
        await t.commit();
        return out;
      } catch (err) {
        await t.rollback().catch(() => {});
        throw err;
      } finally {
        t.close();
      }
    }),
  );
}

/** Both processes call this on start. The version is read inside the write
 *  transaction, so whichever starts second sees the first one's work and skips it.
 *  A database newer than this code refuses to open, so a rollback can't write
 *  into a schema it doesn't know. */
export async function migrate(db: Db, label: string): Promise<void> {
  await tx(db, async (q) => {
    const row = await q.get<{ user_version: number }>("PRAGMA user_version");
    const v = Number(row?.user_version ?? 0);
    if (v > MIGRATIONS.length) {
      throw new Error(`${db.label} is at schema ${v}, this code knows ${MIGRATIONS.length}. Deploy newer code.`);
    }
    for (let i = v; i < MIGRATIONS.length; i++) {
      for (const stmt of MIGRATIONS[i]!) await q.run(stmt);
    }
    if (v < MIGRATIONS.length) await q.run(`PRAGMA user_version = ${MIGRATIONS.length}`);
    await q.run("INSERT OR IGNORE INTO accounts (id, label) VALUES (?, ?)", [db.account, label]);
  });
}
