import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { chat, message, mockApi, NOW, thread } from "../test/fixtures.ts";
import type { Media, Message } from "../lib/types.ts";
import { ThreadView } from "./thread.tsx";

const media = (o: Partial<Media> = {}): Media => ({
  id: 5,
  kind: "image",
  mime: "image/jpeg",
  bytes: 48_213,
  filename: null,
  seconds: null,
  width: 1280,
  height: 960,
  voiceNote: false,
  status: "stored",
  objectKey: `media/vorneo/2026/11/${"a".repeat(64)}`,
  ...o,
});

const view = () =>
  render(<ThreadView account="vorneo" tz="Asia/Makassar" chatId={1} around={null} backHref="/app/vorneo/" newestHref="/app/vorneo/chat/1" onChanged={() => {}} />);

beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
afterEach(() => vi.useRealTimers());

test("a deferred photo is fetched on demand, polled, then shown", async () => {
  let status: Media["status"] = "deferred";
  const photo = () => message({ id: 20, type: "image", body: null, media: media({ status, objectKey: status === "stored" ? `media/vorneo/2026/11/${"a".repeat(64)}` : null }) });
  const calls = mockApi({
    "GET /accounts/vorneo/chats/1": (u) => (u.searchParams.get("around") ? thread({ messages: [photo()] }) : thread({ messages: [photo()] })),
    "POST /accounts/vorneo/media/5/fetch": () => {
      status = "pending";
      return { id: 5, status };
    },
  });
  view();
  const button = await screen.findByRole("button", { name: "Unduh foto" });
  await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(button);
  expect(await screen.findByText("Mengunduh…")).toBeTruthy();
  expect(calls.some((c) => c.method === "POST" && c.path === "/accounts/vorneo/media/5/fetch")).toBe(true);

  status = "stored";
  await act(() => vi.advanceTimersByTimeAsync(2_100));
  const open = await screen.findByRole("button", { name: "Buka foto" });
  expect(open.querySelector("img")?.getAttribute("src")).toBe(`/app/api/accounts/vorneo/media/media/vorneo/2026/11/${"a".repeat(64)}`);
  expect(calls.some((c) => c.path.includes("around=20&limit=1"))).toBe(true);
});

test("every kind of message renders plainly", async () => {
  const msgs: Message[] = [
    message({ id: 1, body: "Halo", reactions: [{ emoji: "🙏", fromMe: false, senderName: null }] }),
    message({ id: 2, direction: "out", body: "Rp 450 jt", originalBody: "Rp 405 jt", editedAt: NOW - 60_000, quoted: { waMessageId: "x", body: "Harganya?", type: "text", direction: "in" } }),
    message({ id: 3, body: null, revokedAt: NOW - 30_000 }),
    message({ id: 4, type: "audio", body: null, media: media({ id: 6, kind: "audio", voiceNote: true, seconds: 14, objectKey: `media/vorneo/2026/11/${"b".repeat(64)}` }) }),
    message({ id: 5, type: "document", body: null, media: media({ id: 7, kind: "document", filename: "brosur.pdf", mime: "application/pdf", bytes: 2_400_000 }) }),
    message({ id: 6, type: "image", body: null, media: media({ id: 8, status: "placeholder", objectKey: null }) }),
    message({ id: 7, type: "audio", body: null, media: media({ id: 9, kind: "audio", voiceNote: true, status: "failed", objectKey: null }) }),
  ];
  mockApi({ "GET /accounts/vorneo/chats/1": () => thread({ chat: chat(), messages: msgs }) });
  view();
  await screen.findByText("Halo");
  expect(screen.getByText("🙏")).toBeTruthy();
  expect(screen.getByText("Harganya?")).toBeTruthy();
  expect(screen.getByText("Diedit")).toBeTruthy();
  expect(screen.getByText("Isi pesan tidak terekam")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Putar pesan suara" })).toBeTruthy();
  expect(screen.getByRole("slider", { name: "Posisi pesan suara" })).toBeTruthy();
  const doc = screen.getByRole("link", { name: "Unduh brosur.pdf" });
  expect(doc.textContent).toContain("PDF · 2,3 MB");
  expect(screen.getByText("Foto tidak tersedia lagi")).toBeTruthy();
  expect(screen.getByText("Pesan suara gagal diunduh")).toBeTruthy();

  await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(screen.getByRole("button", { name: "Versi awal" }));
  await waitFor(() => expect(screen.getByText("Rp 405 jt")).toBeTruthy());
});
