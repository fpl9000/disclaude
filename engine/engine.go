package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Config holds the engine's tunable behaviour. DefaultConfig gives the values
// proposed in the design document; every one is a starting point, not a
// measured optimum.
type Config struct {
	// Policy decides who and where Claude listens and answers. Required.
	Policy *Policy

	// SelfName labels Claude's own lines in transcripts (e.g. "Claude").
	SelfName string

	// SystemPrompt is passed through to the Brain on every turn.
	SystemPrompt string

	// QuietPeriod is how long a conversation must be quiet before Claude
	// answers. Every new message restarts the wait...
	QuietPeriod time.Duration

	// ...but never beyond MaxWait after the first message that wanted an
	// answer, so a busy channel cannot postpone Claude indefinitely.
	MaxWait time.Duration

	// Transcript budgets per conversation (see History).
	HistoryChars   int
	HistoryEntries int

	// GapMarkerAfter is the silence after which the transcript shows a line
	// such as "(3 days later)" (see History.GapMarkerAfter). Zero turns the
	// markers off.
	GapMarkerAfter time.Duration
	MaxEntryChars  int

	// Outgoing message splitting (see SplitMessage).
	MaxPieceChars int
	MaxPieces     int

	// ConvRepliesPerMinute caps Claude's replies in any one conversation.
	ConvRepliesPerMinute int

	// UserAddressesPerWindow caps how many direct addresses and name mentions
	// from one person are answered within UserWindow, so one person cannot
	// monopolise Claude.
	UserAddressesPerWindow int
	UserWindow             time.Duration

	// FollowOnWindow keeps Claude in a discussion it has been drawn into.
	// Once Claude has answered someone who addressed it, every later message
	// in that conversation is offered to Claude as a possible continuation,
	// without anyone having to name Claude again, until the conversation has
	// been quiet for this long. Each message restarts the window, and so does
	// each of Claude's replies. Claude may still choose to stay silent, for
	// example when people have turned to talking among themselves. Only a
	// reply to a direct address (or to an earlier follow-on message) opens or
	// extends the window. Zero turns follow-on off, so that Claude answers
	// only when addressed.
	FollowOnWindow time.Duration

	// FollowOnMaxSilent ends a follow-on window early: after this many
	// follow-on turns in a row in which Claude chose silence, Claude stops
	// following the conversation until someone addresses it again. This
	// bounds the cost of a discussion that has moved on without Claude. Zero
	// means no limit.
	FollowOnMaxSilent int

	// Daily caps across all conversations.
	DailyMaxReplies int
	DailyMaxUSD     float64
	Location        *time.Location // time zone for "daily"; nil means UTC

	// State persists the daily budget and the pause flag across restarts
	// (see StateStore). nil means nothing is persisted, which tests and the
	// simulator use: every start then begins unpaused with a fresh budget.
	State StateStore

	// Logf receives one line per notable event. Message content is never
	// logged. nil means log.Printf.
	Logf func(format string, args ...any)
}

// DefaultConfig returns the defaults proposed in the design document. The
// caller must still set Policy (and usually SystemPrompt).
func DefaultConfig() Config {
	return Config{
		SelfName:               "Claude",
		QuietPeriod:            3 * time.Second,
		MaxWait:                12 * time.Second,
		HistoryChars:           24000,
		HistoryEntries:         60,
		GapMarkerAfter:         time.Hour,
		MaxEntryChars:          2000,
		MaxPieceChars:          DiscordMaxMessageChars,
		MaxPieces:              4,
		ConvRepliesPerMinute:   6,
		UserAddressesPerWindow: 10,
		UserWindow:             10 * time.Minute,
		FollowOnWindow:         15 * time.Minute,
		FollowOnMaxSilent:      3,
		DailyMaxReplies:        300,
		DailyMaxUSD:            1.00,
	}
}

// Stats are simple counters for the owner's status command and for tests.
type Stats struct {
	Seen        int // messages classified as anything but Ignore
	Turns       int // Brain calls (including regenerations)
	Replies     int // turns that posted something
	Silent      int // turns where Claude chose to say nothing
	Regenerated int // turns redone because the conversation moved on
	Limited     int // addresses or turns withheld by a rate limit or budget
	Errors      int // Brain or Chat failures
}

