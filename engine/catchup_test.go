package engine

import (
	"strings"
	"testing"
	"time"
)

// Tests for catch-up (review issue 8): after a reconnect or restart, the
// adapter hands the engine recent history, and the engine answers the newest
// direct address it missed in each conversation, once.

// past builds a #general message posted ago before the harness clock's
// current time.
func past(h *harness, id, author, content string, mention bool, ago time.Duration) Message {
	m := msg(id, author, content, mention)
	m.Time = h.clock.Now().Add(-ago)
	return m
}

// mine builds one of Claude's own past messages.
func mine(h *harness, id, content string, ago time.Duration) Message {
	m := past(h, id, "bot", content, false, ago)
	m.AuthorName = "Claude"
	return m
}

// The newest missed direct address is answered, as a late direct turn; an
// earlier missed one is only in the transcript, for Claude to answer
// together.
func TestCatchUpAnswersNewestMissedAddress(t *testing.T) {
	h := newHarness(t, reply("Sorry, I was away. Here's my answer."), nil)
	h.clock.Advance(10 * time.Hour)
	h.eng.CatchUp([]Message{
		past(h, "a2", "alex", "@Claude and what about dogs?", true, 1*time.Hour),
		past(h, "c1", "pat", "lunch?", false, 3*time.Hour),
		past(h, "a1", "sam", "@Claude good name for a cat?", true, 2*time.Hour),
	})
	h.clock.Advance(4 * time.Second)

	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("want 1 brain call, got %d", len(calls))
	}
	req := calls[0]
	if !req.Direct || !req.Late || len(req.Triggers) != 1 || req.Triggers[0].ID != "a2" {
		t.Fatalf("turn: Direct=%v Late=%v triggers=%v, want one late direct turn for a2", req.Direct, req.Late, req.Triggers)
	}
	if !strings.Contains(req.Transcript, "good name for a cat") || !strings.Contains(req.Transcript, "lunch?") {
		t.Fatalf("missed messages not in the transcript:\n%s", req.Transcript)
	}
	if strings.Index(req.Transcript, "lunch?") > strings.Index(req.Transcript, "good name for a cat") {
		t.Fatalf("transcript not in time order:\n%s", req.Transcript)
	}
	sent := h.chat.Sent()
	if len(sent) != 1 || sent[0].ReplyTo != "a2" {
		t.Fatalf("unexpected sends: %+v", sent)
	}
	if s := h.eng.Stats(); s.CaughtUp != 1 {
		t.Fatalf("CaughtUp = %d, want 1", s.CaughtUp)
	}
}

// A reconnect that hands over the same history again answers nothing new.
func TestCatchUpDoesNotRepeat(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.clock.Advance(time.Hour)
	history := []Message{past(h, "a1", "sam", "@Claude you there?", true, 30*time.Minute)}
	h.eng.CatchUp(history)
	h.clock.Advance(4 * time.Second)
	h.eng.CatchUp(history)
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("history handed over twice: %d brain calls, want 1", n)
	}
}

// The mark survives a restart: a new engine on the same state answers
// nothing that the old one already dealt with, live or by catch-up.
func TestCatchUpMarkSurvivesRestart(t *testing.T) {
	store := &memStore{}
	h := newHarness(t, reply("ok"), func(c *Config) { c.State = store })
	h.clock.Advance(time.Hour)
	live := msg("a1", "sam", "@Claude you there?", true)
	h.eng.HandleMessage(live) // stamped with the current time
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("live address not answered (%d calls)", n)
	}
	if st := store.get(); st.Addresses["ch:general"].ID != "a1" {
		t.Fatalf("mark not saved: %+v", st.Addresses)
	}

	// Restart. The fetched history holds the address but, as can happen,
	// not Claude's reply (for example if the reply failed to send).
	h2 := newHarness(t, reply("ok"), func(c *Config) { c.State = store })
	h2.clock.Advance(time.Hour + 10*time.Second)
	live.Time = t0.Add(time.Hour)
	h2.eng.CatchUp([]Message{live})
	h2.clock.Advance(4 * time.Second)
	if n := len(h2.calls()); n != 0 {
		t.Fatalf("restart re-answered an address already dealt with (%d calls)", n)
	}
}

