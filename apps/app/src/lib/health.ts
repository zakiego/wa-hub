import type { Account } from "./types.ts";

export type Tone = "ok" | "warn" | "bad";

/** A number's state in one word, the same on every screen. A parked socket waits for the phone, so it asks to be linked. */
export function healthOf(a: Pick<Account, "health">): { tone: Tone; label: string; parked: boolean } {
  if (a.health.ok) return { tone: "ok", label: "Tersambung", parked: false };
  if (a.health.socket === "parked") return { tone: "warn", label: "Perlu ditautkan", parked: true };
  if (a.health.error) return { tone: "bad", label: "Terputus", parked: false };
  return { tone: "warn", label: "Menyambung", parked: false };
}

export const healthTone = (a: Pick<Account, "health">): Tone => healthOf(a).tone;
