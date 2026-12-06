import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { OutboxItem } from "../lib/types.ts";
import { message, mockApi, NOW, thread } from "../test/fixtures.ts";
import { ThreadView } from "./thread.tsx";

const view = (props: { canSend?: boolean; advisor?: boolean } = { canSend: true }) =>
  render(<ThreadView account="vorneo" tz="Asia/Makassar" chatId={1} around={null} backHref="/app/vorneo/" newestHref="/app/vorneo/chat/1" onChanged={() => {}} {...props} />);

const outboxItem = (o: Partial<OutboxItem> = {}): OutboxItem => ({
  id: 7,
  chatId: 1,
  body: "Masih ada, Bu",
  status: "queued",
  waMessageId: null,
  error: null,
  actor: "zaki@example.com",
  createdAt: NOW,
  updatedAt: NOW,
  ...o,
});

// The AI SDK UI message stream, as the Go advisor writes it (internal/httpapi/advisor.go).
const stream = (chunks: Array<Record<string, unknown>>) =>
  new Response([...chunks.map((c) => `data: ${JSON.stringify(c)}\n\n`), "data: [DONE]\n\n"].join(""), {
    status: 200,
    headers: { "content-type": "text/event-stream", "x-vercel-ai-ui-message-stream": "v1" },
  });

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  sessionStorage.clear();
  localStorage.clear();
  // The side panel docks beside the thread at this width, as on a desktop.
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("1440"), media: q, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => vi.useRealTimers());

test("a chat that can't be answered from here says so and has no message box", async () => {
  mockApi({ "GET /accounts/vorneo/chats/1": () => thread() });
  view({ canSend: false });
  await screen.findByText("Hanya baca");
  expect(screen.queryByRole("textbox", { name: "Pesan" })).toBeNull();
  expect(screen.getByRole("link", { name: "Balas di WhatsApp" })).toBeTruthy();
});

test("a text is sent on Enter, shows as sending, then gives way to the real message", async () => {
  let items: OutboxItem[] = [];
  let messages = [message()];
  const calls = mockApi({
    "GET /accounts/vorneo/chats/1": () => thread({ messages }),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: items, now: NOW }),
    "POST /accounts/vorneo/chats/1/messages": () => {
      items = [outboxItem()];
      return { message: items[0] };
    },
  });
  view();
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  const box = await screen.findByRole("textbox", { name: "Pesan" });
  expect((screen.getByRole("button", { name: "Kirim" }) as HTMLButtonElement).disabled).toBe(true);

  await user.type(box, "Masih ada, Bu{Enter}");
  await waitFor(() => expect(calls.find((c) => c.method === "POST")?.body).toEqual({ body: "Masih ada, Bu" }));
  expect((box as HTMLTextAreaElement).value).toBe("");
  await screen.findByLabelText("Mengirim");

  // WhatsApp took it: the outbox says sent, and the thread's tail now has the message.
  items = [outboxItem({ status: "sent", waMessageId: "3EB0SENT" })];
  messages = [message(), message({ id: 11, waMessageId: "3EB0SENT", direction: "out", body: "Masih ada, Bu", sentAt: NOW })];
  await act(() => vi.advanceTimersByTimeAsync(1_300));
  await waitFor(() => expect(screen.queryByLabelText("Mengirim")).toBeNull());
  expect(screen.getAllByText("Masih ada, Bu")).toHaveLength(1);
});

test("a text that didn't go says so and can be sent again", async () => {
  let posts = 0;
  mockApi({
    "GET /accounts/vorneo/chats/1": () => thread(),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: posts ? [outboxItem({ id: 8 })] : [outboxItem({ status: "failed", error: "not sent" })], now: NOW }),
    "POST /accounts/vorneo/chats/1/messages": () => {
      posts++;
      return { message: outboxItem({ id: 8 }) };
    },
  });
  view();
  await screen.findByText("Tidak terkirim");
  await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(screen.getByRole("button", { name: "Kirim lagi" }));
  await waitFor(() => expect(posts).toBe(1));
  await waitFor(() => expect(screen.queryByText("Tidak terkirim")).toBeNull());
});

