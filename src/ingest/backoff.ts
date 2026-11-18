/**
 * When to reconnect, and when to stop trying. A storm of reconnects after a
 * protocol change looks like a bot to WhatsApp, so the socket backs off from 5 s
 * to 10 min with full jitter, and never dials more than MAX_PER_HOUR times in any
 * rolling hour.
 */
export const BASE_MS = 5_000;
export const CAP_MS = 10 * 60_000;
export const MAX_PER_HOUR = 6;
/** A connection that stayed open this long resets the backoff. */
export const STABLE_MS = 10 * 60_000;

/** Disconnect codes that mean "a person has to act": park instead of redialing. */
export const PARK_CODES: Record<number, string> = {
  401: "logged out: the phone unlinked this device",
  403: "forbidden: the account may be restricted or banned",
  440: "replaced: another session took over this device",
  463: "temporarily restricted by WhatsApp (463)",
};

export class Backoff {
  private attempt = 0;
  private dials: number[] = [];
  private readonly random: () => number;

  constructor(random: () => number = Math.random) {
    this.random = random;
  }

  /** Called when the socket opened; a long-lived connection earns a fresh start. */
  opened(openedAt: number, closedAt: number) {
    if (closedAt - openedAt >= STABLE_MS) this.attempt = 0;
  }

  /** Milliseconds to wait before the next dial, from `now`. */
  next(now: number): number {
    const exp = Math.min(CAP_MS, BASE_MS * 2 ** this.attempt);
    this.attempt++;
    // Full jitter, but never under the base: a burst of closes still waits.
    let wait = Math.max(BASE_MS, Math.floor(this.random() * exp));
    this.dials = this.dials.filter((t) => t > now - 3_600_000);
    if (this.dials.length >= MAX_PER_HOUR) {
      const oldest = this.dials[0]!;
      wait = Math.max(wait, oldest + 3_600_000 - now);
    }
    this.dials.push(now + wait);
    return wait;
  }
}
