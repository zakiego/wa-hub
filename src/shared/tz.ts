/**
 * Time zone offsets for an account's policy (ADR 0005). Days, business hours and
 * quiet hours are local to the account. vorneo's zone, Asia/Makassar (WITA), has no
 * daylight saving, so its offset is a constant; a zone that has it gets the offset
 * in force at the moment asked.
 */
const formats = new Map<string, Intl.DateTimeFormat>();

function format(tz: string): Intl.DateTimeFormat {
  let f = formats.get(tz);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", {
      timeZone: tz,
      hourCycle: "h23",
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
      second: "numeric",
    });
    formats.set(tz, f);
  }
  return f;
}

/** Milliseconds to add to a UTC moment to get the wall clock in `tz` at that moment. */
export function offsetMs(tz: string, t: number): number {
  const parts: Record<string, number> = {};
  for (const p of format(tz).formatToParts(new Date(t))) {
    if (p.type !== "literal") parts[p.type] = Number(p.value);
  }
  const wall = Date.UTC(parts.year!, parts.month! - 1, parts.day!, parts.hour!, parts.minute!, parts.second!);
  return wall - Math.floor(t / 1000) * 1000;
}
