package engine

import (
	"context"
	"errors"
)

// Request is what the engine asks the Brain to respond to.
type Request struct {
	// Conv identifies the conversation, e.g. for per-conversation logging or
	// prompt-cache keys.
	Conv ConvKey

	// SystemPrompt is the persona and house rules. A real Brain sends it as
	// the system prompt and marks it for prompt caching, because it is the
	// same for every turn.
	SystemPrompt string

	// Transcript is the rendered, speaker-labelled recent history of the
	// conversation (see History.Render), oldest line first.
	Transcript string

	// Quoted holds, in the same format as Transcript, the messages that
	// someone in the transcript replied to but that have since fallen out of
	// the transcript window, so that a reply to something said long ago still
	// makes sense. It is empty when there are none.
	Quoted string

	// SelfName is how Claude's own lines are labelled in Transcript.
	SelfName string

	// Triggers are the messages that caused this turn, oldest first. There
	// may be several when a burst was debounced into one turn, possibly from
	// different people. The reply is sent as a Discord reply to the last one.
	Triggers []Message

	// Direct is true when at least one trigger addressed Claude directly (a
	// DM, an @mention or a reply to Claude).
	Direct bool

	// Mentioned is true when at least one trigger used Claude's name as a
	// word without otherwise addressing it (see NameMention). Claude is told
	// it was mentioned, which is not necessarily the same as being asked.
	Mentioned bool

	// FollowOn is true when at least one trigger was offered because Claude
	// is following the conversation (see Config.FollowOnWindow): nobody named
	// Claude, but the message may carry on a discussion Claude is part of.
	// Every turn has at least one of Direct, Mentioned and FollowOn set;
	// there is no ambient mode.
	FollowOn bool

	// Late is true when at least one trigger is a missed message offered by
	// Engine.CatchUp: it was sent while the bot was not connected, so the
	// reply is late. Claude is told so, and asked to check whether the
	// question still matters.
	Late bool

	// BudgetUSD is how much of today's spending cap the turn may use: what
	// is left when the turn starts, less the reserve for direct questions
	// when nobody addressed Claude in the turn (see Config.FollowOnReserve).
	// The Brain must not spend more than this in the turn (see Brain). Zero
	// means there is no spending cap; when there is a cap, a turn only
	// starts while some of its share is left, so BudgetUSD is then greater
	// than zero.
	BudgetUSD float64

	// Images are the pictures Claude is shown in this turn, oldest first, at
	// most Config.MaxImagesPerTurn of them: those attached to the triggers,
	// to the messages the triggers reply to, and to messages posted shortly
	// before the first trigger (Config.ImageLookback), so that "@Claude
	// what's in this picture?" works whether the picture came with the
	// question, was replied to, or was posted a moment before. RenderUserTurn
	// lists them, and the Brain sends each one as an image block placed
	// before the user turn's text (see Brain).
	Images []Image
}

// Image is one picture offered to Claude in a turn.
type Image struct {
	Attachment
	MessageID  string // the message it was attached to
	AuthorID   string // who posted it
	AuthorName string
}

// Reply is the Brain's answer.
type Reply struct {
	// Text is the reply to post. It is ignored when Silent is true.
	Text string

	// Silent means Claude decided that saying nothing is the right response
	// (for example to a "thanks" at the end of an exchange, or to a follow-on
	// message that people meant for each other rather than for Claude).
	Silent bool

	// CostUSD is the estimated cost of the whole turn: the sum over every
	// API call the Brain made for it (one per round of its tool loop),
	// computed from the token usage each response reports and the model's
	// prices, plus server-side tool fees such as web search ($10 per 1,000
	// searches). The Brain must fill it in even when it also returns an
	// error, counting every call that was billed, because the engine adds it
	// to the daily budget whether or not anything was sent.
	CostUSD float64
}

// ErrBudgetExhausted is returned by a Brain (possibly wrapped) when it
// stopped a turn early because the next API call could take the turn's cost
// past Request.BudgetUSD. The engine then posts nothing and counts the turn
// as withheld by limits rather than as an error.
var ErrBudgetExhausted = errors.New("daily spending limit reached")

// ErrRefused is returned by a Brain (possibly wrapped) when the turn ended
// with stop reason "refusal": Claude, or a safety check on Anthropic's side,
// declined to answer, and the server-side fallback model (if one was tried)
// declined too. The Brain discards any partial answer and still reports the
// turn's cost. The engine posts Config.RefusalNotice if someone addressed
// Claude directly, and otherwise nothing.
var ErrRefused = errors.New("Claude declined to answer")

// MaxOutputTokens is the max_tokens the production Brain sets on each API
// call. Thinking counts toward it as well as the reply, so it leaves room
// for medium-effort thinking plus the longest reply the engine will post
// (Config.MaxPieces pieces of 2,000 characters, about 2,000 tokens). At
// Sonnet 5.5's $10 per million output tokens a call can spend at most
// about 8 cents on output.
const MaxOutputTokens = 8000

// DefaultModel and DefaultEffort are what the production Brain will use,
// as decided on 2026-12-02: Claude Sonnet 5.5 at medium effort (Sonnet 5.5's
// own default is high). At Sonnet 5.5's prices ($2 per million input tokens,
// $10 per million output tokens, $0.10 per million cache-read tokens) a reply
// to a typical transcript costs roughly two to three cents, and a follow-on
// turn in which Claude stays silent about one cent.
const (
	DefaultModel  = "claude-sonnet-5-5"
	DefaultEffort = "medium"
)

