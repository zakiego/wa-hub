/**
 * Whether a chat waits for a reply, derived from its messages rather than nudged
 * per event. Echoes and inbound arrive out of order, and history replays months of
 * both at once, so the only order that counts is `sent_at`:
 *
 * - The latest outbound of any kind (a reply typed on the phone, on WhatsApp Web,
 *   a reaction by the business) answers everything sent before it.
 * - Inbound that counts (not a reaction, not a system stub, not revoked) sent after
 *   that outbound is what's waiting. `awaiting_since` is the first of it.
 * - Groups never wait.
 * - `done` reopens when an inbound arrives that was sent after it was marked done.
 *   An old message arriving late (history) doesn't reopen it. `snoozed` stays: the
 *   inbox shows it again when the snooze runs out.
 *
 * Marking done or snoozed changes `state` only, never the derived columns.
 */
export type ReplyInputs = {
  kind: "dm" | "group";
  state: "open" | "snoozed" | "done";
  stateAt: number | null;
  /** Pending inbound after the latest outbound: first and last sent_at, and how many. */
  pending: { first: number | null; last: number | null; count: number };
};

export type ReplyState = {
  awaitingSince: number | null;
  needsReply: 0 | 1;
  unansweredCount: number;
  state: "open" | "snoozed" | "done";
};

export function deriveReplyState(i: ReplyInputs): ReplyState {
  if (i.kind === "group" || i.pending.count === 0 || i.pending.first == null) {
    return { awaitingSince: null, needsReply: 0, unansweredCount: 0, state: i.state };
  }
  const reopen = i.state === "done" && i.pending.last != null && i.pending.last > (i.stateAt ?? 0);
  return {
    awaitingSince: i.pending.first,
    needsReply: 1,
    unansweredCount: i.pending.count,
    state: reopen ? "open" : i.state,
  };
}
