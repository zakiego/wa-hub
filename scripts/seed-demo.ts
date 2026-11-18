/**
 * A demo inbox from synthetic Baileys payloads, for the dashboard in development
 * and for break-ui. No production data: every number is in the 62800000xxxx test
 * range and every name is made up.
 *
 *   node scripts/seed-demo.ts [--account id] [path]   default account vorneo, path
 *                                                     data/<account>/inbox.db, replaced
 *   node scripts/seed-demo.ts --worst ...             adds the worst cases: a 2,000-message
 *                                                     thread, voice-note-only, Chinese names,
 *                                                     no name at all, absurdly long text
 *
 * Media rows are marked stored under media/<account>/ keys, and a photo and a short
 * tone go into the local object store next to the file (data/<account>/media-store)
 * so the chat view can show them. Both are always local, never Lumbung.
 * Seed each account in accounts.json to see the dashboard's account switcher.
 */
import { createHash } from "node:crypto";
import { rmSync } from "node:fs";
import { dirname } from "node:path";
import { crc32, deflateSync } from "node:zlib";
import { Store } from "../src/ingest/store.ts";
import { openDb } from "../src/shared/db.ts";
import { avatarKey, createLocalStore } from "../src/shared/objects.ts";
import { edit, image, key, long, reaction, revoke, text, upsert, voice } from "../test/fixtures.ts";

const args = process.argv.slice(2);
const worst = args.includes("--worst");
const at = args.indexOf("--account");
const account = at >= 0 ? args[at + 1]! : "vorneo";
const path = args.find((a, i) => !a.startsWith("--") && i !== at + 1) ?? `data/${account}/inbox.db`;
for (const suffix of ["", "-wal", "-shm"]) rmSync(path + suffix, { force: true });

const db = await openDb(path, { id: account, label: account[0]!.toUpperCase() + account.slice(1) });
const store = new Store(db);
const NOW = Date.now();
const min = 60;
const ago = (minutes: number) => Math.floor(NOW / 1000) - minutes * min;

let n = 200;
const person = () => {
  n++;
  return { pn: `628000000${String(n).padStart(4, "0")}`, lid: `1900000000${String(n).padStart(5, "0")}` };
};
const dm = (p: { pn: string }, fromMe = false) => key({ remoteJid: `${p.pn}@s.whatsapp.net`, fromMe });
const dmLidOnly = (p: { lid: string }, fromMe = false) => key({ remoteJid: `${p.lid}@lid`, fromMe });

async function say(p: { pn: string }, name: string, lines: Array<[number, boolean, string]>) {
  const msgs = lines.map(([m, me, body]) => text(dm(p, me), body, ago(m), name));
  await store.ingest("messages.upsert", upsert(msgs), NOW);
}

// Waiting, oldest first in the queue.
const a = person();
await say(a, "Hj. Rahmah", [
  [60 * 26, false, "Assalamualaikum, rumah di Jl. A. Yani km 7 yang 2 lantai masih ada?"],
  [60 * 26 - 3, false, "Kalau masih, boleh minta foto bagian dapur"],
]);
await store.ingest("contacts.upsert", [{ id: `${a.pn}@s.whatsapp.net`, name: "Bu Rahmah (Kayutangi)" }], NOW);

const b = person();
await say(b, "Andi Saputra", [
  [60 * 30, true, "Selamat siang Pak Andi, ini brosur perumahan Citra Landasan"],
  [60 * 3 + 12, false, "Siang. Tanah yang di Liang Anggang SHM atau masih SKT?"],
  [60 * 3 + 10, false, "Terus bisa KPR?"],
  [60 * 3 + 9, false, "Saya rencana survei hari Sabtu"],
]);

const c = person();
const cImg = dm(c);
await store.ingest("messages.upsert", upsert([image(cImg, "Ini lokasi kebun sawit yang saya tawarkan, 12 ha", ago(95))]), NOW);
await store.ingest("messages.upsert", upsert([text(dm(c), "Harga 1,2 M nego", ago(94), "Pak Gusti")]), NOW);

