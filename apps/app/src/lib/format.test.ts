import { expect, test } from "vitest";
import { chatName, dayLabel, initials, fromLocalInput, listTime, previewBody, snippetParts, snoozePresets, stamp, toLocalInput, waitingFor, waNumber, zoneLabel } from "./format.ts";

// 2026-11-18 14:00 WITA, a Wednesday.
const NOW = Date.parse("2026-11-18T06:00:00Z");
const WITA = "Asia/Makassar";
const WIB = "Asia/Jakarta";

test("times read in the account's zone, not the browser's", () => {
  expect(stamp(NOW, NOW, WITA)).toBe("14.00");
  expect(stamp(NOW, NOW, WIB)).toBe("13.00");
  expect(zoneLabel(WITA)).toBe("WITA");
  expect(zoneLabel(WIB)).toBe("WIB");
  // 23:30 WIB on the 17th is already the 18th in WITA.
  const late = Date.parse("2026-11-17T16:30:00Z");
  expect(dayLabel(late, NOW, WITA)).toBe("Hari ini");
  expect(dayLabel(late, NOW, WIB)).toBe("Kemarin");
});

test("list times step from the clock to a weekday to a date", () => {
  expect(listTime(NOW - 3_600_000, NOW, WITA)).toBe("13.00");
  expect(listTime(NOW - 86_400_000, NOW, WITA)).toBe("Kemarin");
  expect(listTime(NOW - 3 * 86_400_000, NOW, WITA)).toBe("Minggu");
  expect(listTime(NOW - 10 * 86_400_000, NOW, WITA)).toBe("08/11/26");
});

test("snooze presets land on the account's mornings", () => {
  const [hour, tomorrow, monday] = snoozePresets(NOW, WITA);
  expect(hour!.until).toBe(NOW + 3_600_000);
  expect(new Date(tomorrow!.until).toISOString()).toBe("2026-11-19T00:00:00.000Z");
  expect(new Date(monday!.until).toISOString()).toBe("2026-11-23T00:00:00.000Z");
});

test("the custom snooze input round-trips through the zone", () => {
  expect(toLocalInput(NOW, WITA)).toBe("2026-11-18T14:00");
  expect(fromLocalInput("2026-11-18T14:00", WITA)).toBe(NOW);
  expect(fromLocalInput("2026-11-18T13:00", WIB)).toBe(NOW);
  expect(fromLocalInput("", WITA)).toBeNull();
});

test("names fall back from the contact book to the number", () => {
  const base = { kind: "dm" as const, title: null, savedName: null, profileName: null, waId: "6281234567890" };
  expect(chatName({ ...base, savedName: "Bu Rahmah" })).toBe("Bu Rahmah");
  expect(chatName({ ...base, profileName: "Rahmah" })).toBe("Rahmah");
  expect(chatName(base)).toBe("+62 812-3456-7890");
  expect(chatName({ ...base, waId: null })).toBe("Nomor belum diketahui");
  expect(chatName({ ...base, kind: "group" })).toBe("Grup tanpa nama");
  expect(waNumber("15551234567")).toBe("+15551234567");
});

test("previews, waits and snippets", () => {
  const p = { type: "audio", body: null, direction: "in" as const, revoked: false, voiceNote: true, senderName: null, senderJid: null };
  expect(previewBody(p)).toBe("Pesan suara");
  expect(previewBody({ ...p, type: "image", body: "Dapur" })).toBe("Foto: Dapur");
  expect(previewBody({ ...p, type: "text", revoked: true })).toBe("Pesan ditarik");
  expect(waitingFor(NOW - 3 * 3_600_000 - 12 * 60_000, NOW)).toBe("3 j 12 m");
  expect(waitingFor(NOW - 50 * 3_600_000, NOW)).toBe("2 h 2 j");
  expect(snippetParts("rumah di \u0002Banjar\u0003baru")).toEqual([
    { text: "rumah di ", hit: false },
    { text: "Banjar", hit: true },
    { text: "baru", hit: false },
  ]);
});

test("initials skip digits, emoji and parentheses", () => {
  expect(initials("Hj. Siti Nurhaliza (Kayutangi, kavling 7)")).toBe("HN");
  expect(initials("🦊 Fox Properti")).toBe("FP");
  expect(initials("王秀英")).toBe("王");
  expect(initials("+62 812")).toBe("");
});
