// Dev only (break-ui): answers /app/api JSON from worst-case or empty data, or a
// realistic account that the phone logged out ("parked"), instead of the server. Media URLs still hit the dev API, which has the seeded keys.
import type { DevData } from "../lib/api.ts";
import type { Account, AdvisorTurn, Chat, Connections, OutboxItem, PairRequest, PairState, ChatEvent, ExternalRef, Media, Message, Stats, Status, Thread } from "../lib/types.ts";

export type { DevData };

const NOW = Date.now();
const MIN = 60_000;
const DAY = 86_400_000;
const IMG = `media/vorneo/2026/11/${"a".repeat(64)}`;
const AUDIO = `media/vorneo/2026/11/${"b".repeat(64)}`;

const preview = (body: string | null, o: Partial<Chat["lastPreview"] & object> = {}) => ({
  type: "text",
  body,
  direction: "in" as const,
  revoked: false,
  voiceNote: false,
  senderName: null,
  senderJid: null,
  ...o,
});

function chat(id: number, o: Partial<Chat>): Chat {
  return {
    id,
    kind: "dm",
    jid: `62800000${id}@s.whatsapp.net`,
    waId: `6280000${String(id).padStart(6, "0")}`,
    lid: null,
    title: null,
    savedName: null,
    profileName: null,
    lastMessageAt: NOW - id * 7 * MIN,
    lastPreview: preview("Halo"),
    awaitingSince: NOW - id * 7 * MIN,
    needsReply: true,
    unansweredCount: 1,
    state: "open",
    stateAt: null,
    snoozedUntil: null,
    avatarKey: null,
    ...o,
  };
}

const WORST_CHATS: Chat[] = [
  chat(1, { savedName: "Hj. Siti Nurhaliza binti Haji Abdurrahman Al-Banjari (Kayutangi, kavling 7)", unansweredCount: 1284, awaitingSince: NOW - 41 * DAY, lastPreview: preview("Assalamualaikum ".repeat(30)) }),
  chat(2, { savedName: "J", unansweredCount: 1, awaitingSince: NOW - 2 * MIN, lastPreview: preview(null, { type: "audio", voiceNote: true }) }),
  chat(3, { savedName: "Đặng Thị Ngọc Hân", lastPreview: preview("https://www.example.com/listing/banjarbaru/rumah-type-45-dekat-bandara-syamsudin-noor?ref=whatsapp&utm_source=broadcast") }),
  chat(4, { savedName: null, profileName: null, waId: null, lid: "190000000000777", unansweredCount: 99, lastPreview: preview("?") }),
  chat(5, { kind: "group", jid: "120363@g.us", waId: null, title: "Grup Info Properti Banjarbaru, Martapura, Banjarmasin & Sekitarnya (resmi, tanpa spam)", needsReply: false, unansweredCount: 0, lastPreview: preview("Ada yang jual tanah?", { senderName: "Muhammad Rizky Ananda Pratama Syahputra" }) }),
  chat(6, { savedName: "🦊 Fox Properti", state: "snoozed", snoozedUntil: NOW + 3 * DAY, lastPreview: preview("Oke", { direction: "out" }) }),
  chat(7, { savedName: "王秀英", unansweredCount: 12, lastPreview: preview("你好，我想了解一下马辰的商业用地，价格大概多少？", { type: "text" }) }),
  chat(8, { savedName: "<b>Pak Budi</b> &amp; **Bu Ani**", lastPreview: preview("<script>alert(1)</script>", { revoked: true }) }),
  chat(9, { savedName: "Benachrichtigungseinstellungenverwaltungsabteilung", lastPreview: preview(null, { type: "document" }), unansweredCount: 3 }),
];

const media = (o: Partial<Media>): Media => ({
  id: 1,
  kind: "image",
  mime: "image/png",
  bytes: 48_213,
  filename: null,
  seconds: null,
  width: 1280,
  height: 720,
  voiceNote: false,
  status: "stored",
  objectKey: IMG,
  ...o,
});

