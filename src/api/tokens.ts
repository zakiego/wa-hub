/**
 * wa-hub's own bearer tokens (ADR 0004). A token reads a list of accounts, and may
 * also triage them (notes, state, external refs). Stored hashed in a JSON file, a
 * Docker secret on the mini, re-read when it changes, so minting and revoking need
 * no restart.
 *
 *   wah_<id>_<secret>     the token as clients send it
 *
 *   { "tokens": [{ "id": "k3x9...", "name": "vorneo-worker", "hash": "<sha256 hex of the whole token>",
 *                  "accounts": ["vorneo"], "scopes": ["read"], "createdAt": 1763400000000 }] }
 *
 * `accounts: ["*"]` reads every account, for Zaki's own agents.
 */
import { createHash, randomBytes, timingSafeEqual } from "node:crypto";
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";

export type Scope = "read" | "triage";

export type TokenRecord = {
  id: string;
  name: string;
  hash: string;
  accounts: string[];
  scopes: Scope[];
  createdAt: number;
};

/** Who a request is: a token or a person signed in through Access. */
export type Principal = {
  kind: "token" | "access";
  /** The token's name, or the person's email. */
  name: string;
  accounts: readonly string[] | "*";
  scopes: readonly Scope[];
};

export const TOKEN_RE = /^wah_([a-z0-9]{12})_([A-Za-z0-9_-]{32,})$/;

export function hashToken(token: string): string {
  return createHash("sha256").update(token).digest("hex");
}

export function canRead(p: Principal, account: string): boolean {
  return p.accounts === "*" || p.accounts.includes(account);
}

export function can(p: Principal, account: string, scope: Scope): boolean {
  return canRead(p, account) && p.scopes.includes(scope);
}

export type TokenSource = { verify(token: string): Principal | null; count(): number };

/** Tokens held in memory, for tests. */
export function memoryTokens(records: TokenRecord[]): TokenSource {
  return { verify: (t) => verifyAgainst(records, t), count: () => records.length };
}

/** Tokens from a file, re-read whenever its mtime or size changes. A missing file is no tokens. */
export function fileTokens(path: string): TokenSource {
  let seen = "";
  let records: TokenRecord[] = [];
  const load = () => {
    if (!existsSync(path)) {
      records = [];
      seen = "";
      return records;
    }
    const st = statSync(path);
    const stamp = `${st.mtimeMs}:${st.size}`;
    if (stamp !== seen) {
      records = parseTokens(readFileSync(path, "utf8"));
      seen = stamp;
    }
    return records;
  };
  return { verify: (t) => verifyAgainst(load(), t), count: () => load().length };
}

export function parseTokens(text: string): TokenRecord[] {
  if (!text.trim()) return [];
  const list = (JSON.parse(text) as { tokens?: TokenRecord[] }).tokens;
  if (!Array.isArray(list)) throw new Error('tokens: expected { "tokens": [...] }');
  return list;
}

function verifyAgainst(records: TokenRecord[], token: string): Principal | null {
  const m = TOKEN_RE.exec(token);
  if (!m) return null;
  const rec = records.find((r) => r.id === m[1]);
  if (!rec) return null;
  const got = Buffer.from(hashToken(token), "hex");
  const want = Buffer.from(rec.hash, "hex");
  if (got.length !== want.length || !timingSafeEqual(got, want)) return null;
  return {
    kind: "token",
    name: rec.name,
    accounts: rec.accounts.includes("*") ? "*" : rec.accounts,
    scopes: rec.scopes,
  };
}

/** A new token and its record. The token is shown once; only the hash is kept. */
export function mintToken(opts: { name: string; accounts: string[]; scopes: Scope[]; now?: number }): { token: string; record: TokenRecord } {
  const id = randomBytes(9).toString("base64url").toLowerCase().replace(/[^a-z0-9]/g, "").padEnd(12, "0").slice(0, 12);
  const token = `wah_${id}_${randomBytes(32).toString("base64url")}`;
  return {
    token,
    record: { id, name: opts.name, hash: hashToken(token), accounts: opts.accounts, scopes: opts.scopes, createdAt: opts.now ?? Date.now() },
  };
}

/** Writes the token file in place (same inode), so a bind-mounted Docker secret sees the change. */
export function writeTokens(path: string, records: TokenRecord[]) {
  writeFileSync(path, `${JSON.stringify({ tokens: records }, null, 2)}\n`, { mode: 0o600 });
}
