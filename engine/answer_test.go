package engine

import (
	"strings"
	"testing"
)

func text(s string, cites ...Citation) Block {
	return Block{Kind: BlockText, Text: s, Citations: cites}
}

var tool = Block{Kind: BlockTool}

// A search answer: the preamble before the search is dropped, the answer's
// split text blocks are joined, and the cited sources are linked once each.
func TestBuildReplyAfterSearch(t *testing.T) {
	wiki := Citation{URL: "https://en.wikipedia.org/wiki/Barton_Hall", Title: "Barton Hall - Wikipedia"}
	dead := Citation{URL: "https://www.dead.net/show/may-8-1977", Title: "May 8, 1977 [Barton Hall]"}
	r := BuildReply([]Block{
		{Kind: BlockOther},
		text("Let me look that up."),
		tool, tool,
		text("Based on what I found, "),
		text("they played Barton Hall at Cornell on May 8, 1977", wiki, dead),
		text(", and it's one of their most loved shows.", wiki),
	}, "Claude")
	if r.Silent {
		t.Fatal("silent")
	}
	want := "Based on what I found, they played Barton Hall at Cornell on May 8, 1977, and it's one of their most loved shows.\n" +
		"-# Sources: [Barton Hall - Wikipedia](<https://en.wikipedia.org/wiki/Barton_Hall>), [May 8, 1977 (Barton Hall)](<https://www.dead.net/show/may-8-1977>)"
	if r.Text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", r.Text, want)
	}
}

// When Claude wrote its answer and then saved a note, nothing comes after
// the last tool block, so all the text is kept.
func TestBuildReplyAnswerBeforeRemember(t *testing.T) {
	r := BuildReply([]Block{text("Got it, I'll remember you're on Tuesdays."), tool, tool}, "Claude")
	if r.Text != "Got it, I'll remember you're on Tuesdays." {
		t.Fatalf("got %q", r.Text)
	}
}

// The silent token still means silence, citations or not, and a reply with
// no text at all is silent.
func TestBuildReplySilent(t *testing.T) {
	if r := BuildReply([]Block{tool, text("  "+SilentToken+"\n", Citation{URL: "https://example.com"})}, "Claude"); !r.Silent {
		t.Fatalf("got %+v", r)
	}
	if r := BuildReply([]Block{{Kind: BlockOther}}, "Claude"); !r.Silent {
		t.Fatalf("got %+v", r)
	}
}

// ParseModelOutput still strips an echoed self-label.
func TestBuildReplyStripsLabel(t *testing.T) {
	if r := BuildReply([]Block{text("[Claude]: hi")}, "Claude"); r.Text != "hi" {
		t.Fatalf("got %q", r.Text)
	}
}

// At most MaxSources links; unsafe or odd URLs are skipped; a missing title
// falls back to the host; long titles are shortened.
func TestSourcesLine(t *testing.T) {
	long := strings.Repeat("a", 100)
	r := BuildReply([]Block{text("x",
		Citation{URL: "javascript:alert(1)", Title: "bad"},
		Citation{URL: "https://evil.example/a>b", Title: "breaks out"},
		Citation{URL: "ftp://files.example/x", Title: "ftp"},
		Citation{URL: "https://one.example/p", Title: ""},
		Citation{URL: "https://two.example/p", Title: long},
		Citation{URL: "https://one.example/p", Title: "duplicate"},
		Citation{URL: "https://three.example/p", Title: "Three\nlines"},
		Citation{URL: "https://four.example/p", Title: "Four"},
	)}, "Claude")
	lines := strings.Split(r.Text, "\n")
	if len(lines) != 2 {
		t.Fatalf("got %q", r.Text)
	}
	src := lines[1]
	for _, bad := range []string{"javascript", "evil", "ftp", "duplicate", "four"} {
		if strings.Contains(src, bad) {
			t.Errorf("sources line has %q: %s", bad, src)
		}
	}
	if !strings.Contains(src, "[one.example](<https://one.example/p>)") {
		t.Errorf("no host fallback: %s", src)
	}
	if !strings.Contains(src, strings.Repeat("a", 59)+"…](") || strings.Contains(src, strings.Repeat("a", 60)) {
		t.Errorf("long title not shortened: %s", src)
	}
	if !strings.Contains(src, "[Three lines]") {
		t.Errorf("title not flattened: %s", src)
	}
}

// No citations, no sources line.
func TestBuildReplyNoSources(t *testing.T) {
	if r := BuildReply([]Block{text("Just chatting.")}, "Claude"); r.Text != "Just chatting." {
		t.Fatalf("got %q", r.Text)
	}
}
