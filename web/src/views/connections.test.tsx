import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { beforeEach, expect, test, vi } from "vitest";
import { App } from "../app.tsx";
import type { Connection } from "../lib/types.ts";
import { account, mockApi, NOW, status } from "../test/fixtures.ts";

let approve = false;
const agent = createAgent({ allow: (step) => !step.confirm || approve });

let conns: Connection[];
let calls: ReturnType<typeof mockApi>;

function setup(connections: () => unknown) {
  calls = mockApi({
    "GET /accounts": () => ({ accounts: [account(), account({ id: "personal", label: "Personal" })], now: NOW }),
    "GET /accounts/vorneo/status": () => status,
    "GET /connections": connections,
    "DELETE /connections/g1": () => {
      conns = [];
      return { ok: true };
    },
  });
  history.replaceState(null, "", "/app/vorneo/connections");
}

beforeEach(() => {
  approve = false;
  conns = [{ id: "g1", client: "Claude", email: "zaki@example.com", host: "claude.ai", accounts: ["vorneo", "personal"], scopes: ["read"], createdAt: NOW, lastUsedAt: null }];
});

test("lists MCP connections and an agent can revoke one after confirming", async () => {
  setup(() => ({ connections: conns, mcpUrl: "https://wa-hub.example/mcp" }));
  render(<App />);
  await screen.findByText("claude.ai");
  expect(screen.getByText("https://wa-hub.example/mcp")).toBeTruthy();
  expect(screen.getByText("· belum dipakai")).toBeTruthy();

  const open = await agent.act({ steps: [{ ref: "Cabut Claude", action: "press" }] });
  expect(open.ok, open.error?.message).toBe(true);
  await screen.findByText("Cabut akses Claude?");

  const confirm = { steps: [{ ref: "Cabut akses Claude?", action: "press", args: ["Cabut"] }] };
  expect((await agent.act(confirm)).ok).toBe(false);
  expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  approve = true;
  const done = await agent.act(confirm);
  expect(done.ok, JSON.stringify(done.error)).toBe(true);
  await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path === "/connections/g1")).toBe(true));
  await screen.findByText("Belum ada aplikasi terhubung");
});

test("the copy button copies the MCP URL", async () => {
  const writeText = vi.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  setup(() => ({ connections: [], mcpUrl: "https://wa-hub.example/mcp" }));
  render(<App />);
  await screen.findByText("Belum ada aplikasi terhubung");
  const res = await agent.act({ steps: [{ ref: "Salin URL MCP", action: "press" }] });
  expect(res.ok, res.error?.message).toBe(true);
  expect(writeText).toHaveBeenCalledWith("https://wa-hub.example/mcp");
  await screen.findByText("URL tersalin");
});

test("says so when the server has no connections to manage", async () => {
  history.replaceState(null, "", "/app/vorneo/connections");
  calls = mockApi({
    "GET /accounts": () => ({ accounts: [account()], now: NOW }),
    "GET /connections": () => new Response(JSON.stringify({ error: "OAuth is not configured" }), { status: 503 }),
  });
  render(<App />);
  await screen.findByText("Koneksi belum diaktifkan di server ini");
});

test("a key reads only until send is switched on, and switching it on asks first", async () => {
  let scopes = ["read"];
  history.replaceState(null, "", "/app/vorneo/connections?tab=keys");
  const routes = {
    "GET /accounts": () => ({ accounts: [account()], now: NOW }),
    "GET /connections": () => ({ connections: [], mcpUrl: "https://wa-hub.example/mcp", keys: [{ id: "k1", name: "palui", accounts: ["vorneo"], scopes, createdBy: "z", createdAt: NOW, lastUsedAt: null }], servers: [] }),
    "PATCH /keys/k1": (_u: URL, init: RequestInit | undefined) => {
      scopes = (JSON.parse(String(init?.body)) as { send: boolean }).send ? ["read", "send"] : ["read"];
      return { ok: true };
    },
  };
  calls = mockApi(routes);
  render(<App />);
  const toggle = await screen.findByRole("switch", { name: "Boleh kirim: palui" });
  expect(toggle.getAttribute("aria-checked")).toBe("false");

  fireEvent.click(toggle);
  await screen.findByText("Izinkan palui mengirim pesan?");
  expect(calls.some((c) => c.method === "PATCH")).toBe(false);

  approve = true;
  const yes = await agent.act({ steps: [{ ref: "Izinkan palui mengirim pesan?", action: "press", args: ["Izinkan"] }] });
  expect(yes.ok, JSON.stringify(yes.error)).toBe(true);
  await waitFor(() => expect(calls.find((c) => c.method === "PATCH")?.body).toEqual({ send: true }));
  await waitFor(() => expect(screen.getByRole("switch", { name: "Boleh kirim: palui" }).getAttribute("aria-checked")).toBe("true"));
});