// Brain produces Claude's side of a turn. The production implementation will
// call the Claude Messages API (via the official Go SDK) with DefaultModel at
// DefaultEffort, the system prompt cached, the web search tool, and the
// bot's own "remember" tool, and will use RenderUserTurn and
// ParseModelOutput from prompt.go.
//
// Images: for each Request.Images entry the Brain downloads the file from
// its URL (Discord's CDN, which needs no authentication but whose links
// expire, so the Brain does not pass the link itself to the API), shrinks it
// so its longer side is at most 1,568 pixels, and sends it base64-encoded as
// an image block ahead of the user turn's text, in order. At that size a
// photo costs about 2,300 input tokens (the API charges one token per 28 by
// 28 pixel patch), about half a cent at Sonnet 5.5's prices, and the cost is
// counted in CostUSD like any other input. An image that cannot be
// downloaded or decoded is left out, and the turn goes ahead without it.
//
// Memory. The Brain does not use Anthropic's memory tool, because listing it
// makes the API tell Claude to read its memory directory before anything
// else, which would cost an extra round trip on nearly every turn. Instead
// it reads the memory file (package memory) at the start of each turn,
// puts memory.Store.Render's block before RenderUserTurn's text in the user
// turn, and offers the remember tool (memory.ToolName, ToolDescription and
// ToolInputSchema, sent with "strict": true). When Claude calls it, the
// Brain applies the call with memory.Store.ApplyJSON and returns the result
// as a tool_result block. A turn in which Claude saves nothing is one API
// call; a turn in which it saves something is two.
//
// Where memory applies. The notes belong to the server channel and its
// threads. In a DM (the triggers have IsDM set) the Brain neither renders
// the notes nor offers the remember tool. Elsewhere it renders the notes on
// every turn but offers the tool only when Request.Direct or
// Request.Mentioned is true, never on a turn that is only a follow-on, so a
// note is always saved while someone is talking to Claude. Every save or removal is logged with the time, the
// conversation, the user IDs of the triggers' authors, the action and the
// note's length, never the note's text.
//
// The web search tool runs on Anthropic's servers within a single API call.
// A long search can end a response with stop reason "pause_turn", which the
// Brain continues with another call.
//
// Time limit. The engine gives each Respond call a context that is cancelled
// after Config.TurnTimeout (context.Cause is then ErrTurnTimeout). The Brain
// passes that context to every API request, so a cancelled turn stops at
// once, and returns with the cost of the calls made so far. A Brain that does
// not return shortly after cancellation is abandoned by the engine.
//
// Stop reasons. The Brain handles each stop_reason the API can return for
// this request shape:
//
//   - "end_turn": the answer is complete. BuildReply turns the response's
//     content blocks into the Reply.
//   - "tool_use": Claude called the remember tool. The Brain applies the
//     call, sends the tool_result and makes the next call. If Claude also
//     called web search in the same group of calls, the API holds the search
//     back until the tool_result arrives, and runs it in that next call.
//   - "pause_turn": a long web search was paused. The Brain sends the paused
//     assistant message back unchanged (no extra user message) and makes the
//     next call.
//   - "max_tokens": the output limit (MaxOutputTokens) was reached. If the
//     response holds answer text, the Brain posts it with " …" appended, so
//     readers can see it was cut short; if thinking used the whole allowance
//     and there is no text, the Brain returns an error, and the engine
//     handles it like any other failure.
//   - "refusal": Claude declined, or a safety check fired, possibly after
//     some text was produced. The Brain sends every request with
//     "fallbacks": "default" (beta header server-side-fallback-2026-07-01),
//     so a "cyber" or "frontier_llm" decline is re-run on Claude Sonnet 5
//     within the same call and only a decline by the whole chain comes back.
//     Then the Brain discards any partial text and returns ErrRefused with
//     the cost. It branches on stop_reason only, never on stop_details,
//     which is informational and may be null.
//
// Each call after the first counts toward a cap on rounds per turn (see the
// cost contract below).
//
// Server tool errors. A failed web search does not fail the API call: the
// response is an HTTP 200 whose web_search_tool_result block holds a
// web_search_tool_result_error object with an error_code
// ("too_many_requests", "invalid_tool_input", "max_uses_exceeded",
// "query_too_long", "request_too_large" or "unavailable") instead of a list
// of results. Claude sees the error and carries on, usually answering
// without the search, so the Brain treats it as part of an ordinary turn: it
// logs the error code (never the query) and does not retry. A search that
// matches nothing returns an empty list, which is not an error.
//
// Turning the response into a Reply. An answer that used web search arrives
// as several text blocks, some carrying citations, often after a sentence
// written before the search ("Let me check."). The Brain converts the turn's
// content blocks into Blocks and calls BuildReply, which keeps the text
// written after Claude's last tool call, applies ParseModelOutput, and adds
// a short line linking the cited sources. Anthropic's terms ask that
// citations to the original sources be shown when search results are shown
// to people, so the sources line is not optional.
//
// Cost contract. One turn can therefore make several API calls: one per
// remember round trip and per paused search. The engine checks the daily
// budget only before a turn starts, so the Brain enforces it within the
// turn: before each API call after the first, it compares the cost so far
// with Request.BudgetUSD and, if that is used up (or the next call is likely
// to exceed it), stops and returns ErrBudgetExhausted together with the
// CostUSD spent so far. It also caps the number of rounds per turn, so a
// confused tool loop cannot run on even when there is no spending cap.
type Brain interface {
	Respond(ctx context.Context, req Request) (Reply, error)
}

// BrainFunc adapts an ordinary function to the Brain interface. Tests use it
// to script Claude's answers and to inject events mid-generation.
type BrainFunc func(ctx context.Context, req Request) (Reply, error)

// Respond calls f.
func (f BrainFunc) Respond(ctx context.Context, req Request) (Reply, error) { return f(ctx, req) }