function msg(id: number, o: Partial<Message>): Message {
  return {
    id,
    waMessageId: `W${id}`,
    direction: "in",
    origin: "live",
    senderJid: null,
    senderName: null,
    type: "text",
    body: "Halo",
    originalBody: null,
    editedAt: null,
    revokedAt: null,
    sentAt: NOW - (100 - id) * 9 * MIN,
    quoted: null,
    media: null,
    reactions: [],
    ...o,
  };
}

const WORST_MESSAGES: Message[] = [
  msg(1, { type: "system", body: "Muhammad Rizky Ananda Pratama Syahputra mengganti nomor teleponnya ke nomor baru. Ketuk untuk mengirim pesan atau menambahkan nomor baru." }),
  msg(2, { body: `${"Tolong kirimkan semua detail sertifikat, IMB, PBB lima tahun terakhir, ".repeat(10)}terima kasih.` }),
  msg(3, { body: "https://www.example.com/sangat/panjang/sekali/tanpa/spasi/sama/sekali/".repeat(3) + "akhir" }),
  msg(4, { direction: "out", body: "Baik", quoted: { waMessageId: "W2", body: "Tolong kirimkan semua detail sertifikat, IMB, PBB lima tahun terakhir, ".repeat(6), type: "text", direction: "in" } }),
  msg(5, { type: "image", body: null, media: media({ id: 11, width: 400, height: 2400 }) }),
  msg(6, { type: "image", body: "Foto dapur dan halaman belakang, lihat retak di dinding sebelah kiri dekat jendela", media: media({ id: 12 }) }),
  msg(7, { type: "image", body: null, media: media({ id: 13, status: "deferred", objectKey: null, bytes: 4_812_331 }) }),
  msg(8, { type: "audio", body: null, media: media({ id: 14, kind: "audio", voiceNote: true, seconds: 3725, objectKey: AUDIO }) }),
  msg(9, { type: "document", body: null, media: media({ id: 15, kind: "document", mime: "application/pdf", bytes: 52_428_800, filename: "SHM No. 1234 Kel. Guntung Manggis — FINAL (revisi notaris) v12 [sudah legalisir].pdf", objectKey: IMG }) }),
  msg(10, { type: "video", body: null, media: media({ id: 16, kind: "video", status: "expired", objectKey: null }) }),
  msg(11, { type: "image", body: null, media: media({ id: 17, status: "pending", objectKey: null }) }),
  msg(12, { type: "sticker", body: null, media: media({ id: 18, kind: "sticker", status: "placeholder", objectKey: null }) }),
  msg(13, { direction: "out", body: "Rp 450 jt, Bu. Sudah termasuk pagar dan kanopi", originalBody: "Rp 405 jt", editedAt: NOW - 300 * MIN, reactions: ["🙏", "👍", "❤️", "😂", "😮", "😢", "🔥", "👏🏽"].map((emoji, i) => ({ emoji, fromMe: i === 0, senderName: i ? `Anggota ${i}` : null })) }),
  msg(14, { body: null, revokedAt: NOW - 200 * MIN }),
  msg(15, { body: "Nomor rekening saya 1234 5678 9012", revokedAt: NOW - 100 * MIN, editedAt: NOW - 120 * MIN, originalBody: "Nomor rekening" }),
  msg(16, { type: "location", body: "Jl. Ahmad Yani Km 36,5 Gg. Keluarga No. 12 RT 004 RW 002, Kel. Komet, Kec. Banjarbaru Utara, Kota Banjarbaru, Kalimantan Selatan 70714" }),
  msg(17, { type: "poll", body: null }),
  msg(18, { body: "<script>alert(1)</script> &amp; **tebal**" }),
  msg(19, { body: "1\n2\n3\n\n\n\n4" }),
];

