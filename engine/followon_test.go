package engine

import (
	"strings"
	"testing"
	"time"
)

// Tests for follow-on mode: once Claude has answered someone who addressed
// it, it keeps taking part in the discussion without being named every time,
// until the conversation goes quiet or Claude passes several times in a row.

// startDiscussion has sam address Claude in #general (where ambient mode is
// off) and waits for Claude's answer.
func startDiscussion(t *testing.T, h *harness) {
	t.Helper()
	h.eng.HandleMessage(msg("d1", "sam", "Claude, what should we play tonight?", false))
	h.clock.Advance(4 * time.Second)
	if len(h.chat.Sent()) != 1 {
		t.Fatalf("setup: Claude did not answer the direct question (sent %d)", len(h.chat.Sent()))
	}
}

// A follow-up that does not name Claude is still offered to Claude, as a
// follow-on rather than a direct address, and Claude's answer is posted.
func TestFollowOnAnswersWithoutName(t *testing.T) {
	h := newHarness(t, reply("Something cooperative, maybe."), nil)
	startDiscussion(t, h)

	h.clock.Advance(2 * time.Minute)
	h.eng.HandleMessage(msg("d2", "alex", "what about something shorter?", false))
	h.clock.Advance(4 * time.Second)

	calls := h.calls()
	if len(calls) != 2 {
		t.Fatalf("want 2 brain calls, got %d", len(calls))
	}
	if req := calls[1]; req.Direct || !req.FollowOn {
		t.Fatalf("follow-up turn: Direct=%v FollowOn=%v, want false and true", req.Direct, req.FollowOn)
	}
	if len(h.chat.Sent()) != 2 {
		t.Fatalf("follow-on answer not posted (sent %d)", len(h.chat.Sent()))
	}
}

// After FollowOnWindow of silence, Claude stops following.
func TestFollowOnEndsWhenQuiet(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	startDiscussion(t, h)

	h.clock.Advance(16 * time.Minute)
	h.eng.HandleMessage(msg("d2", "alex", "anyway, unrelated question", false))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("answered after the window closed: %d brain calls", n)
	}
}

// Activity keeps the window open even while Claude stays silent, but after
// FollowOnMaxSilent silent follow-on turns in a row Claude stops following.
func TestFollowOnExtendsThenStopsAfterSilences(t *testing.T) {
	h := newHarness(t, func(_ *harness, req Request, call int) (Reply, error) {
		if call == 1 {
			return Reply{Text: "How about a quiz?"}, nil
		}
		return Reply{Silent: true}, nil
	}, nil) // defaults: 15-minute window, 3 silences
	startDiscussion(t, h)

	// Messages 10 minutes apart: each is within 15 minutes of the last, so
	// the window stays open although Claude says nothing.
	for i, id := range []string{"f1", "f2", "f3"} {
		h.clock.Advance(10 * time.Minute)
		h.eng.HandleMessage(msg(id, "alex", "talking among ourselves", false))
		h.clock.Advance(4 * time.Second)
		if n := len(h.calls()); n != i+2 {
			t.Fatalf("after message %s: %d brain calls, want %d", id, n, i+2)
		}
	}
	// Three silences in a row: Claude has stepped back.
	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("f4", "alex", "still chatting", false))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 4 {
		t.Fatalf("still following after 3 silences: %d brain calls", n)
	}

	// Addressing Claude again starts a new discussion.
	h.eng.HandleMessage(msg("f5", "sam", "Claude, settle this for us", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 5 {
		t.Fatalf("direct address after stepping back: %d brain calls, want 5", n)
	}
}

// A reply from Claude resets the silence count.
func TestFollowOnReplyResetsSilences(t *testing.T) {
	h := newHarness(t, func(_ *harness, req Request, call int) (Reply, error) {
		if call == 1 || call == 4 {
			return Reply{Text: "answer"}, nil
		}
		return Reply{Silent: true}, nil
	}, nil)
	startDiscussion(t, h)

	for _, id := range []string{"r1", "r2", "r3", "r4", "r5"} {
		h.clock.Advance(time.Minute)
		h.eng.HandleMessage(msg(id, "alex", "hmm", false))
		h.clock.Advance(4 * time.Second)
	}
	// Calls 2 and 3 silent, 4 answers (reset), 5 and 6 silent: still following.
	if n := len(h.calls()); n != 6 {
		t.Fatalf("got %d brain calls, want 6", n)
	}
}

// An uninvited (ambient) remark does not start a follow-on window, so the
// ambient cooldown still applies.
func TestAmbientRemarkDoesNotStartFollowOn(t *testing.T) {
	h := newHarness(t, reply("Fun fact!"), nil)
	lounge := func(id string) Message {
		m := msg(id, "sam", "chatting", false)
		m.ChannelID = "lounge"
		return m
	}
	h.eng.HandleMessage(lounge("a1"))
	h.clock.Advance(5 * time.Second)
	h.eng.HandleMessage(lounge("a2"))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("got %d brain calls, want 1", n)
	}
}

// With FollowOnWindow zero, Claude answers only when addressed.
func TestFollowOnOff(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.FollowOnWindow = 0 })
	startDiscussion(t, h)
	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("d2", "alex", "and then?", false))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("follow-on with the window off: %d brain calls", n)
	}
}

// "forget" also ends following, and someone else's attempt at an owner
// command is not offered to Claude as a follow-on.
func TestFollowOnForgetAndCommands(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	startDiscussion(t, h)

	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("c1", "sam", "!disclaude pause", false)) // not the owner
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("command text offered as a follow-on: %d brain calls", n)
	}

	h.eng.HandleMessage(msg("c2", "fran", "!disclaude forget", false))
	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("c3", "alex", "and then?", false))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("still following after forget: %d brain calls", n)
	}
}

// The user turn tells Claude when it is following rather than addressed.
func TestRenderUserTurnFollowOn(t *testing.T) {
	out := RenderUserTurn(Request{Transcript: "[A #0000]: hi", SelfName: "Claude", FollowOn: true})
	if !strings.Contains(out, "taking part in this conversation") {
		t.Errorf("follow-on wording missing:\n%s", out)
	}
	out = RenderUserTurn(Request{Transcript: "[A #0000]: hi", SelfName: "Claude", FollowOn: true, Direct: true})
	if !strings.Contains(out, "addressed you") {
		t.Errorf("a direct address should take precedence:\n%s", out)
	}
}
