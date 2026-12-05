package engine

import (
	"fmt"
	"net/url"
	"strings"
)

// BlockKind says what a response content block is, as far as BuildReply is
// concerned.
type BlockKind int

const (
	// BlockText is a text block: part of Claude's answer.
	BlockText BlockKind = iota

	// BlockTool is any tool block: Claude calling a tool (tool_use,
	// server_tool_use) or a tool's result (web_search_tool_result, and the
	// tool_result the Brain sent back for remember). Only its position
	// matters.
	BlockTool

	// BlockOther is anything else (thinking, a fallback marker), which
	// BuildReply ignores.
	BlockOther
)

// Block is the part of one Messages API content block that BuildReply needs.
// The production Brain converts the SDK's blocks into these, in order,
// across every response of the turn (several when the turn paused or called
// remember).
type Block struct {
	Kind      BlockKind
	Text      string     // for BlockText
	Citations []Citation // for BlockText: web search sources it cites
}

// Citation is one source a text block cites: a web_search_result_location's
// url and title.
type Citation struct {
	URL   string
	Title string
}

// MaxSources is how many cited sources BuildReply links, at most.
const MaxSources = 3

// maxSourceTitleRunes caps a source's title in the sources line.
const maxSourceTitleRunes = 60

// BuildReply turns the content blocks of a turn that ended normally into the
// Reply the engine posts.
//
// It keeps the text written after Claude's last tool block, because text
// before a search or a save is usually a preamble to it ("Let me look that
// up.") that would read oddly in front of the answer. If there is no text
// after the last tool block (for example Claude wrote its whole answer and
// then called remember), it keeps all the text instead. Text blocks are
// joined as they are: the API splits one answer into several blocks around
// citations, mid-sentence.
//
// The joined text goes through ParseModelOutput, so the silent token still
// means silence. Otherwise, if the kept text cites web pages, a line linking
// up to MaxSources of them, in order of first citation, is appended in
// Discord's small "subtext" style, with each link in angle brackets so that
// Discord does not add a preview card for it.
func BuildReply(blocks []Block, selfName string) Reply {
	start := 0
	for i, b := range blocks {
		if b.Kind == BlockTool {
			start = i + 1
		}
	}
	kept := textBlocks(blocks[start:])
	if strings.TrimSpace(joinText(kept)) == "" {
		kept = textBlocks(blocks)
	}

	r := ParseModelOutput(joinText(kept), selfName)
	if r.Silent {
		return r
	}
	if line := sourcesLine(kept); line != "" {
		r.Text += "\n" + line
	}
	return r
}

// textBlocks returns the text blocks among blocks.
func textBlocks(blocks []Block) []Block {
	var out []Block
	for _, b := range blocks {
		if b.Kind == BlockText {
			out = append(out, b)
		}
	}
	return out
}

// joinText concatenates the blocks' text.
func joinText(blocks []Block) string {
	var b strings.Builder
	for _, bl := range blocks {
		b.WriteString(bl.Text)
	}
	return b.String()
}

// sourcesLine renders the cited sources, or "" when there are none worth
// linking. A source is skipped if its URL is not a plain http or https link
// that can sit inside Discord's <...> without breaking out of it.
func sourcesLine(blocks []Block) string {
	seen := make(map[string]bool)
	var links []string
	for _, b := range blocks {
		for _, c := range b.Citations {
			if len(links) == MaxSources {
				break
			}
			u := strings.TrimSpace(c.URL)
			host, ok := linkableURL(u)
			if !ok || seen[u] {
				continue
			}
			seen[u] = true
			title := sourceTitle(c.Title)
			if title == "" {
				title = host
			}
			links = append(links, fmt.Sprintf("[%s](<%s>)", title, u))
		}
	}
	if len(links) == 0 {
		return ""
	}
	return "-# Sources: " + strings.Join(links, ", ")
}

// linkableURL reports whether u is an absolute http or https URL with no
// characters that would end the angle brackets or the link early, and
// returns its host.
func linkableURL(u string) (string, bool) {
	if strings.ContainsAny(u, "<> \t\r\n") {
		return "", false
	}
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return "", false
	}
	return p.Host, true
}

// sourceTitle makes a page title safe as Markdown link text: one line,
// square brackets replaced with parentheses (a "]" would end the link text),
// and at most maxSourceTitleRunes long.
func sourceTitle(t string) string {
	t = strings.NewReplacer("[", "(", "]", ")", "\n", " ", "\r", " ", "\t", " ").Replace(t)
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > maxSourceTitleRunes {
		t = strings.TrimSpace(string(r[:maxSourceTitleRunes-1])) + "…"
	}
	return t
}
