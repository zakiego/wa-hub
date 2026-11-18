/**
 * JSON that survives Buffers and Uint8Arrays, in the same `{ type: "Buffer", data:
 * "<base64>" }` shape as Baileys' BufferJSON, so a stored message can be handed back
 * to Baileys (media keys) after a round trip through SQLite.
 */
export function toJson(value: unknown): string {
  return JSON.stringify(value, (_key, v) => {
    if (v instanceof Uint8Array) return { type: "Buffer", data: Buffer.from(v).toString("base64") };
    if (v && typeof v === "object" && v.type === "Buffer" && Array.isArray(v.data)) {
      return { type: "Buffer", data: Buffer.from(v.data).toString("base64") };
    }
    if (typeof v === "bigint") return Number(v);
    return v;
  });
}

export function fromJson<T = unknown>(text: string): T {
  return JSON.parse(text, (_key, v) => {
    if (v && typeof v === "object" && v.type === "Buffer" && typeof v.data === "string") {
      return Buffer.from(v.data, "base64");
    }
    return v;
  }) as T;
}
