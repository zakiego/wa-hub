/**
 * One pace for every request this account makes on its own (the history backfill,
 * and whatever background lookup comes next), so together they look like a person
 * using WhatsApp Web, not a script. Speed doesn't matter; not being flagged does.
 *
 * - A random gap between requests, never a fixed interval.
 * - A longer break after a random run of requests.
 * - Caps per hour and per day, for the whole account.
 * - Nothing at night (the account's quiet hours), and the morning start drifts a little.
 *
 * Shared by every loop in the ingest process: each asks `wait()` before a request
 * and calls `sent()` right as it makes one.
 */
import { offsetMs } from "../shared/tz.ts";

export const MINUTE = 60_000;
export const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

export type PaceOptions = {
  minGapMs: number;
  maxGapMs: number;
  /** A break comes after this many requests, picked fresh each time. */
  burstMin: number;
  burstMax: number;
  breakMinMs: number;
  breakMaxMs: number;
  perHour: number;
  perDay: number;
  /** Quiet hours in the account's zone: from `quietFrom` o'clock to `quietUntil` o'clock. */
  quietFrom: number;
  quietUntil: number;
  /** The account's IANA zone (ADR 0005). */
  timezone: string;
  /** How far past `quietUntil` the morning start may drift. */
  morningJitterMs: number;
  random: () => number;
};

export const DEFAULT_PACE: Omit<PaceOptions, "random"> = {
  minGapMs: 40_000,
  maxGapMs: 100_000,
  burstMin: 15,
  burstMax: 25,
  breakMinMs: 10 * MINUTE,
  breakMaxMs: 20 * MINUTE,
  perHour: 40,
  perDay: 400,
  quietFrom: 23,
  quietUntil: 6,
  timezone: "Asia/Makassar",
  morningJitterMs: 30 * MINUTE,
};

export class Pacer {
  private readonly o: PaceOptions;
  /** Times of requests in the last day, oldest first. */
  private log: number[] = [];
  private nextAt = 0;
  private untilBreak: number;
  /** The drifted end of tonight's quiet hours, fixed once per night. */
  private morning: number | null = null;

  constructor(opts: Partial<PaceOptions> = {}) {
    this.o = { ...DEFAULT_PACE, random: Math.random, ...opts };
    this.untilBreak = this.between(this.o.burstMin, this.o.burstMax + 1);
  }

  private between(min: number, max: number): number {
    return Math.floor(min + this.o.random() * (max - min));
  }

  /** Milliseconds until the next request may go; 0 means now. */
  wait(now: number): number {
    const quiet = this.quietLeft(now);
    if (quiet > 0) return quiet;
    if (this.nextAt > now) return this.nextAt - now;
    this.log = this.log.filter((t) => t > now - DAY);
    if (this.log.length >= this.o.perDay) return this.log[0]! + DAY - now;
    const lastHour = this.log.filter((t) => t > now - HOUR);
    if (lastHour.length >= this.o.perHour) return lastHour[0]! + HOUR - now;
    return 0;
  }

  /** Records a request made at `now` and sets the gap (or break) before the next. */
  sent(now: number) {
    this.log.push(now);
    let gap = this.between(this.o.minGapMs, this.o.maxGapMs);
    this.untilBreak--;
    if (this.untilBreak <= 0) {
      gap += this.between(this.o.breakMinMs, this.o.breakMaxMs);
      this.untilBreak = this.between(this.o.burstMin, this.o.burstMax + 1);
    }
    this.nextAt = now + gap;
  }

  /** Requests made in the hour before `now`, for logs and tests. */
  inLastHour(now: number): number {
    return this.log.filter((t) => t > now - HOUR).length;
  }

  private quietLeft(now: number): number {
    if (this.morning != null && now < this.morning) return this.morning - now;
    this.morning = null;
    const t = (((now + offsetMs(this.o.timezone, now)) % DAY) + DAY) % DAY;
    const from = this.o.quietFrom * HOUR;
    const until = this.o.quietUntil * HOUR;
    let left = 0;
    if (from > until ? t >= from || t < until : t >= from && t < until) {
      left = t < until ? until - t : DAY - t + until;
    }
    if (left === 0) return 0;
    this.morning = now + left + this.between(0, this.o.morningJitterMs);
    return this.morning - now;
  }
}