const d = person();
await store.ingest("messages.upsert", upsert([voice(dm(d), ago(40)), voice(dm(d), ago(38))]), NOW);

// A LID-only chat, no phone number known yet.
const e = person();
await store.ingest("messages.upsert", upsert([text(dmLidOnly(e), "Halo kak, ruko di Banjarbaru disewakan per tahun berapa?", ago(25), "Nadia")]), NOW);

// Answered chats, with an edit, a revoke and reactions.
const f = person();
const fAsk = dm(f);
const fReply = dm(f, true);
await store.ingest(
  "messages.upsert",
  upsert([
    text(fAsk, "Harga rumah type 45 di Gambut berapa ya?", ago(60 * 5), "Rina"),
    text(fReply, "Rp 405 jt, Bu. Sudah termasuk pagar", ago(60 * 5 - 20)),
  ]),
  NOW,
);
await store.ingest("messages.upsert", upsert([edit(dm(f, true), fReply.id, "Rp 450 jt, Bu. Sudah termasuk pagar dan kanopi", ago(60 * 5 - 22))]), NOW);
await store.ingest("messages.upsert", upsert([reaction(dm(f), fReply.id, "🙏", ago(60 * 5 - 25))]), NOW);
const fOops = dm(f);
await store.ingest("messages.upsert", upsert([text(fOops, "Nomor rekening saya 1234xxxx (salah kirim)", ago(60 * 4), "Rina")]), NOW);
await store.ingest("messages.upsert", upsert([revoke(dm(f), fOops.id, ago(60 * 4 - 1))]), NOW);
await store.ingest("messages.upsert", upsert([text(dm(f, true), "Baik Bu, kami tunggu kabarnya", ago(60 * 3))]), NOW);

const g = person();
await say(g, "Pak Hendra", [
  [60 * 48, false, "Ok makasih infonya"],
]);
await db.run("UPDATE chats SET state = 'done', state_at = ? WHERE wa_id = ?", [NOW - 3600_000, g.pn]);

const h = person();
await say(h, "Yusuf", [[60 * 8, false, "Minta pricelist kavling Sungai Tabuk"]]);
await db.run("UPDATE chats SET state = 'snoozed', state_at = ?, snoozed_until = ? WHERE wa_id = ?", [NOW - 600_000, NOW + 16 * 3600_000, h.pn]);

// A group: stored, searchable, never waiting.
const grp = "120363000000000777@g.us";
await store.ingest("groups.upsert", [{ id: grp, subject: "Info Properti Banjarbaru" }], NOW);
await store.ingest(
  "messages.upsert",
  upsert([
    text(key({ remoteJid: grp, participant: `${b.pn}@s.whatsapp.net` }), "Ada yang jual tanah dekat bandara?", ago(70), "Andi Saputra"),
    text(key({ remoteJid: grp, fromMe: true }), "Ada, Pak. Japri ya", ago(65)),
  ]),
  NOW,
);

// History from last month, for the stats page.
for (let day = 2; day <= 28; day += 2) {
  const p = person();
  const start = 60 * 24 * day + 60 * 2;
  const msgs = [
    text(dm(p), "Permisi, mau tanya listing rumah", ago(start), `Calon pembeli ${day}`),
    text(dm(p, true), "Silakan, Pak/Bu", ago(start - 15 - day * 3)),
  ];
  await store.ingest("messaging-history.set", { chats: [], contacts: [], messages: msgs.map((m) => ({ ...m, messageTimestamp: long(m.messageTimestamp) })), isLatest: false, progress: 50 }, NOW);
}
await store.historyComplete(NOW);

