/**
 * The account registry (ADR 0002, 0003, 0005): which WhatsApp accounts wa-hub holds,
 * where each one's data lives, and how each one behaves. Loaded from `accounts.json`
 * (or WA_HUB_ACCOUNTS), so adding an account is config, not code.
 *
 *   { "accounts": [
 *       { "id": "vorneo", "label": "Vorneo", "database": "vorneo-wa", "bucket": "vorneo-wa" },
 *       { "id": "personal", "label": "Personal", "policy": { "media": "on-demand" } }
 *   ] }
 *
 * Anything left out takes the defaults below, which copy what vorneo's wa-inbox did.
 */
import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";

export type MediaPolicy = "all" | "on-demand" | "none";

export type Policy = {
  /** IANA zone for days, business hours and quiet hours. */
  timezone: string;
  /** Hours (0 to 24) that count toward response time in the stats. */
  businessHours: { open: number; close: number };
  /** Hours (0 to 23) the pace sends nothing: from `from` o'clock to `until` o'clock. */
  quietHours: { from: number; until: number };
  /** `all` downloads at once, `on-demand` when first read, `none` never. */
  media: MediaPolicy;
  /** false drops group chats at ingest. */
  groups: boolean;
  /** Language for audio transcripts (`id`, `en`), or null for none. */
  transcription: string | null;
};

export type Account = {
  /** Lowercase letters, digits and dashes: it goes into object keys and URLs. */
  id: string;
  label: string;
  /** The Lumbung database, default `wa-<id>`. */
  database: string;
  /** The Lumbung bucket, default `wa-<id>`. */
  bucket: string;
  policy: Policy;
};

export const DEFAULT_POLICY: Policy = {
  timezone: "Asia/Makassar",
  businessHours: { open: 8, close: 21 },
  quietHours: { from: 23, until: 6 },
  media: "all",
  groups: true,
  transcription: null,
};

export const ACCOUNT_ID_RE = /^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$/;
const LUMBUNG_NAME_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;

export class Registry {
  readonly accounts: readonly Account[];
  private readonly byId: Map<string, Account>;

  constructor(accounts: Account[]) {
    if (accounts.length === 0) throw new Error("accounts: at least one account is needed");
    this.byId = new Map();
    const databases = new Set<string>();
    const buckets = new Set<string>();
    for (const a of accounts) {
      if (this.byId.has(a.id)) throw new Error(`accounts: duplicate id ${a.id}`);
      // ADR 0002: one database and one bucket per account, never shared.
      if (databases.has(a.database)) throw new Error(`accounts: database ${a.database} is used twice`);
      if (buckets.has(a.bucket)) throw new Error(`accounts: bucket ${a.bucket} is used twice`);
      this.byId.set(a.id, a);
      databases.add(a.database);
      buckets.add(a.bucket);
    }
    this.accounts = accounts;
  }

  get(id: string): Account | undefined {
    return this.byId.get(id);
  }

  /** The account or a thrown error, for the processes that start on one. */
  require(id: string | undefined): Account {
    const a = id ? this.byId.get(id) : undefined;
    if (!a) throw new Error(`unknown account ${JSON.stringify(id ?? null)}; known: ${[...this.byId.keys()].join(", ")}`);
    return a;
  }

  ids(): string[] {
    return [...this.byId.keys()];
  }
}

function hour(v: unknown, field: string, max: number): number {
  const n = Number(v);
  if (!Number.isInteger(n) || n < 0 || n > max) throw new Error(`${field} must be a whole hour from 0 to ${max}`);
  return n;
}

function validZone(tz: string): boolean {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: tz });
    return true;
  } catch {
    return false;
  }
}

/** One account from its JSON shape, defaults filled in, every field checked. */
export function parseAccount(raw: unknown): Account {
  const r = (raw ?? {}) as Record<string, any>;
  const id = String(r.id ?? "");
  if (!ACCOUNT_ID_RE.test(id)) throw new Error(`account id ${JSON.stringify(id)}: use lowercase letters, digits and dashes`);
  const at = `account ${id}`;
  const database = String(r.database ?? `wa-${id}`);
  const bucket = String(r.bucket ?? `wa-${id}`);
  if (!LUMBUNG_NAME_RE.test(database)) throw new Error(`${at}: bad database name ${database}`);
  if (!LUMBUNG_NAME_RE.test(bucket)) throw new Error(`${at}: bad bucket name ${bucket}`);
  const p = (r.policy ?? {}) as Record<string, any>;
  const timezone = String(p.timezone ?? DEFAULT_POLICY.timezone);
  if (!validZone(timezone)) throw new Error(`${at}: unknown timezone ${timezone}`);
  const bh = p.businessHours ?? DEFAULT_POLICY.businessHours;
  const qh = p.quietHours ?? DEFAULT_POLICY.quietHours;
  const businessHours = { open: hour(bh.open, `${at}: businessHours.open`, 24), close: hour(bh.close, `${at}: businessHours.close`, 24) };
  if (businessHours.close <= businessHours.open) throw new Error(`${at}: businessHours.close must be after open`);
  const quietHours = { from: hour(qh.from, `${at}: quietHours.from`, 23), until: hour(qh.until, `${at}: quietHours.until`, 23) };
  const media = (p.media ?? DEFAULT_POLICY.media) as MediaPolicy;
  if (!["all", "on-demand", "none"].includes(media)) throw new Error(`${at}: media must be all, on-demand or none`);
  const groups = p.groups ?? DEFAULT_POLICY.groups;
  if (typeof groups !== "boolean") throw new Error(`${at}: groups must be true or false`);
  const transcription = p.transcription ?? DEFAULT_POLICY.transcription;
  if (transcription !== null && !/^[a-z]{2,3}$/.test(String(transcription))) throw new Error(`${at}: transcription must be a language code or null`);
  return {
    id,
    label: String(r.label ?? id),
    database,
    bucket,
    policy: { timezone, businessHours, quietHours, media, groups, transcription },
  };
}

export function parseRegistry(json: unknown): Registry {
  const list = (json as { accounts?: unknown })?.accounts;
  if (!Array.isArray(list)) throw new Error('accounts: expected { "accounts": [...] }');
  return new Registry(list.map(parseAccount));
}

/** WA_HUB_ACCOUNTS, else ./accounts.json. A missing file is an error: no account is assumed. */
export function loadRegistry(env: NodeJS.ProcessEnv, cwd = process.cwd()): Registry {
  const path = resolve(cwd, env.WA_HUB_ACCOUNTS || "accounts.json");
  if (!existsSync(path)) throw new Error(`accounts: ${path} not found (set WA_HUB_ACCOUNTS)`);
  return parseRegistry(JSON.parse(readFileSync(path, "utf8")));
}

/** One account with every default, for tests and the demo. */
export function accountOf(id: string, overrides: Partial<Omit<Account, "policy">> & { policy?: Partial<Policy> } = {}): Account {
  return parseAccount({ id, ...overrides, policy: { ...overrides.policy } });
}
