import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { OutboxItem } from "../lib/types.ts";
import { message, mockApi, NOW, thread } from "../test/fixtures.ts";
import { ThreadView } from "./thread.tsx";

const view = (props: { canSend?: boolean } = { canSend: true }) =>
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

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  sessionStorage.clear();
  localStorage.clear();
  // The thread is as wide as on a desktop, so the side panel sits beside the chat.
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(1200);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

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

test("a text that may have gone says so and offers no one-tap resend", async () => {
  mockApi({
    "GET /accounts/vorneo/chats/1": () => thread(),
    "GET /accounts/vorneo/chats/1/outbox": () => ({ messages: [outboxItem({ status: "failed", error: "may have been sent", uncertain: true })], now: NOW }),
  });
  view();
  await screen.findByText("Mungkin terkirim. Cek di WhatsApp");
  expect(screen.queryByRole("button", { name: "Kirim lagi" })).toBeNull();
});
