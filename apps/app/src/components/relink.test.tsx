import { render, screen, waitFor } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { beforeEach, expect, test, vi } from "vitest";
import { App } from "../app.tsx";
import type { PairRequest, PairState, Status } from "../lib/types.ts";
import { account, mockApi, NOW, status } from "../test/fixtures.ts";

const agent = createAgent();

let pair: PairRequest | null;
let relinkable: boolean;
let health: Status["health"];
let calls: ReturnType<typeof mockApi>;
let postAnswer: () => unknown;

function request(o: Partial<PairRequest> = {}): PairRequest {
  return { id: "r1", status: "requested", phone: "6280000000001", code: null, codeAt: null, codeExpiresAt: null, detail: null, actor: "zaki@example.com", createdAt: Date.now(), expiresAt: Date.now() + 600_000, updatedAt: Date.now(), ...o };
}

function setup() {
  calls = mockApi({
    "GET /accounts": () => ({ accounts: [account()], now: NOW }),
    "GET /accounts/vorneo/status": () => ({ ...status, health }),
    "GET /accounts/vorneo/pair": (): PairState => ({ pair, relinkable, socket: health.socket, previous: "6280000000001", now: Date.now() }),
    "POST /accounts/vorneo/pair": () => postAnswer(),
    "DELETE /accounts/vorneo/pair": () => {
      pair = pair && { ...pair, status: "cancelled", phone: null };
      return { ok: true };
    },
  });
  history.replaceState(null, "", "/app/vorneo/status");
  render(<App />);
}

beforeEach(() => {
  pair = null;
  relinkable = true;
  health = status.health;
  postAnswer = () => {
    pair = request();
    return { pair, now: NOW };
  };
});

const act = async (...steps: Array<{ ref: string; action: string; args?: unknown[] }>) => {
  const res = await agent.act({ steps });
  expect(res.ok, JSON.stringify(res.error)).toBe(true);
};

test("an agent relinks a parked account: number, code, then connected", async () => {
  const writeText = vi.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  setup();
  await screen.findByRole("button", { name: "Tautkan ulang" });
  await act({ ref: "Tautkan ulang", action: "press" });
  // Prefilled with the archive's number, as people read it.
  expect((screen.getByLabelText("Nomor WhatsApp") as HTMLInputElement).value).toBe("+62 800-0000-0001");
  await act({ ref: "Nomor WhatsApp", action: "setValue", args: ["0800-0000-0001"] }, { ref: "Minta kode", action: "press" });
  await waitFor(() => expect(calls.find((c) => c.method === "POST")?.body).toEqual({ phone: "6280000000001", newNumber: false }));
  await screen.findByText("Meminta kode…", { selector: "p, p *" });
  expect(screen.queryByRole("button", { name: "Minta kode baru" })).toBeNull();

  pair = request({ status: "code", code: "WZ7K-3QPA", codeAt: Date.now(), codeExpiresAt: Date.now() + 60_000 });
  await screen.findByText("Kode penautan WZ7K-3QPA", undefined, { timeout: 4_000 });
  expect(screen.getByText(/^Berlaku (1:00|0:5\d)$/)).toBeTruthy();
  expect(screen.getByText("Tautkan dengan nomor telepon")).toBeTruthy();
  await act({ ref: "Salin kode", action: "press" });
  expect(writeText).toHaveBeenCalledWith("WZ7K3QPA");

  pair = request({ status: "paired", phone: null, code: null });
  health = { ...status.health, ok: true, socket: "open", detail: null };
  await screen.findByText("Tersambung lagi", undefined, { timeout: 4_000 });
  await screen.findAllByText("Tersambung");
  expect(screen.queryByText("Kode penautan")).toBeNull();
}, 15_000);

test("a different number needs saying so, and the server's refusal shows on the field", async () => {
  postAnswer = () => new Response(JSON.stringify({ error: "account personal already uses this number", code: "number_in_use" }), { status: 409 });
  setup();
  await screen.findByRole("button", { name: "Tautkan ulang" });
  await act({ ref: "Tautkan ulang", action: "press" });
  await act({ ref: "Nomor WhatsApp", action: "setValue", args: ["+62 851 2345 6789"] });
  await screen.findByText("Beda dengan nomor arsip ini, +62 800-0000-0001");
  await act({ ref: "Tautkan nomor baru", action: "press" });
  await screen.findByText("Nomor ini sudah ditambahkan");
  expect(calls.find((c) => c.method === "POST")?.body).toEqual({ phone: "6285123456789", newNumber: true });

  await act({ ref: "Nomor WhatsApp", action: "setValue", args: ["halo"] }, { ref: "Minta kode", action: "press" });
  await screen.findByText("Tulis nomor seperti 0851-2345-6789");
  expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
});

test("a new code and cancel act on the request in flight", async () => {
  pair = request({ status: "code", code: "WZ7K-3QPA", codeAt: Date.now() - 61_000, codeExpiresAt: Date.now() - 1_000 });
  setup();
  await screen.findByText("Kode kedaluwarsa");
  await act({ ref: "Minta kode baru", action: "press" });
  await waitFor(() => expect(calls.find((c) => c.method === "POST")?.body).toEqual({ phone: "6280000000001", newNumber: true }));
  await act({ ref: "Batal", action: "press" });
  await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path === "/accounts/vorneo/pair?id=r1")).toBe(true));
  await screen.findByRole("button", { name: "Tautkan ulang" });
});

test("an ingest that doesn't take the request says so", async () => {
  pair = request({ createdAt: Date.now() - 21_000 });
  setup();
  await screen.findByText("Server belum menjawab. Coba lagi sebentar");
});

test("no relink offer for a park a pairing doesn't fix, and no request at all while open", async () => {
  relinkable = false;
  setup();
  await waitFor(() => expect(calls.some((c) => c.path === "/accounts/vorneo/pair")).toBe(true));
  expect((await screen.findAllByText("Perlu ditautkan")).length).toBeGreaterThan(0);
  expect(screen.queryByRole("button", { name: "Tautkan ulang" })).toBeNull();
});

test("an open socket never asks for the pair state", async () => {
  health = { ...status.health, ok: true, socket: "open", detail: null };
  setup();
  await screen.findAllByText("Tersambung");
  expect(calls.some((c) => c.path.startsWith("/accounts/vorneo/pair"))).toBe(false);
});
