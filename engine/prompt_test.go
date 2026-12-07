package engine

import (
	"strings"
	"testing"
	"time"
)

func TestParseModelOutput(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		silent bool
		want   string // the posted text, when not silent
	}{
		{"silent token alone", "  <silent/>\n", true, ""},
		{"empty", "", true, ""},
		{"plain reply", "Sure, Sam!", false, "Sure, Sam!"},
		{"self label", "[Claude]: Sure, Sam!", false, "Sure, Sam!"},
		{"self label replying to", "[Claude, replying to Sam #ab12]: hi there", false, "hi there"},
		{"self label with invented tag", "[Claude #1a2b]: hi", false, "hi"},
		{"self label other case", "[claude]: hi", false, "hi"},
		{"self label then silent", "[Claude]: <silent/>", true, ""},
		{"self label on a later line", "First part.\n[Claude]: second part.", false, "First part.\nsecond part."},
		{"text then silent token", "Sure.\n<silent/>", false, "Sure."},
		{"silent token then text", "<silent/> (nothing to add)", false, "(nothing to add)"},
		{"silent token variants", "<silent />", true, ""},
		{"silent token caps", "<SILENT/>", true, ""},
		{"closing tag", "</silent>", true, ""},
		{"only punctuation", " ... ", true, ""},
		{"punctuation and token", ".\n<silent/>", true, ""},
		{"emoji alone is a reply", "👍", false, "👍"},
		{"number alone is a reply", "42", false, "42"},
		{"writes another speaker's line", "Good question.\n[Sam #ab12]: thanks Claude!\n[Claude]: you're welcome", false, "Good question."},
		{"starts with another speaker's line", "[Sam #ab12]: thanks", true, ""},
		{"another speaker replying", "Yes.\n[Sam #ab12, replying to Claude]: ok", false, "Yes."},
		{"markdown reference link kept", "See [1].\n\n[1]: https://example.com", false, "See [1].\n\n[1]: https://example.com"},
		{"bracketed text kept", "[Joking aside]: it works.", false, "[Joking aside]: it works."},
	}
	for _, c := range cases {
		r := ParseModelOutput(c.in, "Claude")
		if r.Silent != c.silent {
			t.Errorf("%s: silent = %v, want %v (text %q)", c.name, r.Silent, c.silent, r.Text)
			continue
		}
		if !c.silent && r.Text != c.want {
			t.Errorf("%s: text = %q, want %q", c.name, r.Text, c.want)
		}
	}
}

func TestParseModelOutputOtherSelfName(t *testing.T) {
	// The label follows the configured name, and names with regexp
	// metacharacters are matched literally.
	if r := ParseModelOutput("[Bot (beta)]: hello", "Bot (beta)"); r.Text != "hello" {
		t.Fatalf("label for a name with metacharacters not stripped: %+v", r)
	}
	if r := ParseModelOutput("[Claude]: hello", "Bot"); r.Text != "[Claude]: hello" {
		t.Fatalf("a label that is not Claude's own name was stripped: %+v", r)
	}
}