// pending is one message waiting for Claude's response.
type pending struct {
	msg       Message
	direct    bool
	mentioned bool // used Claude's name without otherwise addressing it
	followOn  bool // offered because Claude is following this conversation
}

// conversation is the engine's state for one channel, thread or DM.
type conversation struct {
	key       ConvKey
	channelID string
	history   *History

	// Debounce state.
	timer        Timer     // pending quiet-period timer, or nil
	timerGen     int       // incremented on every re-arm; stale callbacks compare it
	firstPending time.Time // when the current wait started (for MaxWait)

	// Messages that want a response and have not been answered yet.
	triggers []pending

	// Generation state: at most one Brain call per conversation at a time.
	inFlight bool
	stale    bool // set when a message arrives during a generation

	// Follow-on state (see Config.FollowOnWindow). engagedUntil is zero when
	// Claude is not following the conversation.
	engagedUntil   time.Time
	followOnSilent int // follow-on turns in a row in which Claude stayed silent
}

// snapshot is the input to one generation, captured under the lock.
type snapshot struct {
	req Request
	n   int // how many triggers this turn answers
}

// Engine is the conversation engine. It is safe for concurrent use: the
// Discord adapter may call HandleMessage from any goroutine, and timer
// callbacks arrive on their own goroutines under RealClock.
type Engine struct {
	cfg   Config
	chat  Chat
	brain Brain
	clock Clock

	mu          sync.Mutex
	convs       map[ConvKey]*conversation
	convLimiter *WindowLimiter
	userLimiter *WindowLimiter
	daily       DailyBudget
	paused      bool
	// stateErr explains why the engine started paused when the state file
	// could not be loaded; it is shown by the status command and cleared by
	// resume.
	stateErr string
	stats    Stats
}

// New creates an Engine. clock may be nil, meaning RealClock.
func New(cfg Config, chat Chat, brain Brain, clock Clock) *Engine {
	if cfg.Policy == nil {
		panic("engine: Config.Policy is required")
	}
	if clock == nil {
		clock = RealClock{}
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.SelfName == "" {
		cfg.SelfName = "Claude"
	}
	e := &Engine{
		cfg:         cfg,
		chat:        chat,
		brain:       brain,
		clock:       clock,
		convs:       make(map[ConvKey]*conversation),
		convLimiter: NewWindowLimiter(cfg.ConvRepliesPerMinute, time.Minute),
		userLimiter: NewWindowLimiter(cfg.UserAddressesPerWindow, cfg.UserWindow),
		daily:       DailyBudget{MaxReplies: cfg.DailyMaxReplies, MaxUSD: cfg.DailyMaxUSD, Location: cfg.Location},
	}
	e.loadState()
	return e
}

// loadState restores the persisted budget and pause flag. If the state
// cannot be loaded, the engine starts paused instead of with a fresh daily
// budget, so that a damaged state file can never reset the spending cap
// without the owner noticing. Nothing is written back until the owner
// resumes (or pauses) the bot, so the damaged file stays in place for
// inspection and every restart before then also starts paused.
func (e *Engine) loadState() {
	if e.cfg.State == nil {
		return
	}
	st, err := e.cfg.State.Load()
	if err != nil {
		e.paused = true
		e.stateErr = "the state file could not be read"
		e.logf("starting paused: %v", err)
		return
	}
	e.daily.Restore(st.Budget)
	e.paused = st.Paused
	if e.paused {
		e.logf("starting paused, as the owner left it")
	}
}

// saveStateLocked writes the persisted fields after a change. The caller
// holds e.mu, which keeps saves in order; at this bot's volume (at most a
// few saves a minute) holding the lock during a small file write is fine.
// A failed save is logged and otherwise ignored: the in-memory budget still
// applies until the next restart.
func (e *Engine) saveStateLocked() {
	if e.cfg.State == nil {
		return
	}
	st := State{
		Version: StateVersion,
		Budget:  e.daily.Snapshot(e.clock.Now()),
		Paused:  e.paused,
	}
	if err := e.cfg.State.Save(st); err != nil {
		e.logf("saving state failed: %v", err)
	}
}

// Stats returns a copy of the engine's counters.
func (e *Engine) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

// Transcript returns the rendered transcript of a conversation (for tests,
// debugging and the simulator).
func (e *Engine) Transcript(key ConvKey) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.convs[key]; c != nil {
		return c.history.Render(e.cfg.SelfName)
	}
	return ""
}