const LONG_ACTOR = "bartholomew.fitzgerald@northwind-industries-holdings.example.com";
const WORST_EVENTS: ChatEvent[] = [
  { id: 1, kind: "note", body: `${"Survei Sabtu jam 9, bawa kunci cadangan dan sertifikat asli. ".repeat(8)}`, actor: LONG_ACTOR, createdAt: NOW - 3 * DAY },
  { id: 2, kind: "state", body: JSON.stringify({ from: "open", to: "snoozed", until: NOW + DAY }), actor: "a@b.test", createdAt: NOW - 2 * DAY },
  { id: 3, kind: "state", body: "{not json", actor: "dev@local", createdAt: NOW - DAY },
  { id: 4, kind: "note", body: "https://drive.example.com/folders/1a2b3c4d5e6f7g8h9i0jklmnopqrstuvwxyz/foto-rumah", actor: "J", createdAt: NOW },
];
const WORST_REFS: ExternalRef[] = [
  { id: 1, system: "vorneo", ref: "D-1024", url: "https://vorneo.example/admin/properti/1024", actor: "dev@local", createdAt: NOW },
  { id: 2, system: "crm-enterprise-onboarding", ref: "OPP-2026-000000123456-banjarbaru-guntung-manggis", url: null, actor: LONG_ACTOR, createdAt: NOW },
  { id: 3, system: "x", ref: "1", url: "https://example.com/" + "a/".repeat(80), actor: "J", createdAt: NOW },
];

// "fresh": a wa-hub with no number, until the add flow makes one; its socket is ready to link 3 s later.
let devAdded: Account[] = [];
let devAddedAt = 0;

function accounts(mode: DevData): { accounts: Account[]; now: number } {
  if (mode === "fresh") return { accounts: devAdded, now: Date.now() };
  const base: Account = {
    id: "vorneo",
    label: "Vorneo",
    policy: { timezone: "Asia/Makassar", media: "all", groups: true, send: true, advisor: true },
    scopes: ["read", "triage", "send"],
    health: { ok: true, socket: "open", socketAt: NOW - DAY, stale: false, heartbeatAt: NOW - MIN, lastEventAt: NOW - MIN },
    counts: mode === "empty" ? { unanswered: 0, snoozed: 0, all: 0 } : { unanswered: 12_345, snoozed: 1, all: 98_765 },
  };
  if (mode === "empty") return { accounts: [base], now: NOW };
  if (mode === "parked") return { accounts: [{ ...base, health: { ok: false, socket: "parked", socketAt: NOW - 2 * 3_600_000, stale: false, heartbeatAt: NOW - 4 * MIN, lastEventAt: NOW - 2 * 3_600_000 } }], now: NOW };
  return {
    accounts: [
      base,
      { ...base, id: "personal", label: "Personal (nomor lama, jangan dipakai untuk bisnis)", policy: { ...base.policy, timezone: "Asia/Jayapura", media: "on-demand" }, health: { ok: false, socket: "parked", socketAt: NOW - DAY, stale: false, heartbeatAt: null, lastEventAt: null }, counts: null },
      { ...base, id: "x", label: "X", health: { ok: false, socket: "unknown", socketAt: null, stale: true, heartbeatAt: null, lastEventAt: null, error: "SQLITE_BUSY" }, counts: { unanswered: 1, snoozed: 0, all: 1 } },
    ],
    now: NOW,
  };
}

function stats(mode: DevData, days: number): Stats {
  const series = Array.from({ length: days }, (_, i) => {
    const day = new Date(NOW - (days - 1 - i) * DAY + 8 * 3_600_000).toISOString().slice(0, 10);
    if (mode === "empty") return { day, in: 0, out: 0, newChats: 0, medianResponseMs: null, responses: 0 };
    const spike = i === Math.floor(days / 2);
    return { day, in: spike ? 48_210 : (i * 37) % 900, out: spike ? 3 : (i * 53) % 400, newChats: i % 7, medianResponseMs: i % 5 === 0 ? null : (i % 9) * 47 * MIN + MIN * 3, responses: i };
  });
  const sum = (k: "in" | "out" | "newChats") => series.reduce((a, d) => a + d[k], 0);
  return {
    days,
    from: NOW - (days - 1) * DAY,
    businessHours: { open: 0, close: 24, tz: "Asia/Makassar" },
    totals: { in: sum("in"), out: sum("out"), newChats: sum("newChats"), medianResponseMs: mode === "empty" ? null : 26 * 3_600_000 + 13 * MIN, responses: mode === "empty" ? 0 : 1, waitingOver2h: mode === "empty" ? 0 : 1_284 },
    historyPending: mode === "empty" ? 0 : 98_765,
    series,
  };
}