if (worst) {
  // No name anywhere, and a number only.
  const p1 = person();
  await store.ingest("messages.upsert", upsert([{ key: dm(p1), messageTimestamp: ago(3), message: { conversation: "?" } }]), NOW);

  // Chinese names and text.
  const p2 = person();
  await say(p2, "陈伟明 (Chen Weiming)", [[12, false, "你好，我想了解一下马辰的商业用地，价格大概多少？"]]);
  await store.ingest("contacts.upsert", [{ id: `${p2.pn}@s.whatsapp.net`, name: "陈伟明 · 投资人 · 雅加达介绍 · 第二次联系" }], NOW);

  // Absurdly long everything.
  const p3 = person();
  await say(p3, "Muhammad Rizky Ananda Pratama Syahputra bin Haji Abdurrahman Al-Banjari", [
    [7, false, `${"Tolong kirimkan semua detail sertifikat, IMB, PBB lima tahun terakhir, ".repeat(12)}terima kasih.`],
    [6, false, "https://www.example.com/sangat/panjang/sekali/tanpa/spasi/".repeat(4) + "akhir"],
  ]);

  // Voice notes only, many of them.
  const p4 = person();
  await store.ingest("messages.upsert", upsert(Array.from({ length: 9 }, (_, i) => voice(dm(p4), ago(200 - i * 3)))), NOW);

  // A 2,000-message thread.
  const p5 = person();
  const batch: unknown[] = [];
  for (let i = 0; i < 2000; i++) {
    const me = i % 3 === 2;
    batch.push(text(dm(p5, me), me ? `Balasan nomor ${i}` : `Pesan nomor ${i}: ${"tanya lagi soal harga ".repeat(1 + (i % 4))}`, ago(60 * 24 * 20 - i * 10), "Pak Panjang"));
  }
  await store.ingest("messaging-history.set", { chats: [], contacts: [], messages: batch.map((m) => ({ ...(m as object), messageTimestamp: long((m as { messageTimestamp: number }).messageTimestamp) })), isLatest: true }, NOW);
  await store.ingest("messages.upsert", upsert([text(dm(p5), "Jadi bagaimana, Pak? Sudah 2000 pesan ini", ago(1), "Pak Panjang")]), NOW);
}

// Mark media as stored under keys shaped like real ones, and put a file at each key
// so the chat view has something to load. The photo is a made-up 1280x720 landscape.
const DEMO_IMAGE_KEY = `media/${account}/2026/11/${"a".repeat(64)}`;
const DEMO_AUDIO_KEY = `media/${account}/2026/11/${"b".repeat(64)}`;
await db.run(
  `UPDATE media SET status = 'stored', object_key = CASE kind WHEN 'audio' THEN ? ELSE ? END,
     mime = CASE kind WHEN 'audio' THEN 'audio/wav' ELSE mime END,
     width = CASE kind WHEN 'audio' THEN width ELSE 1280 END, height = CASE kind WHEN 'audio' THEN height ELSE 720 END,
     seconds = CASE kind WHEN 'audio' THEN 3 ELSE seconds END, source = NULL, fetched_at = ?`,
  [DEMO_AUDIO_KEY, DEMO_IMAGE_KEY, NOW],
);
// One failed download, so the status page has something to report.
await db.run(
  "UPDATE media SET status = 'failed', object_key = NULL, error = 'HTTP 500 from the CDN, 6 attempts' WHERE id = (SELECT max(id) FROM media WHERE kind = 'audio')",
);

const objects = createLocalStore(`${dirname(path)}/media-store`);
await objects.put(DEMO_IMAGE_KEY, demoPicture(3, 1280, 720), "image/png");
await objects.put(DEMO_AUDIO_KEY, tone(3), "audio/wav");