// conv returns the conversation for a message, creating it if needed. The
// caller holds e.mu.
func (e *Engine) conv(m Message) *conversation {
	key := m.Key()
	c := e.convs[key]
	if c == nil {
		c = &conversation{
			key:       key,
			channelID: m.ChannelID,
			history:   e.newHistory(),
		}
		e.convs[key] = c
	}
	return c
}

// HandleMessage is the entry point for every new message the adapter sees.
func (e *Engine) HandleMessage(m Message) {
	e.mu.Lock()
	d := e.cfg.Policy.Classify(m)
	if d == Ignore {
		e.mu.Unlock()
		return
	}
	e.stats.Seen++
	now := e.clock.Now()
	if m.Time.IsZero() {
		m.Time = now
	}
	c := e.conv(m)
	c.history.Add(Entry{
		ID:         m.ID,
		AuthorID:   m.AuthorID,
		AuthorName: m.AuthorName,
		IsSelf:     m.AuthorID == e.cfg.Policy.BotUserID,
		Content:    m.Content,
		Time:       m.Time,
		ReplyToID:  replyToID(m),
		ReplyTo:    e.replyEntry(m),
	})

	if d == OwnerCommand {
		answer := e.runCommandLocked(c, m)
		e.mu.Unlock()
		if _, err := e.chat.Send(context.Background(), m.ChannelID, answer, m.ID); err != nil {
			e.logf("command reply failed in %s: %v", c.key, err)
		}
		return
	}

	// Claude's own echoed messages need nothing more.
	if m.AuthorID == e.cfg.Policy.BotUserID {
		e.mu.Unlock()
		return
	}

	// Anything said while Claude is thinking makes the draft potentially
	// out of date.
	if c.inFlight {
		c.stale = true
	}

	// If Claude is following this conversation, this message keeps the
	// follow-on window open.
	engaged := e.engagedLocked(c, now)
	if engaged {
		c.engagedUntil = now.Add(e.cfg.FollowOnWindow)
	}

	wantsTurn := false
	switch d {
	case Direct:
		if e.userLimiter.Take(m.AuthorID, now) {
			c.triggers = append(c.triggers, pending{msg: m, direct: true})
			wantsTurn = true
		} else {
			e.stats.Limited++
			e.logf("per-user limit: not answering a message in %s", c.key)
		}
	case NameMention:
		// A soft address: offered to Claude, charged to the sender like a
		// direct address, and also a follow-on trigger when Claude is
		// already following, so that a reply to it keeps the window open.
		// On its own it never starts following.
		if e.userLimiter.Take(m.AuthorID, now) {
			c.triggers = append(c.triggers, pending{msg: m, mentioned: true, followOn: engaged})
			wantsTurn = true
		} else {
			e.stats.Limited++
			e.logf("per-user limit: not answering a message in %s", c.key)
		}
	case RecordOnly:
		if engaged && !e.cfg.Policy.isCommand(m.Content) {
			// A possible continuation of a discussion Claude is part of.
			// Someone else's attempt at an owner command is not one.
			c.triggers = append(c.triggers, pending{msg: m, followOn: true})
			wantsTurn = true
		}
	}

	// A message that wants an answer starts (or extends) the quiet-period
	// wait; so does any message arriving while a wait is already running,
	// because the person may not have finished their thought.
	if wantsTurn || c.timer != nil {
		e.armLocked(c)
	}
	e.mu.Unlock()
}

// engagedLocked reports whether Claude is following conversation c at time
// now. The caller holds e.mu.
func (e *Engine) engagedLocked(c *conversation, now time.Time) bool {
	return e.cfg.FollowOnWindow > 0 && !c.engagedUntil.IsZero() && !now.After(c.engagedUntil)
}

