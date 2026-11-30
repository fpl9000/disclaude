package parley

import (
	"strings"
	"testing"
	"time"
)

// Tests for reply context: Discord "replies" are labelled in the transcript,
// and a replied-to message that has left the transcript window is quoted to
// Claude so the reply still makes sense.

// A reply names whom it answers: another person, Claude, or (when the
// original is unknown) just "an earlier message".
func TestReplyLabels(t *testing.T) {
	h := NewHistory(0, 0, 0)
	h.Add(Entry{ID: "1", AuthorID: "alex", AuthorName: "Alex", Content: "pizza tonight?"})
	h.Add(Entry{ID: "2", AuthorID: "bot", IsSelf: true, Content: "Sounds good"})
	h.Add(Entry{ID: "3", AuthorID: "sam", AuthorName: "Sam", Content: "yes!", ReplyToID: "1"})
	h.Add(Entry{ID: "4", AuthorID: "sam", AuthorName: "Sam", Content: "thanks", ReplyToID: "2"})
	h.Add(Entry{ID: "5", AuthorID: "sam", AuthorName: "Sam", Content: "as I said", ReplyToID: "gone"})

	lines := strings.Split(h.Render("Claude"), "\n")
	sam, alex := "Sam #"+SpeakerTag("sam"), "Alex #"+SpeakerTag("alex")
	want := []string{
		"[" + sam + ", replying to " + alex + "]: yes!",
		"[" + sam + ", replying to Claude]: thanks",
		"[" + sam + ", replying to an earlier message]: as I said",
	}
	for i, w := range want {
		if lines[i+2] != w {
			t.Errorf("line %d:\n got %q\nwant %q", i+2, lines[i+2], w)
		}
	}
}

// Only replied-to messages that are no longer in the window are quoted, each
// once, shortened, and without their own reply context.
func TestQuotedOnlyOutOfWindow(t *testing.T) {
	h := NewHistory(0, 3, 0) // keep only the 3 newest entries
	long := strings.Repeat("x", 2*MaxQuotedChars)
	h.Add(Entry{ID: "1", AuthorID: "alex", AuthorName: "Alex", Content: long})
	h.Add(Entry{ID: "2", AuthorID: "sam", AuthorName: "Sam", Content: "recent"})
	h.Add(Entry{ID: "3", AuthorID: "sam", AuthorName: "Sam", Content: "re 1", ReplyToID: "1"})
	h.Add(Entry{ID: "4", AuthorID: "kim", AuthorName: "Kim", Content: "re 1 too", ReplyToID: "1"})
	h.Add(Entry{ID: "5", AuthorID: "kim", AuthorName: "Kim", Content: "re 3", ReplyToID: "3"})

	q := h.Quoted(0)
	if len(q) != 1 || q[0].ID != "1" {
		t.Fatalf("want only message 1 quoted, got %+v", q)
	}
	if n := len([]rune(q[0].Content)); n > MaxQuotedChars {
		t.Errorf("quoted copy not shortened: %d characters", n)
	}
	if q[0].ReplyTo != nil || q[0].ReplyToID != "" {
		t.Errorf("quoted copy kept its own reply context")
	}
}

// The limit keeps the most recent quoted messages, oldest first.
func TestQuotedLimit(t *testing.T) {
	h := NewHistory(0, 3, 0)
	for _, id := range []string{"a", "b", "c"} {
		h.Add(Entry{ID: id, AuthorID: "alex", AuthorName: "Alex", Content: id})
	}
	for _, id := range []string{"a", "b", "c"} {
		h.Add(Entry{ID: "re-" + id, AuthorID: "sam", AuthorName: "Sam", Content: "re", ReplyToID: id})
	}
	q := h.Quoted(2)
	if len(q) != 2 || q[0].ID != "b" || q[1].ID != "c" {
		t.Fatalf("want b, c; got %+v", q)
	}
}

