import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { createLocalStore, createLumbungStore, mediaKey, parseRange } from "../src/shared/objects.ts";
import { tempDir } from "./db.ts";

const KEY = mediaKey("vorneo", Date.parse("2026-11-13T01:00:00Z"), "d".repeat(64));
const BYTES = new Uint8Array(Array.from({ length: 100 }, (_, i) => i));
const bytesOf = async (res: Response) => [...new Uint8Array(await res.arrayBuffer())];

describe("local object store", () => {
  it("returns the whole object with its type, length and a quoted etag", async () => {
    const store = createLocalStore(tempDir());
    await store.put(KEY, BYTES, "image/jpeg");
    const res = await store.get(KEY);
    assert.equal(res.status, 200);
    assert.equal(res.headers.get("content-type"), "image/jpeg");
    assert.equal(res.headers.get("content-length"), "100");
    assert.match(res.headers.get("etag")!, /^"[0-9a-f]{32}"$/);
    assert.equal(res.headers.get("content-range"), null);
    assert.deepEqual(await bytesOf(res), [...BYTES]);
  });

  it("serves a single byte range as 206, in all three forms", async () => {
    const store = createLocalStore(tempDir());
    await store.put(KEY, BYTES, "audio/ogg");
    const cases: Array<[string, string, number[]]> = [
      ["bytes=10-14", "bytes 10-14/100", [10, 11, 12, 13, 14]],
      ["bytes=97-", "bytes 97-99/100", [97, 98, 99]],
      ["bytes=-2", "bytes 98-99/100", [98, 99]],
      ["bytes=95-500", "bytes 95-99/100", [95, 96, 97, 98, 99]],
    ];
    for (const [range, contentRange, want] of cases) {
      const res = await store.get(KEY, { range });
      assert.equal(res.status, 206, range);
      assert.equal(res.headers.get("content-range"), contentRange, range);
      assert.equal(res.headers.get("content-length"), String(want.length), range);
      assert.deepEqual(await bytesOf(res), want, range);
    }
  });

  it("refuses a range past the end, and ignores one it doesn't understand", async () => {
    const store = createLocalStore(tempDir());
    await store.put(KEY, BYTES, "audio/ogg");
    const past = await store.get(KEY, { range: "bytes=100-" });
    assert.equal(past.status, 416);
    assert.equal(past.headers.get("content-range"), "bytes */100");
    assert.equal((await store.get(KEY, { range: "bytes=0-1,5-6" })).status, 200);
    assert.equal((await store.get(KEY, { range: "items=0-1" })).status, 200);
    assert.equal(parseRange("bytes=-", 100), null);
    assert.equal(parseRange("bytes=-0", 100), "unsatisfiable");
  });

  it("answers 304 when the etag matches, and 404 for a missing key", async () => {
    const store = createLocalStore(tempDir());
    await store.put(KEY, BYTES, "image/jpeg");
    const etag = (await store.get(KEY)).headers.get("etag")!;
    for (const ifNoneMatch of [etag, `W/${etag}`, `"other", ${etag}`, "*"]) {
      const res = await store.get(KEY, { ifNoneMatch });
      assert.equal(res.status, 304, ifNoneMatch);
      assert.equal(res.headers.get("etag"), etag);
      assert.equal(await res.text(), "");
    }
    assert.equal((await store.get(KEY, { ifNoneMatch: '"other"' })).status, 200);
    assert.equal((await store.get(mediaKey("vorneo", 0, "e".repeat(64)))).status, 404);
  });

  it("keeps a key inside its folder", async () => {
    const store = createLocalStore(tempDir());
    await assert.rejects(store.put("../escape", "x", "text/plain"), /escapes the store/);
  });
});

describe("Lumbung object store", () => {
  it("puts and gets through the REST object API with the bearer", async () => {
    const seen: Array<{ url: string; method: string; headers: Record<string, string> }> = [];
    const fake = (async (url: string, init: RequestInit = {}) => {
      seen.push({ url, method: init.method ?? "GET", headers: { ...(init.headers as Record<string, string>) } });
      return new Response(init.method === "PUT" ? "{}" : "ok", { status: init.method === "PUT" ? 200 : 206 });
    }) as typeof fetch;
    const store = createLumbungStore({ url: "http://lumbung:4870/", bucket: "vorneo-wa", token: "t0k" }, fake);
    await store.put(KEY, new Uint8Array([1, 2, 3]), "image/jpeg");
    const res = await store.get(KEY, { range: "bytes=0-1", ifNoneMatch: '"x"' });
    assert.equal(res.status, 206);
    const url = `http://lumbung:4870/v1/buckets/vorneo-wa/object?key=${encodeURIComponent(KEY)}`;
    assert.deepEqual(seen, [
      {
        url,
        method: "PUT",
        headers: { authorization: "Bearer t0k", "content-type": "image/jpeg", "content-length": "3" },
      },
      { url, method: "GET", headers: { authorization: "Bearer t0k", range: "bytes=0-1", "if-none-match": '"x"' } },
    ]);
  });

  it("throws on a failed upload, so the media queue retries", async () => {
    const fake = (async () => new Response('{"code":"bucket_size_limit"}', { status: 507 })) as unknown as typeof fetch;
    const store = createLumbungStore({ url: "http://lumbung:4870", bucket: "vorneo-wa", token: "t0k" }, fake);
    await assert.rejects(store.put(KEY, "x", "text/plain"), /HTTP 507 .*bucket_size_limit/);
  });
});