test("a half-written reply stays with its chat", async () => {
  mockApi({ "GET /accounts/vorneo/chats/1": () => thread(), "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: [], now: NOW }) });
  const first = view();
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  await user.type(await screen.findByRole("textbox", { name: "Pesan" }), "Baik Bu, saya");
  first.unmount();
  view();
  expect(((await screen.findByRole("textbox", { name: "Pesan" })) as HTMLTextAreaElement).value).toBe("Baik Bu, saya");
});

test("the advisor drafts replies, and picking one puts it in the message box without sending", async () => {
  const calls = mockApi({
    "GET /accounts/vorneo/chats/1": () => thread(),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: [], now: NOW }),
    "GET /accounts/vorneo/chats/1/advisor": () => ({ turns: [], style: null, model: "claude-opus-5-5" }),
    "POST /accounts/vorneo/chats/1/advisor": () =>
      stream([
        { type: "start", messageId: "adv_1" },
        { type: "start-step" },
        { type: "text-start", id: "text-0" },
        { type: "text-delta", id: "text-0", delta: "Sebentar" },
        { type: "text-end", id: "text-0" },
        { type: "tool-input-start", toolCallId: "t1", toolName: "search_messages", dynamic: true },
        { type: "tool-input-available", toolCallId: "t1", toolName: "search_messages", input: { query: "stok" }, dynamic: true },
        { type: "tool-output-available", toolCallId: "t1", output: "WhatsApp: stok", dynamic: true },
        { type: "finish-step" },
        { type: "start-step" },
        { type: "tool-input-start", toolCallId: "t2", toolName: "suggest_replies" },
        { type: "tool-input-available", toolCallId: "t2", toolName: "suggest_replies", input: { replies: [{ label: "Iya, masih", text: "masih ada bu", note: "Stok terakhir" }, { label: "Ajak survei", text: "masih bu, mau survei kapan?", note: "" }] } },
        { type: "tool-output-available", toolCallId: "t2", output: "" },
        { type: "finish-step" },
        { type: "start-step" },
        { type: "text-start", id: "text-2" },
        { type: "text-delta", id: "text-2", delta: "Bu Rahmah nanya stok." },
        { type: "text-end", id: "text-2" },
        { type: "finish-step" },
        { type: "data-looked", data: ["WhatsApp: stok"] },
        { type: "finish", finishReason: "stop" },
      ]),
  });
  view({ canSend: true, advisor: true });
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  await user.click(await screen.findByRole("button", { name: "Sarankan balasan" }));

  await screen.findByText("Bu Rahmah nanya stok.");
  expect(screen.queryByText("Sebentar")).toBeNull();
  expect(screen.getByText("Iya, masih")).toBeTruthy();
  expect(screen.getByText("Stok terakhir")).toBeTruthy();
  expect(screen.getByText("Dibaca 1")).toBeTruthy();
  expect(calls.find((c) => c.method === "POST" && c.path.endsWith("/advisor"))?.body).toEqual({ message: "" });

  await user.click(screen.getByRole("button", { name: "Pakai: masih bu, mau survei kapan?" }));
  await waitFor(() => expect((screen.getByRole("textbox", { name: "Pesan" }) as HTMLTextAreaElement).value).toBe("masih bu, mau survei kapan?"));
  // Picking a draft never sends: that takes the owner's own Enter or the Send button.
  expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/messages"))).toBe(false);

  // One tap asks for a revision, in words, with no typing.
  await user.click(screen.getByRole("button", { name: "Singkat" }));
  await waitFor(() => expect(calls.filter((c) => c.method === "POST" && c.path.endsWith("/advisor")).at(-1)?.body).toEqual({ message: "Lebih singkat" }));
});

test("an advisor that fails says why and leaves no half turn", async () => {
  mockApi({
    "GET /accounts/vorneo/chats/1": () => thread(),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: [], now: NOW }),
    "GET /accounts/vorneo/chats/1/advisor": () => ({ turns: [], style: null, model: "m" }),
    "POST /accounts/vorneo/chats/1/advisor": () => stream([{ type: "start" }, { type: "error", errorText: "the model gateway is over its limit" }]),
  });
  view({ canSend: true, advisor: true });
  await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(await screen.findByRole("button", { name: "Sarankan balasan" }));
  expect((await screen.findByRole("alert")).textContent).toContain("over its limit");
  expect(screen.getByRole("button", { name: "Sarankan balasan" })).toBeTruthy();
});

test("a text that may have gone says so and offers no one-tap resend", async () => {
  mockApi({
    "GET /accounts/vorneo/chats/1": () => thread(),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: [outboxItem({ status: "failed", error: "may have been sent", uncertain: true })], now: NOW }),
  });
  view();
  await screen.findByText("Mungkin terkirim. Cek di WhatsApp");
  expect(screen.queryByRole("button", { name: "Kirim lagi" })).toBeNull();
});