/** The phone unlinked this device two hours ago: the state a relink starts from. */
function parkedStatus(): Status {
  return {
    health: { ok: false, socket: "parked", socketAt: NOW - 2 * 3_600_000, stale: false, heartbeatAt: NOW - 4 * MIN, lastEventAt: NOW - 2 * 3_600_000, detail: "logged out: the phone unlinked this device", now: NOW },
    account: { label: "Vorneo", meWaId: "6285123456789", status: "parked", statusReason: "logged out: the phone unlinked this device", statusAt: NOW - 2 * 3_600_000, historySync: "done", historySyncAt: NOW - 20 * DAY, historyMessages: 48_210 },
    totals: { chats: 1_284, groups: 37, messages: 212_406, contacts: 1_906, rawEvents: 0, rawErrors: 0, pendingPatches: 0, backfillPending: 0, avatarsStored: 1_102, avatarsNone: 182, avatarsPending: 0, dbBytes: 412_090_368 },
    media: { pending: 0, stored: 18_420, placeholder: 312, failed: 4, deferred: 0 },
    policy: { timezone: "Asia/Makassar", businessHours: { open: 8, close: 17 }, quietHours: { from: 22, until: 6 }, media: "all", groups: true, transcription: null },
  };
}

function status(mode: DevData): Status {
  if (mode === "parked") return parkedStatus();
  const empty = mode === "empty" || mode === "fresh";
  return {
    health: { ok: false, socket: empty ? "disconnected" : "parked", socketAt: empty ? null : NOW - 3 * DAY, stale: !empty, heartbeatAt: empty ? null : NOW - 3 * DAY, lastEventAt: null, detail: empty ? null : "Stream Errored (conflict): replaced by another device (440). Re-pair with a new pairing code from the ingest log after checking linked devices on the phone.", now: NOW },
    account: { label: "Vorneo", meWaId: empty ? null : "628000000000001", status: empty ? "disconnected" : "parked", statusReason: null, statusAt: null, historySync: empty ? "pending" : "running", historySyncAt: null, historyMessages: empty ? 0 : 1_234_567 },
    totals: {
      chats: empty ? 0 : 98_765,
      groups: empty ? 0 : 1,
      messages: empty ? 0 : 12_345_678,
      contacts: empty ? 0 : 1,
      rawEvents: 0,
      rawErrors: empty ? 0 : 1_284,
      pendingPatches: 0,
      backfillPending: empty ? 0 : 98_764,
      avatarsStored: empty ? 0 : 1,
      avatarsNone: 0,
      avatarsPending: empty ? 0 : 98_764,
      dbBytes: empty ? 0 : 7_340_032_000,
    },
    media: empty ? { pending: 0, stored: 0, placeholder: 0, failed: 0, deferred: 0 } : { pending: 1, stored: 1_234_567, placeholder: 0, failed: 98_765, deferred: 1 },
    policy: { timezone: "Asia/Makassar", businessHours: { open: 0, close: 24 }, quietHours: { from: 23, until: 6 }, media: "on-demand", groups: false, transcription: null },
  };
}

const LONG_DRAFT = "Selamat siang Bapak/Ibu, terima kasih sudah menghubungi kami. Untuk unit yang Bapak/Ibu tanyakan, ".repeat(6);

