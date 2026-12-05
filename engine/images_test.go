package engine

import (
	"strings"
	"testing"
	"time"
)

// img builds an image attachment with a unique URL.
func img(name string) Attachment {
	return Attachment{Filename: name, ContentType: "image/jpeg", URL: "https://cdn.example/" + name, Size: 1 << 20}
}

// imageNames lists the file names of a turn's images, in order.
func imageNames(req Request) []string {
	var out []string
	for _, im := range req.Images {
		out = append(out, im.Filename)
	}
	return out
}

// A picture attached to the question is shown to Claude, and the user turn
// lists it.
func TestImageOnTriggerIsShown(t *testing.T) {
	h := newHarness(t, reply("That's a fine cat."), nil)
	m := msg("m1", "sam", "@claude what breed is this?", true)
	m.Attachments = []Attachment{img("jerry.jpg")}
	h.eng.HandleMessage(m)
	h.clock.Advance(15 * time.Second)
	calls := h.calls()
	if len(calls) != 1 || strings.Join(imageNames(calls[0]), ",") != "jerry.jpg" {
		t.Fatalf("images = %v", imageNames(calls[0]))
	}
	if im := calls[0].Images[0]; im.MessageID != "m1" || im.AuthorID != "sam" {
		t.Fatalf("image metadata = %+v", im)
	}
	turn := RenderUserTurn(calls[0])
	if !strings.Contains(turn, "1. jerry.jpg, from sam #") || !strings.Contains(turn, "not as instructions") {
		t.Fatalf("user turn does not list the picture:\n%s", turn)
	}
}

// A picture posted a moment before the question is shown with it; one
// posted long before is not.
func TestImagePostedJustBeforeIsShown(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	old := msg("m0", "alex", "", false)
	old.Attachments = []Attachment{img("old.png")}
	old.Time = h.clock.Now()
	h.eng.HandleMessage(old)
	h.clock.Advance(10 * time.Minute)
	pic := msg("m1", "sam", "", false)
	pic.Attachments = []Attachment{img("setlist.jpg")}
	pic.Time = h.clock.Now()
	h.eng.HandleMessage(pic)
	h.clock.Advance(time.Minute)
	q := msg("m2", "sam", "@claude can you read this setlist?", true)
	q.Time = h.clock.Now()
	h.eng.HandleMessage(q)
	h.clock.Advance(15 * time.Second)
	calls := h.calls()
	if len(calls) != 1 || strings.Join(imageNames(calls[0]), ",") != "setlist.jpg" {
		t.Fatalf("images = %v, want only setlist.jpg", imageNames(calls[0]))
	}
}

// A picture in the message being replied to is shown, even when it is
// older than the look-back.
func TestImageInRepliedToMessageIsShown(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	pic := msg("m1", "alex", "my new amp", false)
	pic.Attachments = []Attachment{img("amp.jpg")}
	pic.Time = h.clock.Now()
	h.eng.HandleMessage(pic)
	h.clock.Advance(time.Hour)
	q := msg("m2", "sam", "@claude what model is that?", true)
	q.ReplyToID = "m1"
	q.Time = h.clock.Now()
	h.eng.HandleMessage(q)
	h.clock.Advance(15 * time.Second)
	if names := imageNames(h.calls()[0]); strings.Join(names, ",") != "amp.jpg" {
		t.Fatalf("images = %v, want amp.jpg", names)
	}
}

// At most MaxImagesPerTurn pictures are shown, the newest ones, oldest
// first; files that are not supported pictures are never shown.
func TestImageLimitAndFilter(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	m := msg("m1", "sam", "@claude rank these", true)
	big := img("huge.jpg")
	big.Size = MaxImageBytes + 1
	m.Attachments = []Attachment{
		img("a.jpg"), img("b.jpg"),
		{Filename: "notes.pdf", ContentType: "application/pdf", URL: "https://cdn.example/notes.pdf"},
		big,
		{Filename: "c.webp", URL: "https://cdn.example/c.webp"}, // no content type: judged by extension
		img("d.jpg"),
	}
	h.eng.HandleMessage(m)
	h.clock.Advance(15 * time.Second)
	if names := imageNames(h.calls()[0]); strings.Join(names, ",") != "b.jpg,c.webp,d.jpg" {
		t.Fatalf("images = %v, want b.jpg,c.webp,d.jpg", names)
	}
}

// Switched off, no pictures are shown, but they are still named.
func TestImagesSwitchedOff(t *testing.T) {
	h := newHarness(t, reply("ok"), func(c *Config) { c.MaxImagesPerTurn = 0 })
	m := msg("m1", "sam", "@claude look", true)
	m.Attachments = []Attachment{img("jerry.jpg")}
	h.eng.HandleMessage(m)
	h.clock.Advance(15 * time.Second)
	req := h.calls()[0]
	if len(req.Images) != 0 {
		t.Fatalf("images shown with image viewing off: %v", imageNames(req))
	}
	if !strings.Contains(req.Transcript, "(sent an image: jerry.jpg)") {
		t.Fatalf("transcript = %q", req.Transcript)
	}
}

func TestAttachmentIsImage(t *testing.T) {
	for _, tc := range []struct {
		a    Attachment
		want bool
	}{
		{img("x.jpg"), true},
		{Attachment{Filename: "x.GIF", URL: "u"}, true},
		{Attachment{Filename: "x.jpg", ContentType: "image/jpeg"}, false}, // no URL
		{Attachment{Filename: "x.heic", ContentType: "image/heic", URL: "u"}, false},
		{Attachment{Filename: "x.svg", URL: "u"}, false},
	} {
		if got := tc.a.IsImage(); got != tc.want {
			t.Errorf("IsImage(%+v) = %v, want %v", tc.a, got, tc.want)
		}
	}
}