// Profile photos (avatars.ts): every other chat gets a made-up 96 px picture (a
// gradient and a sun, never a face), a few are known to have none, the rest were
// never asked. One key has no object behind it, so the UI's fallback shows too.
const chatIds = (await db.all("SELECT id FROM chats ORDER BY last_message_at DESC")).map((r) => Number(r.id));
for (const [i, id] of chatIds.entries()) {
  if (i % 2 === 0) {
    const sha = createHash("sha256").update(`demo-avatar-${i}`).digest("hex");
    const key = avatarKey(account, sha);
    if (i !== 6) await objects.put(key, demoPicture(i), "image/png");
    await db.run("UPDATE chats SET avatar_key = ?, avatar_at = ?, avatar_next_at = ? WHERE id = ?", [key, NOW, NOW + 7 * 86_400_000, id]);
  } else if (i % 5 === 1) {
    await db.run("UPDATE chats SET avatar_at = ?, avatar_next_at = ? WHERE id = ?", [NOW, NOW + 7 * 86_400_000, id]);
  }
}

await store.setMe(`${"6280000000001"}@s.whatsapp.net`, "190000000000001@lid");
await store.setSocket("open", null, NOW - 3 * 3600_000);
await store.heartbeat(NOW - 4 * 60_000);

const counts = await db.get("SELECT (SELECT count(*) FROM chats) AS chats, (SELECT count(*) FROM messages) AS messages");
console.log(`seeded ${path}, media in ${objects.label}:`, counts);
db.close();

/** A PNG, 96 px square by default: a diagonal gradient in hue `seed`, with a pale sun. Made here, no tools. */
function demoPicture(seed: number, width = 96, height = 96): Uint8Array {
  const scale = height / 96;
  const hue = (seed * 47) % 360;
  const rgb = (h: number, s: number, l: number): [number, number, number] => {
    const k = (n: number) => (n + h / 30) % 12;
    const a = s * Math.min(l, 1 - l);
    const f = (n: number) => l - a * Math.max(-1, Math.min(k(n) - 3, 9 - k(n), 1));
    return [Math.round(f(0) * 255), Math.round(f(8) * 255), Math.round(f(4) * 255)];
  };
  const row = width * 3 + 1;
  const raw = Buffer.alloc(row * height);
  for (let y = 0; y < height; y++) {
    raw[y * row] = 0;
    for (let x = 0; x < width; x++) {
      const sun = Math.hypot(x - width * (2 / 3), y - 34 * scale) < 16 * scale;
      const [r, g, b] = sun ? rgb(hue, 0.6, 0.9) : rgb((hue + (x + y) / (4 * scale)) % 360, 0.45, 0.35 + (y / height) * 0.25);
      const o = y * row + 1 + x * 3;
      raw[o] = r;
      raw[o + 1] = g;
      raw[o + 2] = b;
    }
  }
  const chunk = (type: string, data: Buffer) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const body = Buffer.concat([Buffer.from(type), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(body));
    return Buffer.concat([len, body, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr.set([8, 2, 0, 0, 0], 8);
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

/** A quiet two-note chime as 16-bit mono WAV: something a voice note player can
 *  load and seek in, made here so the seed needs no macOS tools. */
function tone(seconds: number): Uint8Array {
  const rate = 16_000;
  const n = rate * seconds;
  const buf = Buffer.alloc(44 + n * 2);
  buf.write("RIFF", 0);
  buf.writeUInt32LE(36 + n * 2, 4);
  buf.write("WAVEfmt ", 8);
  buf.writeUInt32LE(16, 16);
  buf.writeUInt16LE(1, 20);
  buf.writeUInt16LE(1, 22);
  buf.writeUInt32LE(rate, 24);
  buf.writeUInt32LE(rate * 2, 28);
  buf.writeUInt16LE(2, 32);
  buf.writeUInt16LE(16, 34);
  buf.write("data", 36);
  buf.writeUInt32LE(n * 2, 40);
  for (let i = 0; i < n; i++) {
    const t = i / rate;
    const f = t % 1 < 0.5 ? 660 : 880;
    const fade = Math.min(1, (t % 0.5) * 20, (0.5 - (t % 0.5)) * 20);
    buf.writeInt16LE(Math.round(Math.sin(2 * Math.PI * f * t) * 6000 * fade), 44 + i * 2);
  }
  return buf;
}
