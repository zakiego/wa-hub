import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createAgent } from "@ui-sdk/react/agent";
import { beforeEach, expect, test, vi } from "vitest";
import { App } from "./app.tsx";
import { account, chat, message, mockApi, NOW, stats, status, thread } from "./test/fixtures.ts";
import type { Chat, ChatEvent, ExternalRef } from "./lib/types.ts";

let approve = false;
const agent = createAgent({ allow: (step) => !step.confirm || approve });

let current: Chat;
let events: ChatEvent[];
let refs: ExternalRef[];
let calls: ReturnType<typeof mockApi>;

beforeEach(() => {
  approve = false;
  current = chat();
  events = [];
  refs = [{ id: 7, system: "vorneo", ref: "D-1024", url: "https://vorneo.example/d/1024", actor: "dev@local", createdAt: NOW }];
  calls = mockApi({
    "GET /accounts": () => ({ accounts: [account(), account({ id: "personal", label: "Personal", counts: { unanswered: 0, snoozed: 0, all: 0 } })], now: NOW }),
    "GET /accounts/vorneo/chats": () => ({ chats: [current, chat({ id: 2, savedName: "Andi Saputra", needsReply: false, unansweredCount: 0 })], nextCursor: null, counts: { unanswered: 1, snoozed: 0, all: 2 }, now: NOW }),
    "GET /accounts/vorneo/chats/1": () => thread({ chat: current, events, refs, messages: [message(), message({ id: 11, direction: "out", body: "Masih, Bu", sentAt: NOW - 20 * 60_000 })] }),
    "POST /accounts/vorneo/chats/1/state": (_u, init) => {
      const body = JSON.parse(String(init!.body)) as { state: Chat["state"]; until?: number };
      current = { ...current, state: body.state, snoozedUntil: body.until ?? null };
      return { chat: current };
    },
    "POST /accounts/vorneo/chats/1/notes": (_u, init) => {
      events = [...events, { id: events.length + 1, kind: "note", body: (JSON.parse(String(init!.body)) as { body: string }).body, actor: "dev@local", createdAt: NOW }];
      return { events };
    },
    "DELETE /accounts/vorneo/chats/1/refs/7": () => {
      refs = [];
      return { refs };
    },
    "GET /accounts/vorneo/search": (u) => ({ q: u.searchParams.get("q"), chats: [current], messages: [] }),
    "GET /accounts/vorneo/stats": () => stats,
    "GET /accounts/vorneo/status": () => status,
  });
  history.replaceState(null, "", "/app/vorneo/");
});

const snapshotLabels = () =>
  agent
    .snapshot()
    .filter((e) => !e.offPage && e.component !== "more")
    .map((e) => {
      expect(e.label, `${e.component} ${e.ref} has no name`).toBeTruthy();
      return e.label;
    });

test("an agent can switch tabs, open a chat and triage it", async () => {
  render(<App />);
  await screen.findByText("Bu Rahmah");

  const labels = snapshotLabels();
  for (const label of ["Akun", "Cari chat atau pesan", "Saring chat", "Chat semua", "Inbox", "Statistik", "Status"]) {
    expect(labels, `${label} is missing from the snapshot`).toContain(label);
  }

  const found = await agent.query({ within: "Chat semua", text: "Rahmah" });
  if ("error" in found) throw new Error(found.error);
  const item = found[0]?.items?.[0];
  expect(item?.label).toMatch(/^Bu Rahmah, /);
  const open = await agent.act({ steps: [{ ref: "Chat semua", action: "setValue", args: [item!.value] }] });
  expect(open.ok, open.error?.message).toBe(true);
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/chat/1"));
  await screen.findByText("Masih, Bu");

  const threadLabels = snapshotLabels();
  for (const label of ["Tunda", "Selesai", "Info chat", "Kembali ke daftar chat"]) expect(threadLabels).toContain(label);

  const snooze = await agent.act({ steps: [{ ref: "Tunda", action: "press", args: ["Besok pagi"] }] });
  expect(snooze.ok, snooze.error?.message).toBe(true);
  await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/state"))).toBe(true));
  const posted = calls.find((c) => c.method === "POST" && c.path.endsWith("/state"))!.body as { state: string; until: number };
  expect(posted.state).toBe("snoozed");
  // "Besok pagi" is 08.00 WITA (UTC+8) tomorrow, which is midnight UTC.
  const DAY = 86_400_000;
  expect(posted.until).toBe((Math.floor((Date.now() + 8 * 3_600_000) / DAY) + 1) * DAY);

  await screen.findByRole("button", { name: "Buka lagi" });
  const reopen = await agent.act({ steps: [{ ref: "Buka lagi", action: "press" }] });
  expect(reopen.ok, reopen.error?.message).toBe(true);
  await screen.findByRole("button", { name: "Selesai" });
  const done = await agent.act({ steps: [{ ref: "Selesai", action: "press" }] });
  expect(done.ok, done.error?.message).toBe(true);
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith("/state")).map((c) => (c.body as { state: string }).state)).toEqual(["snoozed", "open", "done"]));
});

