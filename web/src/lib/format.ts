import type { Chat, Preview } from "./types.ts";

// Every time on screen is in the account's zone (policy.timezone), never the browser's.

const ZONES: Record<string, string> = {
  "Asia/Jakarta": "WIB",
  "Asia/Pontianak": "WIB",
  "Asia/Makassar": "WITA",
  "Asia/Jayapura": "WIT",
};

const cache = new Map<string, Intl.DateTimeFormat>();
function fmt(tz: string, opts: Intl.DateTimeFormatOptions, locale = "id-ID"): Intl.DateTimeFormat {
  const key = `${locale}|${tz}|${JSON.stringify(opts)}`;
  let f = cache.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat(locale, { ...opts, timeZone: tz });
    cache.set(key, f);
  }
  return f;
}

export function zoneLabel(tz: string): string {
  if (ZONES[tz]) return ZONES[tz];
  const part = fmt(tz, { timeZoneName: "short" }, "en-US")
    .formatToParts(new Date())
    .find((p) => p.type === "timeZoneName");
  return part?.value ?? tz;
}

/** Milliseconds to add to a UTC moment to get the wall clock in `tz`. */
export function offsetMs(tz: string, t: number): number {
  const parts: Record<string, number> = {};
  for (const p of fmt(tz, { hourCycle: "h23", year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric" }, "en-US").formatToParts(new Date(t))) {
    if (p.type !== "literal") parts[p.type] = Number(p.value);
  }
  const wall = Date.UTC(parts.year!, parts.month! - 1, parts.day!, parts.hour!, parts.minute!, parts.second!);
  return wall - Math.floor(t / 1000) * 1000;
}

const DAY = 86_400_000;
const dayNo = (t: number, tz: string) => Math.floor((t + offsetMs(tz, t)) / DAY);

export const time = (t: number, tz: string) => fmt(tz, { hour: "2-digit", minute: "2-digit" }).format(t);

/** "14.05" today, "13 Nov 14.05" before. */
export function stamp(t: number, now: number, tz: string): string {
  if (dayNo(t, tz) === dayNo(now, tz)) return time(t, tz);
  const sameYear = fmt(tz, { year: "numeric" }).format(t) === fmt(tz, { year: "numeric" }).format(now);
  return fmt(tz, { day: "numeric", month: "short", ...(sameYear ? {} : { year: "numeric" }), hour: "2-digit", minute: "2-digit" }).format(t);
}

/** A chat row's time, as WhatsApp's list: "14.05", "Kemarin", "Kamis", then "13/11/26". */
export function listTime(t: number, now: number, tz: string): string {
  const diff = dayNo(now, tz) - dayNo(t, tz);
  if (diff <= 0) return time(t, tz);
  if (diff === 1) return "Kemarin";
  if (diff < 7) return fmt(tz, { weekday: "long" }).format(t);
  return fmt(tz, { day: "2-digit", month: "2-digit", year: "2-digit" }).format(t);
}

export function dayLabel(t: number, now: number, tz: string): string {
  const diff = dayNo(now, tz) - dayNo(t, tz);
  if (diff === 0) return "Hari ini";
  if (diff === 1) return "Kemarin";
  return fmt(tz, { weekday: "long", day: "numeric", month: "short", year: "numeric" }).format(t);
}

export const dayOf = (t: number, tz: string) => dayNo(t, tz);

/** "3 j 12 m": how long a chat has waited. */
export function waitingFor(since: number, now: number): string {
  const mins = Math.max(0, Math.floor((now - since) / 60_000));
  if (mins < 1) return "baru saja";
  if (mins < 60) return `${mins} m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours} j ${mins % 60} m`;
  return `${Math.floor(hours / 24)} h ${hours % 24} j`;
}

export const LATE_MS = 2 * 3_600_000;

export function duration(ms: number | null): string {
  if (ms == null) return "–";
  const mins = Math.round(ms / 60_000);
  if (mins < 60) return `${mins} mnt`;
  const h = Math.floor(mins / 60);
  return mins % 60 ? `${h} j ${mins % 60} mnt` : `${h} j`;
}

const nf = new Intl.NumberFormat("id-ID");
const cf = new Intl.NumberFormat("id-ID", { notation: "compact", maximumFractionDigits: 1 });
export const num = (n: number) => nf.format(n);
export const compact = (n: number) => (n < 10_000 ? nf.format(n) : cf.format(n));

export function bytes(n: number | null): string {
  if (!n) return "";
  if (n < 1024 * 1024) return `${Math.max(1, Math.round(n / 1024))} KB`;
  if (n < 1024 ** 3) return `${(n / 1024 / 1024).toLocaleString("id-ID", { maximumFractionDigits: 1 })} MB`;
  return `${(n / 1024 ** 3).toLocaleString("id-ID", { maximumFractionDigits: 1 })} GB`;
}

export const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, "0")}`;

/** "+62 812-3456-7890" from "6281234567890". */
export function waNumber(digits: string | null | undefined): string | null {
  if (!digits) return null;
  if (!digits.startsWith("62") || digits.length < 9) return `+${digits}`;
  const rest = digits.slice(2);
  return `+62 ${[rest.slice(0, 3), rest.slice(3, 7), rest.slice(7)].filter(Boolean).join("-")}`;
}

export function chatName(c: Pick<Chat, "kind" | "title" | "savedName" | "profileName" | "waId">): string {
  if (c.kind === "group") return c.title?.trim() || "Grup tanpa nama";
  return c.savedName?.trim() || c.profileName?.trim() || waNumber(c.waId) || c.title?.trim() || "Nomor belum diketahui";
}

export function initials(name: string): string {
  const words = name.replace(/\(.*?\)/g, " ").replace(/[^\p{L}\p{N}\s]/gu, " ").trim().split(/\s+/).filter((w) => /^\p{L}/u.test(w));
  if (words.length === 0) return "";
  const first = [...words[0]!][0] ?? "";
  const last = words.length > 1 ? ([...words.at(-1)!][0] ?? "") : "";
  return (first + last).toUpperCase();
}

const TYPE_LABEL: Record<string, string> = {
  image: "Foto",
  video: "Video",
  audio: "Audio",
  document: "Dokumen",
  sticker: "Stiker",
  location: "Lokasi",
  contacts: "Kontak",
  poll: "Polling",
  interactive: "Pesan tombol",
  system: "Info",
  unsupported: "Pesan tidak didukung",
};

export function typeLabel(type: string, voiceNote = false): string {
  if (type === "audio" && voiceNote) return "Pesan suara";
  return TYPE_LABEL[type] ?? "Pesan";
}

export function previewBody(p: Preview | null): string {
  if (!p) return "";
  if (p.revoked && !p.body) return "Pesan ditarik";
  const body = p.body?.replace(/\s+/g, " ").trim();
  if (p.type === "text") return body ?? "";
  if (p.type === "system") return body || "Info";
  return body ? `${typeLabel(p.type, p.voiceNote)}: ${body}` : typeLabel(p.type, p.voiceNote);
}

/** The API marks search hits with \u0002 and \u0003 instead of markup. */
export function snippetParts(snippet: string): Array<{ text: string; hit: boolean }> {
  const out: Array<{ text: string; hit: boolean }> = [];
  let hit = false;
  let buf = "";
  for (const ch of snippet) {
    if (ch === "\u0002" || ch === "\u0003") {
      if (buf) out.push({ text: buf, hit });
      buf = "";
      hit = ch === "\u0002";
      continue;
    }
    buf += ch;
  }
  if (buf) out.push({ text: buf, hit });
  return out;
}

/** Local midnight in `tz` of the day `t` falls on. */
function midnight(t: number, tz: string): number {
  const off = offsetMs(tz, t);
  return Math.floor((t + off) / DAY) * DAY - off;
}

export function snoozePresets(now: number, tz: string): Array<{ id: string; label: string; until: number }> {
  const today = midnight(now, tz);
  const weekday = new Date(today + offsetMs(tz, now)).getUTCDay();
  const toMonday = (8 - weekday) % 7 || 7;
  return [
    { id: "hour", label: "1 jam", until: now + 3_600_000 },
    { id: "tomorrow", label: "Besok pagi", until: today + DAY + 8 * 3_600_000 },
    { id: "monday", label: "Senin pagi", until: today + toMonday * DAY + 8 * 3_600_000 },
  ];
}

/** "2026-11-14T08:00" in `tz`, for a datetime-local input. */
export function toLocalInput(ms: number, tz: string): string {
  return new Date(ms + offsetMs(tz, ms)).toISOString().slice(0, 16);
}

export function fromLocalInput(v: string, tz: string): number | null {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(v)) return null;
  const wall = Date.parse(`${v}:00Z`);
  return wall - offsetMs(tz, wall - offsetMs(tz, wall));
}

export function waMe(waId: string | null): string | null {
  return waId && /^\d{8,15}$/.test(waId) ? `https://wa.me/${waId}` : null;
}

export function isSnoozed(chat: Pick<Chat, "state" | "snoozedUntil">, now: number) {
  return chat.state === "snoozed" && chat.snoozedUntil != null && chat.snoozedUntil > now;
}