// HandleEdit applies an edited message's new text to the transcript.
func (e *Engine) HandleEdit(m Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.convs[m.Key()]; c != nil {
		c.history.Edit(m.ID, m.Content)
	}
}

// HandleDelete removes a deleted message from the transcript.
func (e *Engine) HandleDelete(key ConvKey, messageID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.convs[key]; c != nil {
		c.history.Delete(messageID)
	}
}

// armLocked (re)starts the quiet-period timer for c. The caller holds e.mu.
func (e *Engine) armLocked(c *conversation) {
	now := e.clock.Now()
	if c.timer == nil {
		c.firstPending = now
	} else {
		c.timer.Stop()
	}
	wait := e.cfg.QuietPeriod
	if deadline := c.firstPending.Add(e.cfg.MaxWait); now.Add(wait).After(deadline) {
		wait = deadline.Sub(now)
		if wait < 0 {
			wait = 0
		}
	}
	c.timerGen++
	gen, key := c.timerGen, c.key
	c.timer = e.clock.AfterFunc(wait, func() { e.onTimer(key, gen) })
}

// onTimer runs when a conversation's quiet period ends.
func (e *Engine) onTimer(key ConvKey, gen int) {
	e.mu.Lock()
	c := e.convs[key]
	if c == nil || gen != c.timerGen {
		// Superseded by a later re-arm (Stop raced with firing).
		e.mu.Unlock()
		return
	}
	c.timer = nil
	if c.inFlight {
		// A generation is running; it will notice and regenerate, or re-arm
		// afterwards for whatever it did not cover.
		c.stale = true
		e.mu.Unlock()
		return
	}
	snap, ok := e.startTurnLocked(c)
	e.mu.Unlock()
	if ok {
		e.runTurn(c, snap)
	}
}

// startTurnLocked applies the turn-level limits and, if the turn may proceed,
// marks the conversation in flight and captures its input. The caller holds
// e.mu.
func (e *Engine) startTurnLocked(c *conversation) (snapshot, bool) {
	if len(c.triggers) == 0 {
		return snapshot{}, false
	}
	now := e.clock.Now()
	reason := ""
	if e.paused {
		reason = "paused"
	} else if out, why := e.daily.Exhausted(now); out {
		reason = why
	} else if !e.convLimiter.Allow(string(c.key), now) {
		reason = "per-conversation limit"
	}
	if reason != "" {
		// Go quiet rather than post an error; the owner can ask why.
		e.stats.Limited++
		e.logf("%s: not answering %d message(s) in %s", reason, len(c.triggers), c.key)
		c.triggers = nil
		return snapshot{}, false
	}
	c.inFlight = true
	c.stale = false
	return e.snapshotLocked(c), true
}

// snapshotLocked captures the Brain request for c's current state. The
// caller holds e.mu.
func (e *Engine) snapshotLocked(c *conversation) snapshot {
	req := Request{
		Conv:         c.key,
		SystemPrompt: e.cfg.SystemPrompt,
		Transcript:   c.history.Render(e.cfg.SelfName),
		Quoted:       RenderEntries(c.history.Quoted(MaxQuotedMessages), e.cfg.SelfName),
		SelfName:     e.cfg.SelfName,
		BudgetUSD:    e.daily.RemainingUSD(e.clock.Now()),
	}
	for _, p := range c.triggers {
		req.Triggers = append(req.Triggers, p.msg)
		if p.direct {
			req.Direct = true
		}
		if p.mentioned {
			req.Mentioned = true
		}
		if p.followOn {
			req.FollowOn = true
		}
	}
	return snapshot{req: req, n: len(c.triggers)}
}