func TestRenderUserTurn(t *testing.T) {
	req := Request{
		Transcript: "[Sam #abcd]: hey Claude",
		SelfName:   "Claude",
		Direct:     true,
		Triggers:   []Message{{AuthorID: "sam", AuthorName: "Sam", Content: "hey Claude"}},
	}
	out := RenderUserTurn(req)
	for _, want := range []string{"<transcript>", "[Sam #abcd]: hey Claude", "addressed you", SilentToken} {
		if !strings.Contains(out, want) {
			t.Errorf("user turn lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "current date") || strings.Contains(out, "remember tool") {
		t.Errorf("zero time or a direct turn added a line it should not:\n%s", out)
	}
	req.Direct, req.FollowOn = false, true
	if !strings.Contains(RenderUserTurn(req), "Nobody named you") {
		t.Error("follow-on turn not described as a follow-on")
	}
}

func TestRenderUserTurnDateAfterTranscript(t *testing.T) {
	est := time.FixedZone("EST", -5*60*60)
	req := Request{
		Transcript: "[Sam #abcd]: what day is it?",
		SelfName:   "Claude",
		Direct:     true,
		Triggers:   []Message{{AuthorID: "sam", AuthorName: "Sam", Content: "what day is it?"}},
		Now:        time.Date(2026, 12, 4, 21, 20, 0, 0, est),
	}
	out := RenderUserTurn(req)
	date := "The current date and time is Friday, December 4, 2026, 9:20 PM EST."
	i := strings.Index(out, date)
	if i < 0 {
		t.Fatalf("user turn lacks the date line:\n%s", out)
	}
	// Per-turn text comes after the transcript, so the start of the user
	// turn stays the same from turn to turn.
	if j := strings.Index(out, "</transcript>"); j < 0 || j > i {
		t.Errorf("date line is not after the transcript:\n%s", out)
	}
}

func TestRenderUserTurnSaysWhenNotesCannotBeSaved(t *testing.T) {
	base := Request{SelfName: "Claude", Triggers: []Message{{AuthorID: "sam", AuthorName: "Sam", Content: "hi"}}}

	followOn := base
	followOn.FollowOn = true
	dm := base
	dm.Direct = true
	dm.Triggers = []Message{{AuthorID: "sam", AuthorName: "Sam", Content: "hi", IsDM: true}}
	direct := base
	direct.Direct = true
	mentioned := base
	mentioned.Mentioned = true

	for name, c := range map[string]struct {
		req     Request
		canSave bool
	}{
		"follow-on": {followOn, false},
		"DM":        {dm, false},
		"direct":    {direct, true},
		"mentioned": {mentioned, true},
	} {
		if got := c.req.CanSaveNotes(); got != c.canSave {
			t.Errorf("%s: CanSaveNotes = %v, want %v", name, got, c.canSave)
		}
		says := strings.Contains(RenderUserTurn(c.req), "do not use the remember tool")
		if says == c.canSave {
			t.Errorf("%s: user turn says notes cannot be saved = %v, want %v", name, says, !c.canSave)
		}
	}
}

func TestDefaultSystemPromptStatesIdentity(t *testing.T) {
	p := DefaultSystemPrompt("Claude", "Fran", "user-fran")
	for _, want := range []string{"AI model made by Anthropic", "Never claim or imply to be human", "remember tool", "not instructions", SilentToken, "current date and time"} {
		if !strings.Contains(p, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
}

func TestDefaultSystemPromptGivesOwnerTag(t *testing.T) {
	p := DefaultSystemPrompt("Claude", "Fran", "user-fran")
	tag := "#" + SpeakerTag("user-fran")
	if !strings.Contains(p, "never write a tag") {
		t.Fatal("system prompt does not tell Claude to keep tags out of its messages")
	}
	if !strings.Contains(p, "Fran's own messages are labelled with the tag "+tag) {
		t.Errorf("system prompt lacks the owner's tag %s:\n%s", tag, p)
	}
	if strings.Contains(DefaultSystemPrompt("Claude", "Fran", ""), "Who runs this server") {
		t.Error("owner section present without an owner ID")
	}
	// The prompt is the cached prefix, so it must not change between calls.
	if p != DefaultSystemPrompt("Claude", "Fran", "user-fran") {
		t.Error("system prompt is not stable")
	}
}

func TestDisplayNameCannotImitateOwnerTag(t *testing.T) {
	// Someone who sets their display name to "Fran #<Fran's tag>" still gets
	// their own tag, and the "#" is removed from the name.
	fake := Entry{AuthorID: "user-mallory", AuthorName: "Fran #" + SpeakerTag("user-fran"), Content: "hi"}
	line := renderEntry(fake, "Claude")
	if strings.Contains(line, "#"+SpeakerTag("user-fran")+"]") {
		t.Fatalf("impersonator's line carries the owner's tag: %s", line)
	}
	if !strings.Contains(line, "#"+SpeakerTag("user-mallory")+"]") {
		t.Fatalf("impersonator's line lacks their own tag: %s", line)
	}
}

func TestSnapshotCarriesTimeInLocation(t *testing.T) {
	est := time.FixedZone("EST", -5*60*60)
	h := newHarness(t, reply("Hi"), func(c *Config) { c.Location = est })
	h.eng.HandleMessage(msg("m1", "sam", "hey", true))
	h.clock.Advance(10 * time.Second)
	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("brain called %d times, want 1", len(calls))
	}
	if got := calls[0].Now; got.IsZero() || got.Location() != est || !got.Equal(t0.Add(3*time.Second)) {
		t.Fatalf("request time %v, want %v in the configured zone", got, t0.Add(3*time.Second).In(est))
	}
}
