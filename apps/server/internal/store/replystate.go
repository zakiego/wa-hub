package store

// Reply state: whether a chat waits for a reply, derived from its messages
// rather than nudged per event. Ported from src/ingest/replyState.ts.
//
// Echoes and inbound arrive out of order, and history replays months of both
// at once, so the only order that counts is sent_at:
//
//   - The latest outbound of any kind answers everything sent before it.
//   - Inbound that counts (not a reaction, not a system stub, not revoked)
//     sent after that outbound is what's waiting. awaiting_since is the first.
//   - Groups never wait.
//   - done reopens when an inbound arrives that was sent after it was marked
//     done. An old message arriving late (history) doesn't reopen it.
//     snoozed stays: the inbox shows it again when the snooze runs out.
//
// Marking done or snoozed changes state only, never the derived columns.

// Pending is the inbound after the latest outbound: the first and last
// sent_at, and how many.
type Pending struct {
	First, Last *int64
	Count       int64
}

// Inputs is what Derive reads.
type Inputs struct {
	Kind    string // dm or group
	State   string // open, snoozed or done
	StateAt *int64
	Pending Pending
}

// State is the derived columns of a chat.
type State struct {
	AwaitingSince   *int64
	NeedsReply      int64
	UnansweredCount int64
	State           string
}

// Derive is deriveReplyState.
func Derive(in Inputs) State {
	if in.Kind == "group" || in.Pending.Count == 0 || in.Pending.First == nil {
		return State{State: in.State}
	}
	var stateAt int64
	if in.StateAt != nil {
		stateAt = *in.StateAt
	}
	reopen := in.State == "done" && in.Pending.Last != nil && *in.Pending.Last > stateAt
	state := in.State
	if reopen {
		state = "open"
	}
	first := *in.Pending.First
	return State{AwaitingSince: &first, NeedsReply: 1, UnansweredCount: in.Pending.Count, State: state}
}