test("notes save from the info panel, and removing a ref needs a person", async () => {
  history.replaceState(null, "", "/app/vorneo/chat/1");
  render(<App />);
  await screen.findByText("Masih, Bu");
  expect(screen.getByText(/vorneo D-1024/)).toBeTruthy();

  const info = await agent.act({ steps: [{ ref: "Info chat", action: "press" }] });
  expect(info.ok, info.error?.message).toBe(true);
  await screen.findByText("Catatan");

  const note = await agent.act({
    steps: [
      { ref: "Catatan baru", action: "setValue", args: ["Survei Sabtu jam 9"] },
      { ref: "Simpan catatan", action: "press" },
    ],
  });
  expect(note.ok, note.error?.message).toBe(true);
  await screen.findByText("Survei Sabtu jam 9");
  expect(calls.find((c) => c.path.endsWith("/notes"))?.body).toEqual({ body: "Survei Sabtu jam 9" });

  const remove = { steps: [{ ref: "Hapus vorneo D-1024", action: "press" }] };
  expect((await agent.act(remove)).ok).toBe(false);
  expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  approve = true;
  expect((await agent.act(remove)).ok).toBe(true);
  await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path.endsWith("/refs/7"))).toBe(true));
});

test("search shows matching chats", async () => {
  render(<App />);
  await screen.findByText("Bu Rahmah");
  const typed = await agent.act({ steps: [{ ref: "Cari chat atau pesan", action: "setValue", args: ["rahmah"] }] });
  expect(typed.ok, typed.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("q")).toBe("rahmah"), { timeout: 2000 });
  await screen.findByRole("listbox", { name: "Chat" });
});
test("stats show the account's business hours and switch range", async () => {
  history.replaceState(null, "", "/app/vorneo/stats");
  render(<App />);
  await screen.findByText("Pesan per hari");
  expect(screen.getByText("Jam kerja 08.00–21.00 WITA")).toBeTruthy();
  const range = await agent.act({ steps: [{ ref: "Rentang", action: "setValue", args: ["7 hari"] }] });
  expect(range.ok, range.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("days")).toBe("7"));
  await waitFor(() => expect(calls.some((c) => c.path.endsWith("/stats?days=7"))).toBe(true));
});
test("status shows the socket, the park reason and sync progress", async () => {
  render(<App />);
  await screen.findByText("Bu Rahmah");
  await act(async () => {
    await agent.act({ steps: [{ ref: "Status", action: "press" }] });
  });
  await screen.findByText("Berhenti, perlu ditautkan ulang");
  expect(screen.getByText("logged out (401)")).toBeTruthy();
  expect(screen.getByText("24 dari 28")).toBeTruthy();
});
test("an agent can sort and filter the inbox, then clear a filter", async () => {
  history.replaceState(null, "", "/app/vorneo/");
  render(<App />);
  await screen.findByText("Bu Rahmah");
  const sort = await agent.act({ steps: [{ ref: "Urutkan", action: "press", args: ["Aktivitas terlama"] }] });
  expect(sort.ok, sort.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("sort")).toBe("oldest"));
  await waitFor(() => expect(calls.some((c) => c.path.includes("tab=all") && c.path.includes("sort=oldest"))).toBe(true));
  const kind = await agent.act({ steps: [{ ref: "Filter", action: "press", args: ["Grup"] }] });
  expect(kind.ok, kind.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("kind")).toBe("group"));
  const clear = await agent.act({ steps: [{ ref: "Hapus Grup", action: "press" }] });
  expect(clear.ok, clear.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("kind")).toBeNull());
  expect(new URLSearchParams(location.search).get("sort")).toBe("oldest");
});

test("the inbox opens on Semua, newest first, unless another sort is picked", async () => {
  render(<App />);
  await screen.findByText("Bu Rahmah");
  await waitFor(() => expect(calls.some((c) => c.path.includes("tab=all") && c.path.includes("sort=recent"))).toBe(true));
  expect(new URLSearchParams(location.search).get("sort")).toBeNull();
  const sort = await agent.act({ steps: [{ ref: "Urutkan", action: "press", args: ["Aktivitas terlama"] }] });
  expect(sort.ok, sort.error?.message).toBe(true);
  await waitFor(() => expect(new URLSearchParams(location.search).get("sort")).toBe("oldest"));
});

// jsdom has no layout, so collapsing itself is checked in a browser; this covers the controls being there and named.
test("on a wide screen the sidebar can collapse and the inbox split can resize", async () => {
  const before = window.matchMedia;
  window.matchMedia = ((query: string) => ({ ...before(query), matches: query.includes("1024px") || query.includes("768px") })) as typeof window.matchMedia;
  try {
    render(<App />);
    await screen.findByText("Bu Rahmah");
    expect(await screen.findByRole("button", { name: "Ciutkan sidebar" })).toBeTruthy();
    expect(screen.getByRole("separator", { name: "Ubah lebar daftar chat" })).toBeTruthy();
    expect(screen.getByRole("separator", { name: "Ubah lebar sidebar" })).toBeTruthy();
  } finally {
    window.matchMedia = before;
    localStorage.clear();
  }
});