// The worst an advisor thread gets: a long ask, drafts of every length, an unbroken string, many sources.
const WORST_TURNS: AdvisorTurn[] = [
  { role: "owner", text: "", auto: true, at: NOW - 5 * MIN },
  {
    role: "advisor",
    at: NOW - 5 * MIN,
    text: "Dia menanyakan status sertifikat dan KPR sebelum survei.",
    looked: ["WhatsApp: Citra Landasan", "WhatsApp: SHM", "mcp-hub: recall__search_memories_with_a_very_long_tool_name_that_goes_on"],
    replies: [
      { label: "Jawab", text: "ok", note: "" },
      { label: "Label yang sangat panjang sekali untuk sebuah draf balasan singkat", text: LONG_DRAFT, note: "Catatan yang panjang: pakai ini kalau status tanah dan KPR sudah pasti dan Bapak sudah konfirmasi ke bank soal plafon maksimal" },
      { label: "", text: "https://vorneo.id/properti/rumah-dijual-di-banjarbaru-dengan-url-yang-sangat-panjang-tanpa-spasi-sama-sekali-untuk-menguji-pemotongan", note: "" },
      { label: "Emoji", text: "siap pak 🙏🏽🏡✨", note: "santai" },
    ],
  },
  { role: "owner", text: "Lebih sopan, dan tolong tambahkan bahwa harga masih bisa dinegosiasikan asalkan pembayaran tunai keras dalam dua minggu ke depan ya", at: NOW - 3 * MIN },
  { role: "advisor", at: NOW - 3 * MIN, text: "Sudah saya buat lebih sopan.", replies: [{ label: "Sopan", text: "Baik Pak, harga masih bisa nego untuk tunai keras dalam dua minggu.", note: "" }] },
];

const WORST_OUTBOX: OutboxItem[] = [
  { id: 1, chatId: 1, body: "Baik Pak, saya cek dulu ya", status: "sending", waMessageId: null, error: null, actor: "zaki@example.com", createdAt: NOW - 20_000, updatedAt: NOW - 20_000 },
  { id: 2, chatId: 1, body: LONG_DRAFT, status: "failed", waMessageId: null, error: "not sent: WhatsApp was not connected within 2 minutes", actor: "zaki@example.com", createdAt: NOW - 10 * MIN, updatedAt: NOW - 8 * MIN },
];

function connections(mode: DevData): Connections {
  const mcpUrl = "https://wa-hub.zakiego.com/mcp";
  if (mode === "empty") return { connections: [], keys: [], servers: [], mcpUrl, advisor: { on: false } };
  return {
    mcpUrl,
    advisor: { on: true, model: "claude-opus-5-5" },
    keys: [
      { id: "k3x9a1b2c3d4", name: "palui", accounts: ["vorneo"], scopes: ["read", "send"], createdBy: "zaki@example.com", createdAt: NOW - 3 * DAY, lastUsedAt: NOW - 2 * MIN },
      { id: "k000000000000", name: "worker-dengan-nama-yang-panjang-sekali-untuk-menguji-pemotongan-baris", accounts: ["*"], scopes: ["read"], createdBy: "someone.with.a.really.long.address@subdomain.example.com", createdAt: NOW - 400 * DAY, lastUsedAt: null },
    ],
    servers: [
      { name: "mcp-hub", url: "https://mcp-hub.zakiego.com/mcp", hasAuth: true, enabled: true, allowWrite: false, createdBy: "zaki@example.com", createdAt: NOW - DAY },
      { name: "server-dengan-nama-panjang-sekali", url: "https://a-very-long-subdomain.for-a-self-hosted-server.example.com/some/deep/path/to/the/mcp/endpoint", hasAuth: false, enabled: false, allowWrite: true, createdBy: "zaki@example.com", createdAt: NOW - 9 * DAY },
    ],
    connections: [
      { id: "g1", client: "Claude", email: "zaki@example.com", host: "claude.ai", accounts: ["vorneo", "personal"], scopes: ["read"], createdAt: NOW - DAY, lastUsedAt: NOW - 3 * MIN },
      { id: "g2", client: "Visual Studio Code Insiders MCP Client for a Very Long Workspace Name", email: "someone.with.a.really.long.address@subdomain.example.com", host: "vscode.dev", accounts: ["vorneo", "personal", "toko-bangunan-sumber-rejeki-banjarbaru", "akun-keempat-dengan-nama-panjang"], scopes: ["read"], createdAt: NOW - 40 * DAY, lastUsedAt: null },
      { id: "g3", client: "C", email: "a@b.co", host: "127.0.0.1:33418", accounts: ["vorneo"], scopes: ["read"], createdAt: NOW - 400 * DAY, lastUsedAt: NOW - 380 * DAY },
    ],
  };
}