// runTurn performs one turn: typing indicator (on direct turns only), Brain
// call (regenerating once if the conversation moved on meanwhile), then
// sending. It is called without e.mu held.
func (e *Engine) runTurn(c *conversation, snap snapshot) {
	ctx := context.Background()

	// The typing indicator is shown only when someone addressed Claude
	// directly, because then an answer is expected and usually comes.
	// Follow-on turns and name mentions often end in silence, and showing
	// "Claude is typing" before saying nothing reads as a glitch and draws
	// attention to Claude in exactly the turns where it chose to stay out.
	// The indicator is stopped before the first piece is sent (posting
	// clears it on Discord anyway) and whenever the turn ends.
	var stopTyping func()
	startTyping := func() {
		if stopTyping == nil && snap.req.Direct {
			stopTyping = e.chat.Typing(ctx, c.channelID)
		}
	}
	endTyping := func() {
		if stopTyping != nil {
			stopTyping()
		}
	}
	defer endTyping()

	for attempt := 0; ; attempt++ {
		// A regenerated turn may have become direct (someone addressed
		// Claude while it was thinking), so check again on each attempt.
		startTyping()
		reply, err := e.brain.Respond(ctx, snap.req)

		e.mu.Lock()
		now := e.clock.Now()
		e.stats.Turns++
		e.daily.AddCost(now, reply.CostUSD)
		e.saveStateLocked()

		if errors.Is(err, ErrBudgetExhausted) {
			// The Brain stopped its tool loop because the next API call
			// would have gone over the remaining budget.
			e.stats.Limited++
			e.logf("daily spending limit reached during a turn in %s", c.key)
			e.finishLocked(c, snap.n)
			e.mu.Unlock()
			return
		}
		if err != nil {
			e.stats.Errors++
			e.logf("brain error in %s: %v", c.key, err)
			e.finishLocked(c, snap.n)
			e.mu.Unlock()
			return
		}

		// If people kept talking while Claude was thinking, the draft may
		// answer a conversation that has moved on. Redo it once with the
		// newer transcript; never more, so a busy channel cannot trap the
		// engine in a loop.
		//
		// A regeneration is a second Brain call, so it must fit the budget
		// too. If the first call used up the day's budget, post the draft
		// as it is: it has already been paid for, and sending it costs
		// nothing more.
		if c.stale && attempt == 0 {
			if out, why := e.daily.Exhausted(now); out {
				e.logf("%s: not regenerating in %s; posting the first draft", why, c.key)
				c.stale = false
			} else {
				c.stale = false
				e.stats.Regenerated++
				snap = e.snapshotLocked(c)
				e.mu.Unlock()
				continue
			}
		}

		if reply.Silent || strings.TrimSpace(reply.Text) == "" {
			e.stats.Silent++
			if snap.req.FollowOn && !snap.req.Direct {
				// Claude passed on a possible continuation. After enough of
				// these in a row, stop following until addressed again.
				c.followOnSilent++
				if e.cfg.FollowOnMaxSilent > 0 && c.followOnSilent >= e.cfg.FollowOnMaxSilent {
					c.engagedUntil = time.Time{}
					c.followOnSilent = 0
					e.logf("stopped following %s after %d silent turns", c.key, e.cfg.FollowOnMaxSilent)
				}
			}
			e.finishLocked(c, snap.n)
			e.mu.Unlock()
			return
		}
		pieces := SplitMessage(ScrubMentions(reply.Text), e.cfg.MaxPieceChars, e.cfg.MaxPieces)
		e.mu.Unlock()
		endTyping()

		// Send outside the lock: sending can be slow and must not block
		// incoming messages. The first piece is a Discord reply to the last
		// message that prompted the turn.
		replyTo := ""
		if len(snap.req.Triggers) > 0 {
			replyTo = snap.req.Triggers[len(snap.req.Triggers)-1].ID
		}
		var sentIDs []string
		var sentText []string
		for i, p := range pieces {
			to := ""
			if i == 0 {
				to = replyTo
			}
			id, err := e.chat.Send(ctx, c.channelID, p, to)
			if err != nil {
				e.mu.Lock()
				e.stats.Errors++
				e.mu.Unlock()
				e.logf("send failed in %s: %v", c.key, err)
				break
			}
			sentIDs = append(sentIDs, id)
			sentText = append(sentText, p)
		}

		e.mu.Lock()
		now = e.clock.Now()
		for i := range sentIDs {
			ent := Entry{ID: sentIDs[i], AuthorID: e.cfg.Policy.BotUserID, IsSelf: true, Content: sentText[i], Time: now}
			if i == 0 {
				// The first piece is sent as a Discord reply to the last
				// trigger, so the transcript labels it that way too.
				ent.ReplyToID = replyTo
			}
			c.history.Add(ent)
		}
		if len(sentIDs) > 0 {
			if e.cfg.FollowOnWindow > 0 && (snap.req.Direct || snap.req.FollowOn) {
				// Claude is now part of the discussion: follow it. A turn
				// prompted only by name mentions has neither flag set, so
				// it does not start following.
				c.engagedUntil = now.Add(e.cfg.FollowOnWindow)
				c.followOnSilent = 0
			}
			e.convLimiter.Record(string(c.key), now)
			e.daily.AddReply(now)
			e.saveStateLocked()
			e.stats.Replies++
		}
		e.finishLocked(c, snap.n)
		e.mu.Unlock()
		return
	}
}

