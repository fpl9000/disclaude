package parley

import (
	"strings"
	"testing"
	"time"
)

// Tests for time-gap markers: in a quiet channel, Claude must be able to see
// that a message was posted days after the one before it.

// A gap at or past the threshold gets a marker line; shorter gaps do not.
func TestGapMarkers(t *testing.T) {
	h := NewHistory(0, 0, 0)
	h.GapMarkerAfter = time.Hour
	h.Add(Entry{ID: "1", AuthorID: "alex", AuthorName: "Alex", Content: "anyone up for lunch Friday?", Time: t0})
	h.Add(Entry{ID: "2", AuthorID: "kim", AuthorName: "Kim", Content: "me", Time: t0.Add(59 * time.Minute)})
	h.Add(Entry{ID: "3", AuthorID: "sam", AuthorName: "Sam", Content: "Claude, did lunch happen?", Time: t0.Add(59*time.Minute + 3*24*time.Hour + 5*time.Hour)})

	lines := strings.Split(h.Render("Claude"), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 lines (3 messages, 1 marker), got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if lines[2] != "(3 days later)" {
		t.Errorf("marker: got %q", lines[2])
	}
	if !strings.HasPrefix(lines[3], "[Sam #") {
		t.Errorf("marker not directly before the late message: %q", lines[3])
	}
}

// Markers are off when the threshold is zero, and are skipped for entries
// with no time.
func TestGapMarkersOffOrUntimed(t *testing.T) {
	h := NewHistory(0, 0, 0)
	h.Add(Entry{ID: "1", AuthorID: "a", AuthorName: "A", Content: "x", Time: t0})
	h.Add(Entry{ID: "2", AuthorID: "b", AuthorName: "B", Content: "y", Time: t0.Add(48 * time.Hour)})
	if strings.Contains(h.Render("Claude"), "later)") {
		t.Error("marker shown with GapMarkerAfter = 0")
	}
	h.GapMarkerAfter = time.Hour
	h.Add(Entry{ID: "3", AuthorID: "c", AuthorName: "C", Content: "z"}) // no time
	if n := strings.Count(h.Render("Claude"), "later)"); n != 1 {
		t.Errorf("want 1 marker (none next to the untimed entry), got %d", n)
	}
}

// The words round down to the largest whole unit.
func TestDescribeGap(t *testing.T) {
	cases := map[time.Duration]string{
		45 * time.Minute:               "45 minutes",
		time.Hour:                      "1 hour",
		5*time.Hour + 59*time.Minute:   "5 hours",
		24 * time.Hour:                 "1 day",
		12*24*time.Hour + 23*time.Hour: "12 days",
	}
	for d, want := range cases {
		if got := describeGap(d); got != want {
			t.Errorf("describeGap(%v) = %q, want %q", d, got, want)
		}
	}
}

// Gap markers count against the transcript's character budget, so the
// rendered transcript never exceeds it.
func TestGapMarkersCountTowardBudget(t *testing.T) {
	h := NewHistory(60, 0, 0)
	h.GapMarkerAfter = time.Hour
	for i := 0; i < 10; i++ {
		h.Add(Entry{ID: string(rune('a' + i)), AuthorID: "u", AuthorName: "U", Content: "hi", Time: t0.Add(time.Duration(i) * 48 * time.Hour)})
	}
	if n := len([]rune(h.Render("Claude"))); n > 60 {
		t.Errorf("rendered transcript is %d characters, budget 60", n)
	}
}

// End to end: the engine's transcript shows the marker before a message that
// arrives days after the previous one, using the configured default.
func TestEngineShowsGapMarker(t *testing.T) {
	h := newHarness(t, reply("It did, I think."), nil)
	h.eng.HandleMessage(msg("m1", "alex", "lunch Friday?", false))
	h.clock.Advance(4 * 24 * time.Hour)
	h.eng.HandleMessage(msg("m2", "sam", "Claude, did lunch happen?", false))
	h.clock.Advance(4 * time.Second)

	calls := h.calls()
	if len(calls) != 1 {
		t.Fatalf("want 1 brain call, got %d", len(calls))
	}
	if !strings.Contains(calls[0].Transcript, "\n(4 days later)\n[sam #") {
		t.Errorf("gap marker missing:\n%s", calls[0].Transcript)
	}
}