// A pairing that runs by itself: the ingest takes the request after about a second and
// has a code a second later. It never links, so the code stays on screen.
let devPair: PairRequest | null = null;

function pair(mode: DevData, method: string, url: URL, init?: RequestInit): PairState | { ok: true } {
  const now = Date.now();
  if (method === "POST") {
    const body = JSON.parse(String(init?.body ?? "{}")) as { phone: string };
    devPair = { id: String(now), status: "requested", phone: body.phone, code: null, codeAt: null, codeExpiresAt: null, detail: null, actor: "zaki@example.com", createdAt: now, expiresAt: now + 600_000, updatedAt: now };
  } else if (method === "DELETE") {
    if (devPair?.id === url.searchParams.get("id")) devPair = { ...devPair, status: "cancelled", phone: null, code: null, updatedAt: now };
    return { ok: true };
  } else if (devPair) {
    const age = now - devPair.createdAt;
    if (devPair.status === "requested" && age > 1_200) devPair = { ...devPair, status: "taken", updatedAt: now };
    if (devPair.status === "taken" && age > 2_500) devPair = { ...devPair, status: "code", code: "WZ7K-3QPA", codeAt: now, codeExpiresAt: now + 60_000, updatedAt: now };
  }
  if (devPair?.status === "code" && mode === "fresh" && now - (devPair.codeAt ?? now) > 8_000) {
    devPair = { ...devPair, status: "paired", updatedAt: now };
    devAdded = devAdded.map((a) => ({ ...a, health: { ...a.health, ok: true, socket: "open" } }));
  }
  const busy = devPair != null && ["requested", "taken", "code"].includes(devPair.status);
  if (mode === "fresh") return { pair: devPair, relinkable: !busy && now - devAddedAt > 3_000 && devPair?.status !== "paired", socket: now - devAddedAt > 3_000 ? "parked" : "connecting", previous: null, now };
  return { pair: devPair, relinkable: mode === "parked" && !busy, socket: mode === "empty" ? "disconnected" : "parked", previous: mode === "empty" ? null : "6285123456789", now };
}

