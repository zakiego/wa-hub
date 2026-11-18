/**
 * On-demand media (ADR 0005, policy `on-demand`): a file waits as `deferred`, with
 * its source kept, until someone opens it. Asking moves it to the front of the
 * ingest process's media queue (priority 0), which polls for due items, so the
 * bytes land within about half a minute while the CDN link still works.
 */
import type { Sql } from "./db.ts";

export type MediaStatus = "deferred" | "pending" | "expired" | "stored" | "placeholder" | "failed";

/** Queues a deferred file and returns the status it has after asking. Null when it doesn't exist. */
export async function requestMedia(db: Sql, mediaId: number): Promise<MediaStatus | null> {
  await db.run("UPDATE media SET status = 'pending', priority = 0, next_attempt_at = 0 WHERE id = ? AND status = 'deferred'", [mediaId]);
  const row = await db.get<{ status: string }>("SELECT status FROM media WHERE id = ?", [mediaId]);
  return row ? (row.status as MediaStatus) : null;
}