test("the command palette opens a page", async () => {
  const user = userEvent.setup();
  render(<App />);
  await screen.findByText("Bu Rahmah");
  await user.keyboard("{Meta>}k{/Meta}");
  const input = await screen.findByRole("combobox", { name: "Cari halaman, chat atau perintah" });
  await user.type(input, "statis");
  await user.keyboard("{Enter}");
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/stats"));
  expect(screen.queryByRole("dialog", { name: "Perintah" })).toBeNull();
});

test("J and K walk the inbox, and E marks done then opens the next chat", async () => {
  const user = userEvent.setup();
  render(<App />);
  await screen.findByText("Bu Rahmah");
  await user.keyboard("j");
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/chat/1"));
  await screen.findByText("Masih, Bu");
  await user.keyboard("j");
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/chat/2"));
  await user.keyboard("k");
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/chat/1"));
  await screen.findByRole("button", { name: "Selesai" });
  await user.keyboard("e");
  await waitFor(() => expect(calls.find((c) => c.path.endsWith("/chats/1/state"))?.body).toEqual({ state: "done" }));
  await waitFor(() => expect(location.pathname).toBe("/app/vorneo/chat/2"));
});

test("after a click on a row, H still opens Tunda even when the chat name starts with H", async () => {
  const user = userEvent.setup();
  current = chat({ savedName: "Hendra" });
  render(<App />);
  await user.click(await screen.findByText("Hendra"));
  await screen.findByText("Masih, Bu");
  await screen.findByRole("button", { name: "Selesai" });
  await waitFor(() => expect(document.activeElement?.closest('[role="listbox"]')).toBeNull());
  await user.keyboard("h");
  await screen.findByRole("menuitem", { name: /Besok pagi/ });
});

test("with room beside the thread the info panel sits next to the chat and remembers being closed", async () => {
  const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(1200);
  localStorage.removeItem("wa-hub:info");
  try {
    history.replaceState(null, "", "/app/vorneo/chat/1");
    render(<App />);
    await screen.findByText("Masih, Bu");
    expect(await screen.findByRole("complementary", { name: "Info kontak" })).toBeTruthy();
    const close = await agent.act({ steps: [{ ref: "Info chat", action: "press" }] });
    expect(close.ok, close.error?.message).toBe(true);
    await waitFor(() => expect(screen.queryByRole("complementary", { name: "Info kontak" })).toBeNull());
    expect(localStorage.getItem("wa-hub:info")).toBe("0");
  } finally {
    width.mockRestore();
    localStorage.removeItem("wa-hub:info");
  }
});

test("without room the info panel takes the chat's place, with no overlay, and goes back to it", async () => {
  const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(560);
  const user = userEvent.setup();
  try {
    history.replaceState(null, "", "/app/vorneo/chat/1");
    render(<App />);
    await screen.findByText("Masih, Bu");
    // Closed until asked, even though it's remembered open beside a wider thread.
    expect(screen.queryByRole("complementary", { name: "Info kontak" })).toBeNull();
    const toggle = screen.getByRole("button", { name: "Info chat" });
    await user.click(toggle);
    expect(await screen.findByRole("complementary", { name: "Info kontak" })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByRole("log").closest(".hidden")).toBeTruthy();
    // Focus follows into the panel, and E can't mark a chat that's off screen.
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Kembali ke chat" })));
    expect(screen.queryByRole("button", { name: "Selesai" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Kembali ke chat" }));
    await waitFor(() => expect(screen.queryByRole("complementary", { name: "Info kontak" })).toBeNull());
    expect(screen.getByRole("log").closest(".hidden")).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(toggle));

    // Escape goes back too.
    await user.click(toggle);
    await screen.findByRole("complementary", { name: "Info kontak" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("complementary", { name: "Info kontak" })).toBeNull());
  } finally {
    width.mockRestore();
  }
});

test("growing past the room it needs, the panel moves from the chat's place to beside it", async () => {
  let px = 560;
  const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => px);
  const observers: Array<(entries: ResizeObserverEntry[]) => void> = [];
  const RO = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class {
    constructor(cb: (entries: ResizeObserverEntry[]) => void) {
      observers.push(cb);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
  localStorage.removeItem("wa-hub:info");
  try {
    history.replaceState(null, "", "/app/vorneo/chat/1");
    render(<App />);
    await screen.findByText("Masih, Bu");
    await userEvent.setup().click(screen.getByRole("button", { name: "Info chat" }));
    await screen.findByRole("button", { name: "Kembali ke chat" });
    px = 1200;
    act(() => observers.forEach((cb) => cb([])));
    // Beside the chat now: the chat is back, and the panel closes with an X.
    await screen.findByRole("button", { name: "Tutup panel" });
    expect(screen.getByRole("log").closest(".hidden")).toBeNull();
    expect(screen.getByRole("complementary", { name: "Info kontak" })).toBeTruthy();
  } finally {
    globalThis.ResizeObserver = RO;
    width.mockRestore();
  }
});