// Deleting a message also forgets the copies kept on replies to it.
func TestDeleteClearsReplyCopies(t *testing.T) {
	h := NewHistory(0, 2, 0)
	h.Add(Entry{ID: "1", AuthorID: "alex", AuthorName: "Alex", Content: "secret plan"})
	h.Add(Entry{ID: "2", AuthorID: "sam", AuthorName: "Sam", Content: "hmm"})
	h.Add(Entry{ID: "3", AuthorID: "sam", AuthorName: "Sam", Content: "no way", ReplyToID: "1"})
	if len(h.Quoted(0)) != 1 {
		t.Fatal("setup: message 1 should be quoted")
	}
	if !h.Delete("1") {
		t.Fatal("Delete reported nothing removed")
	}
	if len(h.Quoted(0)) != 0 || strings.Contains(h.Render("Claude"), "secret") {
		t.Fatal("deleted message still visible")
	}
	if !strings.Contains(h.Render("Claude"), "replying to an earlier message") {
		t.Errorf("reply lost its label: %q", h.Render("Claude"))
	}
}

// A reply to one of Claude's messages is a direct address even when the
// adapter only supplied the replied-to message.
func TestReplyToBotIsDirect(t *testing.T) {
	p := testPolicy()
	m := Message{GuildID: "g1", ChannelID: "general", AuthorID: "sam", AuthorName: "Sam", Content: "and then?",
		ReplyToID: "x", ReplyTo: &Message{ID: "x", AuthorID: "bot", Content: "Once upon a time"}}
	if d := p.Classify(m); d != Direct {
		t.Fatalf("got %v, want Direct", d)
	}
	m.ReplyTo.AuthorID = "alex"
	if d := p.Classify(m); d != RecordOnly {
		t.Fatalf("reply to someone else: got %v, want RecordOnly", d)
	}
}

// End to end: a reply to a message that has left the window reaches Claude
// with the original quoted, and Claude's own answer is labelled as a reply.
func TestEngineQuotesOldReply(t *testing.T) {
	h := newHarness(t, reply("Thursday works."), func(c *Config) { c.HistoryEntries = 3 })
	h.eng.HandleMessage(msg("m1", "alex", "can we meet Thursday?", false))
	h.eng.HandleMessage(msg("m2", "kim", "lunch?", false))
	h.eng.HandleMessage(msg("m3", "kim", "anyone?", false))
	h.eng.HandleMessage(msg("m4", "kim", "ok then", false))

	// The adapter supplied the original, as Discord does with a reply event.
	orig := msg("m1", "alex", "can we meet Thursday?", false)
	m := msg("m5", "sam", "Claude, does that work for you?", false)
	m.ReplyToID, m.ReplyTo = "m1", &orig
	h.eng.HandleMessage(m)
	h.clock.Advance(4 * time.Second)

	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("want 1 brain call, got %d", len(calls))
	}
	req := calls[0]
	if strings.Contains(req.Transcript, "Thursday?") {
		t.Fatalf("setup: original should have left the window:\n%s", req.Transcript)
	}
	if !strings.Contains(req.Quoted, "can we meet Thursday?") {
		t.Errorf("original not quoted: %q", req.Quoted)
	}
	if !strings.Contains(req.Transcript, "replying to alex #"+SpeakerTag("alex")) {
		t.Errorf("reply not labelled:\n%s", req.Transcript)
	}
	user := RenderUserTurn(req)
	if !strings.Contains(user, "<quoted>") || strings.Index(user, "<quoted>") < strings.Index(user, "</transcript>") {
		t.Errorf("quoted section missing or misplaced:\n%s", user)
	}
	if !strings.Contains(h.eng.Transcript("ch:general"), "[Claude, replying to sam #"+SpeakerTag("sam")+"]: Thursday works.") {
		t.Errorf("Claude's answer not labelled as a reply:\n%s", h.eng.Transcript("ch:general"))
	}
}

// With nothing to quote, the user turn has no quoted section.
func TestRenderUserTurnWithoutQuoted(t *testing.T) {
	out := RenderUserTurn(Request{Transcript: "[A #0000]: hi", SelfName: "Claude", Direct: true})
	if strings.Contains(out, "<quoted>") {
		t.Errorf("unexpected quoted section:\n%s", out)
	}
}
