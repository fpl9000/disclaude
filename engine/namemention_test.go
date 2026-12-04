package engine

import (
	"strings"
	"testing"
	"time"
)

// Tests for the soft name address (review issue 5): using Claude's name as a
// word, without an @mention, a reply or a DM, offers the message to Claude as
// a mention, not a question, and never starts follow-on mode by itself.

// A message that only names Claude reaches the brain marked Mentioned, not
// Direct, and the user turn tells Claude it may only be talked about.
func TestNameMentionIsSoft(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) { return Reply{Silent: true}, nil }, nil)
	h.eng.HandleMessage(msg("n1", "sam", "I tried Claude Code on that repo yesterday", false))
	h.clock.Advance(4 * time.Second)

	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("want 1 brain call, got %d", len(calls))
	}
	req := calls[0]
	if req.Direct || !req.Mentioned || req.FollowOn {
		t.Fatalf("Direct=%v Mentioned=%v FollowOn=%v, want false, true, false", req.Direct, req.Mentioned, req.FollowOn)
	}
	if out := RenderUserTurn(req); !strings.Contains(out, "only talking about you") {
		t.Fatalf("user turn does not say Claude may only be talked about:\n%s", out)
	}
	if n := len(h.chat.Sent()); n != 0 {
		t.Fatalf("silent turn posted %d messages", n)
	}
}

// Claude may answer a name mention, but that answer does not start
// following: a later message that does not name Claude is not offered.
func TestNameMentionDoesNotStartFollowing(t *testing.T) {
	h := newHarness(t, reply("Ha, it is handy."), nil)
	h.eng.HandleMessage(msg("n1", "sam", "you'd like Claude Code, Claude", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.chat.Sent()); n != 1 {
		t.Fatalf("answer to the name mention not posted (sent %d)", n)
	}

	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("n2", "alex", "anyway, lunch?", false))
	h.clock.Advance(time.Minute)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("chatter after a name-mention reply was offered to Claude: %d brain calls", n)
	}
}

// While Claude is following, a name mention is both a mention and a
// follow-on trigger, so replying to it keeps the window open.
func TestNameMentionWhileFollowing(t *testing.T) {
	h := newHarness(t, reply("Sure."), nil)
	startDiscussion(t, h)

	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("n1", "alex", "what does Claude think?", false))
	h.clock.Advance(4 * time.Second)
	calls := h.calls()
	if len(calls) != 2 {
		t.Fatalf("want 2 brain calls, got %d", len(calls))
	}
	if req := calls[1]; req.Direct || !req.Mentioned || !req.FollowOn {
		t.Fatalf("Direct=%v Mentioned=%v FollowOn=%v, want false, true, true", req.Direct, req.Mentioned, req.FollowOn)
	}

	// 14 minutes after Claude's last reply the window is still open.
	h.clock.Advance(14 * time.Minute)
	h.eng.HandleMessage(msg("n2", "sam", "and another thing", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 3 {
		t.Fatalf("window did not stay open after the reply to a mention: %d brain calls", n)
	}
}

// Name mentions are charged to the sender's per-user limit, like direct
// addresses, so naming Claude over and over cannot run up turns.
func TestNameMentionUsesPerUserLimit(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) { return Reply{Silent: true}, nil },
		func(c *Config) { c.UserAddressesPerWindow = 2 })
	for _, id := range []string{"n1", "n2", "n3"} {
		h.eng.HandleMessage(msg(id, "sam", "Claude Code again", false))
		h.clock.Advance(4 * time.Second)
	}
	if n := len(h.calls()); n != 2 {
		t.Fatalf("want 2 brain calls under a limit of 2, got %d", n)
	}
}

// Calling Claude by name at the start of a message, as one would a person
// in a group chat, is a direct address: the turn is direct, shows typing,
// and Claude's answer starts following the discussion.
func TestOpeningWithNameIsDirect(t *testing.T) {
	h := newHarness(t, reply("A quiz, maybe?"), nil)
	h.eng.HandleMessage(msg("o1", "sam", "Hey Claude, what should we play tonight?", false))
	h.clock.Advance(4 * time.Second)
	calls := h.calls()
	if len(calls) != 1 || !calls[0].Direct || calls[0].Mentioned {
		t.Fatalf("opening with the name: calls=%d, want one direct (not mention) turn", len(calls))
	}
	if n := h.chat.TypingCount("general"); n != 1 {
		t.Fatalf("typing shown %d times, want 1", n)
	}

	// Claude is now following: a message that does not name it is offered.
	h.clock.Advance(time.Minute)
	h.eng.HandleMessage(msg("o2", "alex", "something shorter would be good", false))
	h.clock.Advance(4 * time.Second)
	if calls := h.calls(); len(calls) != 2 || !calls[1].FollowOn {
		t.Fatalf("follow-on after an opening-name address not offered (%d calls)", len(calls))
	}
}

// Opening with the name restarts the follow-on reply count, like an
// @mention: after the cap ends following, "Claude, ..." brings Claude back.
func TestOpeningWithNameResetsFollowOnCap(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.FollowOnMaxReplies = 1 })
	startDiscussion(t, h)
	h.clock.Advance(time.Minute)
	say(h, msg("f1", "alex", "and then?", false)) // follow-on reply 1: cap reached
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f2", "alex", "hello?", false)); n != 2 {
		t.Fatalf("still following after the cap (%d brain calls)", n)
	}
	h.clock.Advance(time.Minute)
	if n := say(h, msg("o1", "alex", "Claude: still there?", false)); n != 3 {
		t.Fatalf("opening-name address not answered (%d brain calls)", n)
	}
	h.clock.Advance(time.Minute)
	if n := say(h, msg("f3", "alex", "great", false)); n != 4 {
		t.Fatalf("not following again after an opening-name address (%d brain calls)", n)
	}
}
