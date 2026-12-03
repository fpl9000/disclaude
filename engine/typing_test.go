package engine

import (
	"testing"
	"time"
)

// Tests for the typing indicator (review issue 6): it is shown only on
// direct turns, and it is always stopped when the turn ends.

// A direct turn that ends in silence shows typing and then stops it, so the
// indicator does not hang around.
func TestTypingStoppedAfterSilentDirectTurn(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) { return Reply{Silent: true}, nil }, nil)
	h.eng.HandleMessage(msg("m1", "sam", "@Claude thanks!", true))
	h.clock.Advance(4 * time.Second)
	if n := h.chat.TypingCount("general"); n != 1 {
		t.Fatalf("typing shown %d times on a direct turn, want 1", n)
	}
	if h.chat.TypingActive("general") {
		t.Fatal("typing indicator still running after a silent turn")
	}
}

// A follow-on turn shows no typing indicator: Claude often stays silent in
// those, and "Claude is typing" followed by nothing reads as a glitch.
func TestNoTypingOnFollowOnTurn(t *testing.T) {
	h := newHarness(t, func(_ *harness, _ Request, call int) (Reply, error) {
		if call == 1 {
			return Reply{Text: "How about a quiz?"}, nil
		}
		return Reply{Silent: true}, nil
	}, nil)
	startDiscussion(t, h) // one direct turn: one typing indication

	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("f1", "alex", "talking among ourselves", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 2 {
		t.Fatalf("follow-on turn did not run: %d brain calls", n)
	}
	if n := h.chat.TypingCount("general"); n != 1 {
		t.Fatalf("typing shown %d times, want 1 (the direct turn only)", n)
	}
}

// A name mention is not a direct address, so it shows no typing either.
func TestNoTypingOnNameMention(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) { return Reply{Silent: true}, nil }, nil)
	h.eng.HandleMessage(msg("n1", "sam", "I tried Claude Code yesterday", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("name mention not offered: %d brain calls", n)
	}
	if n := h.chat.TypingCount("general"); n != 0 {
		t.Fatalf("typing shown %d times on a name mention, want 0", n)
	}
}
