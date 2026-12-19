import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createAgent } from "@ui-sdk/react/agent";
import { beforeEach, expect, test } from "vitest";
import { App } from "../app.tsx";
import type { Account, AccountPolicy, PairRequest, PairState } from "../lib/types.ts";
import { account, mockApi, NOW } from "../test/fixtures.ts";

const agent = createAgent({ allow: () => true });

let list: Account[];
let pair: PairRequest | null;
let relinkable: boolean;
let socket: string;
let calls: ReturnType<typeof mockApi>;

const added = (): Account => ({ ...account(), id: "toko", label: "Toko", health: { ...account().health, ok: false, socket: "parked" }, counts: null });

function setup(path: string) {
  calls = mockApi({
    "GET /accounts": () => ({ accounts: list, now: NOW }),
    "POST /accounts": () => {
      const a = added();
      list = [...list, a];
      return { account: a };
    },
    "DELETE /accounts/toko": () => {
      list = list.filter((a) => a.id !== "toko");
      return { ok: true };
    },
    "GET /accounts/toko/pair": (): PairState => ({ pair, relinkable, socket, previous: null, now: Date.now() }),
    "POST /accounts/toko/pair": () => {
      pair = { id: "r1", status: "code", phone: "6280000000002", code: "WZ7K-3QPA", codeAt: Date.now(), codeExpiresAt: Date.now() + 60_000, detail: null, actor: "dev@local", createdAt: Date.now(), expiresAt: Date.now() + 600_000, updatedAt: Date.now() };
      return { pair, now: NOW };
    },
    "GET /accounts/[^/]+/(chats|status|stats).*": () => ({ chats: [], nextCursor: null, counts: { unanswered: 0, snoozed: 0, all: 0 }, now: NOW }),
  });
  history.replaceState(null, "", path);
  render(<App />);
}

const act = async (...steps: Array<{ ref: string; action: string; args?: unknown[] }>) => {
  const res = await agent.act({ steps });
  expect(res.ok, JSON.stringify(res.error)).toBe(true);
};

// The sidebar and the Nomor page each have a Tambah nomor button; either opens the same dialog.
const openAdd = async () => userEvent.setup().click(screen.getAllByRole("button", { name: "Tambah nomor" }).at(-1)!);

beforeEach(() => {
  list = [account()];
  pair = null;
  relinkable = true;
  socket = "parked";
});

test("a fresh wa-hub opens on the welcome screen and adds the first number, start to finish", async () => {
  list = [];
  setup("/app/");
  await screen.findByRole("heading", { name: "Tambah nomor pertama" });
  expect(screen.queryByRole("button", { name: "Batal" })).toBeNull();
  await act({ ref: "Nama", action: "setValue", args: ["Toko"] }, { ref: "Lanjut", action: "press" });
  await waitFor(() => expect(calls.find((c) => c.method === "POST" && c.path === "/accounts")?.body).toEqual({ label: "Toko", policy: { send: true } }));
  await screen.findByLabelText("Nomor WhatsApp");
  await act({ ref: "Nomor WhatsApp", action: "setValue", args: ["0800-0000-0002"] }, { ref: "Minta kode", action: "press" });
  await waitFor(() => expect(calls.find((c) => c.method === "POST" && c.path === "/accounts/toko/pair")?.body).toEqual({ phone: "6280000000002", newNumber: false }));
  await screen.findByText(/^Berlaku/);
  pair = { ...pair!, status: "paired" };
  await screen.findByText("Toko tersambung", undefined, { timeout: 4_000 });
  await act({ ref: "Buka inbox", action: "press" });
  await waitFor(() => expect(location.pathname).toBe("/app/toko/"));
});

test("the code can't be asked for until the new number's socket is ready", async () => {
  relinkable = false;
  socket = "connecting";
  setup("/app/vorneo/numbers");
  await screen.findByRole("list", { name: "Daftar nomor" });
  await openAdd();
  await screen.findByLabelText("Nama");
  await act({ ref: "Nama", action: "setValue", args: ["Toko"] }, { ref: "Lanjut", action: "press" });
  await screen.findByText("Menyiapkan koneksi…");
  expect((screen.getByRole("button", { name: "Minta kode" }) as HTMLButtonElement).disabled || screen.getByRole("button", { name: "Minta kode" }).getAttribute("aria-disabled") === "true").toBe(true);
});

test("an empty name stays on the first step", async () => {
  setup("/app/vorneo/numbers");
  await screen.findByRole("list", { name: "Daftar nomor" });
  await openAdd();
  await screen.findByLabelText("Nama");
  await act({ ref: "Lanjut", action: "press" });
  await screen.findByText("Tulis nama untuk nomor ini");
  expect(calls.some((c) => c.method === "POST")).toBe(false);
});

test("any number can be removed from the Nomor page after a confirm", async () => {
  list = [account(), added()];
  setup("/app/vorneo/numbers");
  await screen.findByRole("list", { name: "Daftar nomor" });
  expect(screen.getByRole("button", { name: "Hapus Vorneo" })).toBeTruthy();
  await act({ ref: "Hapus Toko", action: "press" });
  // The row's "Hapus Toko" button and the "Hapus Toko?" dialog match the same words, so press the dialog by its ref.
  const confirm = await waitFor(() => agent.snapshot().find((e) => e.label === "Hapus Toko?")!.ref);
  await act({ ref: confirm, action: "press", args: ["Hapus nomor"] });
  await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path === "/accounts/toko")).toBe(true));
});

test("a number's name and policy change from its settings", async () => {
  const policy: AccountPolicy = {
    timezone: "Asia/Makassar",
    businessHours: { open: 8, close: 21 },
    quietHours: { from: 23, until: 6 },
    media: "on-demand",
    skip: ["video"],
    groups: true,
    transcription: null,
    send: true,
  };
  const patches = mockApi({
    "GET /accounts": () => ({ accounts: list, now: NOW }),
    "GET /accounts/vorneo/settings": () => ({ account: { id: "vorneo", label: "Vorneo", policy } }),
    "PATCH /accounts/vorneo/settings": () => ({ account: { id: "vorneo", label: "Vorneo Properti", policy } }),
    "GET /accounts/[^/]+/(chats|status|stats).*": () => ({ chats: [], nextCursor: null, counts: { unanswered: 0, snoozed: 0, all: 0 }, now: NOW }),
  });
  history.replaceState(null, "", "/app/vorneo/numbers");
  render(<App />);
  await screen.findByRole("list", { name: "Daftar nomor" });
  await act({ ref: "Atur Vorneo", action: "press" });
  await screen.findByRole("heading", { name: "Atur nomor" });
  await waitFor(() => expect((screen.getByLabelText("Nama") as HTMLInputElement).value).toBe("Vorneo"));
  await act({ ref: "Nama", action: "setValue", args: ["Vorneo Properti"] });
  await userEvent.setup().click(screen.getByRole("switch", { name: "Simpan chat grup" }));
  await userEvent.setup().click(screen.getByRole("button", { name: "Simpan" }));
  await waitFor(() => {
    const body = patches.find((c) => c.method === "PATCH")?.body as { label: string; policy: AccountPolicy } | undefined;
    expect(body?.label).toBe("Vorneo Properti");
    expect(body?.policy.groups).toBe(false);
    expect(body?.policy.skip).toEqual(["video"]);
  });
});
