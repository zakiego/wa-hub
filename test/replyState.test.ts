import assert from "node:assert/strict";
import { it } from "node:test";
import { deriveReplyState } from "../src/ingest/replyState.ts";

const none = { first: null, last: null, count: 0 };

it("nothing pending means answered, and the triage state is kept", () => {
  assert.deepEqual(deriveReplyState({ kind: "dm", state: "snoozed", stateAt: 1, pending: none }), {
    awaitingSince: null,
    needsReply: 0,
    unansweredCount: 0,
    state: "snoozed",
  });
});

it("pending inbound waits since the first of it", () => {
  const r = deriveReplyState({ kind: "dm", state: "open", stateAt: null, pending: { first: 10, last: 30, count: 3 } });
  assert.equal(r.awaitingSince, 10);
  assert.equal(r.needsReply, 1);
  assert.equal(r.unansweredCount, 3);
});

it("groups never wait", () => {
  const r = deriveReplyState({ kind: "group", state: "open", stateAt: null, pending: { first: 10, last: 30, count: 3 } });
  assert.equal(r.needsReply, 0);
});

it("done reopens only for a message sent after it was marked", () => {
  const pending = { first: 10, last: 30, count: 2 };
  assert.equal(deriveReplyState({ kind: "dm", state: "done", stateAt: 40, pending }).state, "done");
  assert.equal(deriveReplyState({ kind: "dm", state: "done", stateAt: 20, pending }).state, "open");
});