// finishLocked ends a turn: it drops the triggers the turn covered, clears
// the in-flight state, and schedules another turn if messages that want an
// answer arrived after the turn's snapshot. The caller holds e.mu.
func (e *Engine) finishLocked(c *conversation, answered int) {
	if answered > len(c.triggers) {
		answered = len(c.triggers) // "forget" may have cleared them meanwhile
	}
	c.triggers = c.triggers[answered:]
	c.inFlight = false
	c.stale = false
	if len(c.triggers) > 0 && c.timer == nil {
		e.armLocked(c)
	}
}

// runCommandLocked executes an owner command and returns the text to post.
// The caller holds e.mu.
func (e *Engine) runCommandLocked(c *conversation, m Message) string {
	args := e.cfg.Policy.CommandArgs(m.Content)
	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "status":
		replies, usd := e.daily.Today(e.clock.Now())
		state := "listening"
		if e.paused {
			state = "paused"
			if e.stateErr != "" {
				state = "paused because " + e.stateErr + " (resuming starts today's budget from zero)"
			}
		}
		return fmt.Sprintf("Status: %s. Today: %d replies, about $%.2f spent. Since start: %d messages seen, %d replies, %d silent turns, %d withheld by limits, %d errors.",
			state, replies, usd, e.stats.Seen, e.stats.Replies, e.stats.Silent, e.stats.Limited, e.stats.Errors)
	case "pause":
		e.paused = true
		e.saveStateLocked()
		return "Paused. I'll keep listening but won't reply until you resume me."
	case "resume":
		e.paused = false
		e.stateErr = ""
		e.saveStateLocked()
		return "Resumed."
	case "forget":
		c.history.Clear()
		c.triggers = nil
		c.engagedUntil = time.Time{}
		c.followOnSilent = 0
		return "I've forgotten this conversation's history."
	default:
		return "Owner commands: status, pause, resume, forget."
	}
}

// logf writes a log line via the configured logger.
func (e *Engine) logf(format string, args ...any) {
	e.cfg.Logf(format, args...)
}

// MaxQuotedMessages caps how many out-of-window replied-to messages are
// quoted to Claude in one turn.
const MaxQuotedMessages = 3

// replyToID returns the ID of the message m replies to, from whichever of
// the two reply fields the adapter filled in.
func replyToID(m Message) string {
	if m.ReplyToID != "" {
		return m.ReplyToID
	}
	if m.ReplyTo != nil {
		return m.ReplyTo.ID
	}
	return ""
}

// replyEntry turns the replied-to message the adapter supplied, if any, into
// a transcript entry. It returns nil when the adapter supplied none; History
// then looks the original up in the transcript. The content is shortened to
// MaxQuotedChars by History.Add.
func (e *Engine) replyEntry(m Message) *Entry {
	if m.ReplyTo == nil {
		return nil
	}
	r := m.ReplyTo
	return &Entry{
		ID:         r.ID,
		AuthorID:   r.AuthorID,
		AuthorName: r.AuthorName,
		IsSelf:     e.cfg.Policy.BotUserID != "" && r.AuthorID == e.cfg.Policy.BotUserID,
		Content:    r.Content,
		Time:       r.Time,
	}
}

// newHistory returns an empty transcript with the configured budgets and
// gap-marker setting.
func (e *Engine) newHistory() *History {
	h := NewHistory(e.cfg.HistoryChars, e.cfg.HistoryEntries, e.cfg.MaxEntryChars)
	h.GapMarkerAfter = e.cfg.GapMarkerAfter
	return h
}