// A silent answer, or a turn withheld by a limit, also counts as dealt with.
func TestCatchUpSkipsAddressMetWithSilence(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) { return Reply{Silent: true}, nil }, nil)
	h.clock.Advance(time.Hour)
	m := msg("a1", "sam", "@Claude thanks!", true)
	h.eng.HandleMessage(m)
	h.clock.Advance(4 * time.Second)
	m.Time = t0.Add(time.Hour)
	h.eng.CatchUp([]Message{m})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("address met with silence was caught up again (%d calls)", n)
	}
}

// An address that Claude answered in the fetched history is not answered
// again, even with no mark (for example on the first run with a state file).
func TestCatchUpSkipsAddressAnsweredInHistory(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.clock.Advance(time.Hour)
	h.eng.CatchUp([]Message{
		past(h, "a1", "sam", "@Claude you there?", true, 30*time.Minute),
		mine(h, "r1", "Yes!", 29*time.Minute),
		past(h, "c1", "sam", "great", false, 28*time.Minute),
	})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 0 {
		t.Fatalf("address answered in history was caught up (%d calls)", n)
	}
}

// A missed address older than CatchUpMaxAge is recorded but not answered.
func TestCatchUpSkipsOldAddress(t *testing.T) {
	h := newHarness(t, reply("ok"), nil) // default: 6 hours
	h.clock.Advance(24 * time.Hour)
	h.eng.CatchUp([]Message{past(h, "a1", "sam", "@Claude you there?", true, 7*time.Hour)})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 0 {
		t.Fatalf("old address answered (%d calls)", n)
	}
	if !strings.Contains(h.eng.Transcript("ch:general"), "you there?") {
		t.Fatal("old address not recorded as context")
	}
}

// Catch-up never runs an owner command sent while the bot was away, and
// never answers a name mention or chatter.
func TestCatchUpIgnoresCommandsAndMentions(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.clock.Advance(time.Hour)
	h.eng.CatchUp([]Message{
		past(h, "a1", "fran", "!disclaude pause", false, 3*time.Minute),
		past(h, "a2", "sam", "what would Claude say?", false, 2*time.Minute),
		past(h, "a3", "pat", "anyway", false, 1*time.Minute),
	})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 0 {
		t.Fatalf("catch-up offered a non-address (%d calls)", n)
	}
	if len(h.chat.Sent()) != 0 || len(h.chat.DMs()) != 0 || h.eng.paused {
		t.Fatal("catch-up ran an owner command")
	}
	if strings.Contains(h.eng.Transcript("ch:general"), "!disclaude") {
		t.Fatal("catch-up recorded an owner command in the transcript")
	}
}

// Missed messages older than what the transcript already holds are not
// added, so the transcript stays in time order after a reconnect.
func TestCatchUpKeepsTranscriptOrder(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.clock.Advance(time.Hour)
	h.eng.HandleMessage(msg("live", "sam", "still here", false))
	h.eng.CatchUp([]Message{
		past(h, "old", "pat", "from before", false, 10*time.Minute),
		past(h, "live", "sam", "still here", false, 0),
	})
	tr := h.eng.Transcript("ch:general")
	if strings.Contains(tr, "from before") || strings.Count(tr, "still here") != 1 {
		t.Fatalf("transcript after catch-up:\n%s", tr)
	}
}

// Each conversation gets at most one catch-up turn.
func TestCatchUpPerConversation(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.clock.Advance(time.Hour)
	inThread := past(h, "t1", "pat", "@Claude in the thread", true, 5*time.Minute)
	inThread.ChannelID, inThread.ParentID = "thr", "general"
	h.eng.CatchUp([]Message{
		past(h, "g1", "sam", "@Claude in the channel", true, 6*time.Minute),
		inThread,
	})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 2 {
		t.Fatalf("want one catch-up turn per conversation (2), got %d", n)
	}
}

// Zero CatchUpMaxAge turns catch-up answers off.
func TestCatchUpOff(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.CatchUpMaxAge = 0 })
	h.clock.Advance(time.Hour)
	h.eng.CatchUp([]Message{past(h, "a1", "sam", "@Claude you there?", true, time.Minute)})
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 0 {
		t.Fatalf("catch-up off but %d brain calls", n)
	}
}

// The user turn tells Claude its reply is late.
func TestLateTurnIsDescribed(t *testing.T) {
	req := Request{SelfName: "Claude", Direct: true, Late: true,
		Triggers: []Message{{AuthorID: "sam", AuthorName: "Sam", Content: "hi"}}}
	if !strings.Contains(RenderUserTurn(req), "while you were offline") {
		t.Fatal("late turn not described as late")
	}
}