export function answer(mode: DevData, path: string, init?: RequestInit): unknown {
  const url = new URL(path, "http://x");
  const p = url.pathname;
  const method = init?.method ?? "GET";
  const empty = mode === "empty" || mode === "fresh";
  if (p === "/accounts" && method === "POST") {
    const body = JSON.parse(String(init?.body ?? "{}")) as { label: string; policy?: { send?: boolean; advisor?: boolean } };
    const id = body.label.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") || "nomor";
    const a: Account = {
      id,
      label: body.label,
      added: true,
      policy: { timezone: "Asia/Makassar", media: "on-demand", groups: true, send: body.policy?.send ?? true, advisor: body.policy?.advisor ?? false },
      scopes: ["read", "triage", "send"],
      health: { ok: false, socket: "parked", socketAt: Date.now(), stale: false, heartbeatAt: Date.now(), lastEventAt: null },
      counts: { unanswered: 0, snoozed: 0, all: 0 },
    };
    devAdded = [...devAdded, a];
    devAddedAt = Date.now();
    return { account: a };
  }
  const removeMatch = /^\/accounts\/([^/]+)$/.exec(p);
  if (removeMatch && method === "DELETE") {
    devAdded = devAdded.filter((a) => a.id !== removeMatch[1]);
    return { ok: true };
  }
  if (p === "/accounts") return accounts(mode);
  if (p === "/connections") return connections(mode);
  if (p.startsWith("/connections/") || p.startsWith("/keys/") || p.startsWith("/servers/")) return { ok: true };
  if (p === "/keys") return { key: {}, token: "wah_k3x9a1b2c3d4_Zm9yLWRlbW8tb25seS1ub3QtYS1yZWFsLWtleS0xMjM0NTY3OA" };
  if (p === "/servers") return { ok: true, tools: 429, readOnly: 212 };
  if (/\/outbox$/.test(p)) return { messages: empty ? [] : WORST_OUTBOX, now: NOW };
  if (/\/messages$/.test(p)) {
    const sent = JSON.parse(String(init?.body ?? "{}")) as { body: string };
    return { message: { ...WORST_OUTBOX[0]!, id: Date.now(), body: sent.body, status: "queued", createdAt: Date.now(), updatedAt: Date.now() } };
  }
  if (/\/advisor\/style$/.test(p)) return { style: null };
  if (/\/advisor$/.test(p)) return method === "GET" ? { turns: empty ? [] : WORST_TURNS, style: null, model: "claude-opus-5-5" } : { ok: true };
  if (/\/chats$/.test(p)) {
    const tab = url.searchParams.get("tab") ?? "all";
    const chats = empty ? [] : tab === "snoozed" ? WORST_CHATS.filter((c) => c.state === "snoozed") : tab === "unanswered" ? WORST_CHATS.filter((c) => c.needsReply && c.state === "open") : WORST_CHATS;
    return { chats, nextCursor: null, counts: accounts(mode).accounts[0]!.counts, now: NOW };
  }
  const chatMatch = /\/chats\/(\d+)$/.exec(p);
  if (chatMatch && method === "GET") {
    const c = WORST_CHATS.find((x) => x.id === Number(chatMatch[1])) ?? WORST_CHATS[0]!;
    const around = Number(url.searchParams.get("around"));
    const messages = around ? WORST_MESSAGES.filter((m) => m.id === around) : empty ? [] : WORST_MESSAGES;
    const t: Thread = { chat: c, messages, hasOlder: !empty, hasNewer: false, events: empty ? [] : WORST_EVENTS, refs: empty ? [] : WORST_REFS, now: NOW };
    return t;
  }
  if (/\/search$/.test(p)) {
    const q = url.searchParams.get("q") ?? "";
    if (empty) return { q, chats: [], messages: [] };
    return {
      q,
      chats: WORST_CHATS.slice(0, 3),
      messages: WORST_CHATS.slice(0, 6).map((c, i) => ({ id: 100 + i, chatId: c.id, chat: c, direction: i % 2 ? "out" : "in", type: "text", sentAt: NOW - i * DAY * 3, senderName: null, revoked: false, snippet: `…sudah saya kirim \u0002${q}\u0003 kemarin ${"dan lampiran sertifikat ".repeat(i + 1)}…` })),
    };
  }
  if (/\/stats$/.test(p)) return stats(mode, Number(url.searchParams.get("days")) || 30);
  if (/\/status$/.test(p)) return status(mode);
  if (/\/pair$/.test(p)) return pair(mode, method, url, init);
  if (/\/state$/.test(p)) {
    const body = JSON.parse(String(init?.body ?? "{}")) as { state: Chat["state"]; until?: number };
    return { chat: { ...WORST_CHATS[0]!, state: body.state, snoozedUntil: body.until ?? null } };
  }
  if (/\/notes$/.test(p)) return { events: WORST_EVENTS };
  if (/\/refs/.test(p)) return { refs: WORST_REFS };
  if (/\/fetch$/.test(p)) return { id: 13, status: "pending" };
  throw new Error(`no fixture for ${method} ${p}`);
}
