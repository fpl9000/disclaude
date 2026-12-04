package engine

import (
	"math"
	"testing"
	"time"
)

// Tests for the limits on follow-on mode added for review issue 7: a cap on
// follow-on replies per window, a share of the daily budget that follow-on
// turns may not spend, and the slower default pace per conversation.

// say posts a message, waits out the quiet period and returns how many
// brain calls there have been so far.
func say(h *harness, m Message) int {
	h.eng.HandleMessage(m)
	h.clock.Advance(4 * time.Second)
	return len(h.calls())
}

// After FollowOnMaxReplies follow-on replies, Claude stops following until
// someone addresses it directly; that address restarts both the window and
// the count.
func TestFollowOnStopsAfterMaxReplies(t *testing.T) {
	h := newHarness(t, reply("ok"), nil) // defaults: 4 follow-on replies
	startDiscussion(t, h)                // brain call 1, direct

	// Four follow-on messages a minute apart are each answered.
	for i, id := range []string{"f1", "f2", "f3", "f4"} {
		h.clock.Advance(time.Minute)
		if n := say(h, msg(id, "alex", "and another thing", false)); n != i+2 {
			t.Fatalf("follow-on %s: %d brain calls, want %d", id, n, i+2)
		}
	}
	if n := len(h.chat.Sent()); n != 5 {
		t.Fatalf("want 5 replies (1 direct + 4 follow-on), got %d", n)
	}

	// The fifth is not offered to Claude: it has stopped following.
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f5", "alex", "still going", false)); n != 5 {
		t.Fatalf("follow-on after the cap was offered to Claude (%d brain calls)", n)
	}

	// Addressing Claude directly starts following again with a fresh count.
	h.clock.Advance(time.Minute)
	if n := say(h, msg("d2", "sam", "@Claude any other ideas?", true)); n != 6 {
		t.Fatalf("direct address not answered (%d brain calls)", n)
	}
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f6", "alex", "go on", false)); n != 7 {
		t.Fatalf("follow-on after a new direct address not offered (%d brain calls)", n)
	}
	if req := h.calls()[6]; req.Direct || !req.FollowOn {
		t.Fatalf("turn 7: Direct=%v FollowOn=%v, want false and true", req.Direct, req.FollowOn)
	}
}

// A name mention during a follow-on window counts towards the cap: it is a
// soft address and does not restart the count the way an @mention does.
func TestNameMentionCountsTowardsFollowOnCap(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.FollowOnMaxReplies = 2 })
	startDiscussion(t, h)

	h.clock.Advance(time.Minute)
	say(h, msg("f1", "alex", "what does Claude think?", false)) // mention, follow-on reply 1
	h.clock.Advance(time.Minute)
	say(h, msg("f2", "alex", "ok, and then?", false)) // follow-on reply 2: cap reached
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f3", "alex", "hello?", false)); n != 3 {
		t.Fatalf("still following after the cap (%d brain calls)", n)
	}
}

// Zero turns the cap off.
func TestFollowOnMaxRepliesZeroMeansNoLimit(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.FollowOnMaxReplies = 0 })
	startDiscussion(t, h)
	for i := 0; i < 8; i++ {
		h.clock.Advance(time.Minute)
		say(h, msg("f"+string(rune('a'+i)), "alex", "more", false))
	}
	if n := len(h.chat.Sent()); n != 9 {
		t.Fatalf("want 9 replies with no cap, got %d", n)
	}
}

// Follow-on turns may not spend the reserve; direct addresses and name
// mentions may. The Brain of a follow-on turn is given only the budget above
// the reserve.
func TestFollowOnReserveKeepsBudgetForDirectQuestions(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{Text: "ok", CostUSD: 0.35}, nil
	}, nil) // defaults: $1.00 a day, 30% reserve
	startDiscussion(t, h) // spends $0.35; $0.65 left

	// A follow-on turn may still run: $0.65 left is above the $0.30
	// reserve. Its Brain may spend only the $0.35 above the reserve.
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f1", "alex", "and then?", false)); n != 2 {
		t.Fatalf("first follow-on not offered (%d brain calls)", n)
	}
	if b := h.calls()[1].BudgetUSD; math.Abs(b-0.35) > 1e-9 {
		t.Fatalf("follow-on turn's BudgetUSD = %v, want 0.35", b)
	}

	// $0.30 left: no more follow-on turns...
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f2", "alex", "anything else?", false)); n != 2 {
		t.Fatalf("follow-on turn ran inside the reserve (%d brain calls)", n)
	}
	if s := h.eng.Stats(); s.Limited != 1 {
		t.Fatalf("Limited = %d, want 1", s.Limited)
	}

	// ...but a name mention may use the reserve, with all of it as budget.
	h.clock.Advance(time.Minute)
	if n := say(h, msg("m1", "pat", "one last question for you, Claude", false)); n != 3 {
		t.Fatalf("name mention not answered from the reserve (%d brain calls)", n)
	}
	if b := h.calls()[2].BudgetUSD; math.Abs(b-0.30) > 1e-9 {
		t.Fatalf("mention turn's BudgetUSD = %v, want 0.30", b)
	}
}

// A direct address may use the reserve too.
func TestDirectAddressMayUseReserve(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{Text: "ok", CostUSD: 0.75}, nil
	}, nil)
	startDiscussion(t, h) // spends $0.75; $0.25 left, inside the reserve

	h.clock.Advance(time.Minute)
	if n := say(h, msg("f1", "alex", "and then?", false)); n != 1 {
		t.Fatalf("follow-on turn ran inside the reserve (%d brain calls)", n)
	}
	h.clock.Advance(time.Minute)
	if n := say(h, msg("d2", "pat", "@Claude quick one", true)); n != 2 {
		t.Fatalf("direct address not answered from the reserve (%d brain calls)", n)
	}
}

// With no reserve, follow-on turns may spend the whole budget.
func TestFollowOnReserveZero(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{Text: "ok", CostUSD: 0.75}, nil
	}, func(c *Config) { c.FollowOnReserve = 0 })
	startDiscussion(t, h)
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f1", "alex", "and then?", false)); n != 2 {
		t.Fatalf("follow-on turn withheld with no reserve (%d brain calls)", n)
	}
	if b := h.calls()[1].BudgetUSD; math.Abs(b-0.25) > 1e-9 {
		t.Fatalf("BudgetUSD = %v, want 0.25", b)
	}
}

// By default Claude replies at most three times a minute in one
// conversation.
func TestDefaultPaceIsThreeRepliesPerMinute(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	for i, who := range []string{"a", "b", "c", "d"} {
		h.clock.Advance(5 * time.Second)
		say(h, msg("q"+who, who, "@Claude question", true))
		want := i + 1
		if want > 3 {
			want = 3
		}
		if n := len(h.chat.Sent()); n != want {
			t.Fatalf("after question %d: %d replies, want %d", i+1, n, want)
		}
	}
}
