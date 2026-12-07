package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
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
	// The default of 3 suits a small, quiet server, and the slower pace
	// also limits how fast a lively discussion can spend the daily budget.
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

	// FollowOnMaxReplies ends a follow-on window after this many replies
	// that nobody asked for directly: replies to follow-on turns, including
	// turns where someone used Claude's name without @mentioning it. The
	// count starts again when someone addresses Claude directly (a DM, an
	// @mention or a reply to Claude), which also reopens the window. This
	// bounds how much Claude can say, and spend, in a discussion it was
	// drawn into once. Zero means no limit.
	FollowOnMaxReplies int

	// FollowOnReserve is the share of DailyMaxUSD that follow-on turns may
	// not spend, kept for messages where someone addresses Claude (directly
	// or by name). With the defaults, follow-on turns stop once $0.70 of the
	// day's $1.00 is spent, so a long discussion cannot leave everyone else
	// unanswered until midnight. A follow-on turn's Brain is also given only
	// the budget above the reserve. Zero turns the reserve off; it has no
	// effect when there is no spending cap.
	FollowOnReserve float64

	// CatchUpMaxAge is how old a missed direct address may be and still be
	// answered by catch-up (see Engine.CatchUp). Older ones are recorded as
	// context but not answered, because a reply hours late usually lands in
	// a conversation that has moved on. Zero turns catch-up answers off;
	// missed messages are then only recorded.
	CatchUpMaxAge time.Duration

	// EditAddressMaxAge is how old a message may be when an edit turns it
	// into a direct address (for example by adding an @mention) and still
	// start a turn (see Engine.HandleEdit). Zero means edits never start
	// turns; they only change the transcript.
	EditAddressMaxAge time.Duration

	// IdleConversationTTL is how long a conversation may go without a new
	// message before the engine forgets it: its transcript and follow-on
	// state are dropped from memory, as a restart would drop them. Without
	// it the engine would keep every thread and DM it has ever seen until
	// the process exits, which on a laptop that runs for months adds up.
	// A conversation that is waiting for or running a turn, or that Claude
	// is following, is never dropped. Zero keeps conversations forever.
	// The check runs at most once an hour (see sweepInterval), alongside
	// the pruning of rate-limit records and old catch-up marks.
	IdleConversationTTL time.Duration

	// MaxImagesPerTurn is how many pictures Claude may be shown in one turn
	// (see Request.Images). Zero turns image viewing off: attachments are
	// then only named in the text.
	MaxImagesPerTurn int

	// ImageLookback is how long before a turn's first trigger a picture may
	// have been posted and still be shown to Claude with it, so that a
	// question asked just after posting a picture can be answered.
	ImageLookback time.Duration

	// TurnTimeout bounds how long one Brain call may take, every API call
	// and tool round inside it included. When it passes, the engine cancels
	// the call's context; a Brain that does not return within a short grace
	// period after that is abandoned, so a hung request can never hold a
	// conversation's one in-flight turn open (which would leave Claude deaf
	// in that conversation until a restart). A regenerated turn gets a fresh
	// allowance. Zero means no limit.
	TurnTimeout time.Duration

	// SendTimeout bounds each Chat.Send call. Zero means no limit.
	SendTimeout time.Duration

	// ErrorNotice is posted, as a Discord reply, when a turn in which
	// someone addressed Claude directly fails (an API error or TurnTimeout),
	// so the person who asked is not left waiting for an answer that will
	// never come. It is a fixed text, so it costs nothing. Failed follow-on
	// and name-mention turns stay silent, as Claude might well have stayed
	// silent anyway. Empty means failures are always silent.
	ErrorNotice string

	// RefusalNotice is posted, as a Discord reply, when Claude declined to
	// answer a direct address (the Brain returned ErrRefused). Empty means
	// a refusal is silent, like a failure.
	RefusalNotice string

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
		ConvRepliesPerMinute:   3,
		UserAddressesPerWindow: 10,
		UserWindow:             10 * time.Minute,
		FollowOnWindow:         15 * time.Minute,
		FollowOnMaxSilent:      3,
		FollowOnMaxReplies:     4,
		FollowOnReserve:        0.30,
		CatchUpMaxAge:          6 * time.Hour,
		EditAddressMaxAge:      time.Hour,
		IdleConversationTTL:    30 * 24 * time.Hour,
		MaxImagesPerTurn:       3,
		ImageLookback:          5 * time.Minute,
		TurnTimeout:            2 * time.Minute,
		SendTimeout:            30 * time.Second,
		ErrorNotice:            "Sorry, I couldn't answer that just now. Please try again in a few minutes.",
		RefusalNotice:          "Sorry, I can't help with that one.",
		DailyMaxReplies:        300,
		DailyMaxUSD:            1.00,
	}
}

// Stats are simple counters for the owner's status command and for tests.
type Stats struct {
	Seen          int // messages classified as anything but Ignore
	Turns         int // Brain calls (including regenerations)
	Replies       int // turns that posted something
	Silent        int // turns where Claude chose to say nothing
	Regenerated   int // turns redone because the conversation moved on
	Limited       int // addresses or turns withheld by a rate limit or budget
	Errors        int // Brain or Chat failures
	CaughtUp      int // missed direct addresses offered to Claude by CatchUp
	EditAddresses int // edits that turned a message into a direct address and started a turn
	Timeouts      int // Brain calls cut off by TurnTimeout (also counted in Errors)
	Refusals      int // turns in which Claude declined to answer (ErrRefused)
	Notices       int // ErrorNotice or RefusalNotice messages posted
}

// pending is one message waiting for Claude's response.
type pending struct {
	msg       Message
	direct    bool
	mentioned bool // used Claude's name without otherwise addressing it
	followOn  bool // offered because Claude is following this conversation
	late      bool // a missed message offered by CatchUp
	// slotAt is when this message took a slot from its author's per-user
	// limit, or zero if it took none (follow-on triggers). If the turn is
	// dropped before it runs, the slot is given back (see refundLocked).
	slotAt time.Time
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
	engagedUntil    time.Time
	followOnSilent  int // follow-on turns in a row in which Claude stayed silent
	followOnReplies int // replies since someone last addressed Claude directly

	// lastActive is when the engine last received a message here, by the
	// engine's clock; the sweep forgets conversations idle for longer than
	// Config.IdleConversationTTL.
	lastActive time.Time
}

// snapshot is the input to one generation, captured under the lock.
type snapshot struct {
	req Request
	n   int // how many triggers this turn answers
	// humanDirect is true when at least one of the direct addresses in
	// the turn came from a person rather than an allowlisted bot. Only
	// such a turn starts follow-on mode (see followAfterReplyLocked).
	humanDirect bool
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
	// addresses is the newest direct address dealt with per conversation
	// (see State.Addresses); it is persisted with the rest of the state.
	addresses map[ConvKey]AddressMark
	// stateErr explains why the engine started paused when the state file
	// could not be loaded; it is shown by the status command and cleared by
	// resume.
	stateErr string
	stats    Stats

	// dmEchoes holds the text of command answers sent by DM whose echo
	// from the Gateway has not arrived yet, so that the echo can be kept
	// out of the DM conversation's transcript (see HandleMessage).
	dmEchoes []dmEcho

	// lastSweep is when sweepLocked last ran.
	lastSweep time.Time
	// ownerTag is SpeakerTag(Policy.OwnerID), and tagWarned the authors
	// already warned about for sharing it (see checkTagLocked).
	ownerTag  string
	tagWarned map[string]bool

	// base is the parent of every context the engine creates (Brain
	// calls, sends, typing). Shutdown cancels it, with ErrShuttingDown as
	// the cause, to cut off turns that outlast the shutdown grace period.
	base       context.Context
	cancelBase context.CancelCauseFunc
	// closing is set by Shutdown: no new input is taken and no new turn
	// starts. turns counts turns in progress, for Shutdown to wait on.
	closing bool
	turns   sync.WaitGroup
}

// dmEcho is a command answer sent by DM, waiting for its echo.
type dmEcho struct {
	text string
	at   time.Time
}

// dmEchoMaxAge is how long the engine waits for the echo of a DM it sent
// before it stops looking for it. The Gateway delivers echoes within a
// second or two; the limit only keeps the list from growing if an adapter
// never delivers them.
const dmEchoMaxAge = time.Minute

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
		addresses:   make(map[ConvKey]AddressMark),
		tagWarned:   make(map[string]bool),
	}
	if cfg.Policy.OwnerID != "" {
		e.ownerTag = SpeakerTag(cfg.Policy.OwnerID)
	}
	e.lastSweep = clock.Now()
	e.base, e.cancelBase = context.WithCancelCause(context.Background())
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
	for k, v := range st.Addresses {
		e.addresses[ConvKey(k)] = v
	}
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
	if len(e.addresses) > 0 {
		st.Addresses = make(map[string]AddressMark, len(e.addresses))
		for k, v := range e.addresses {
			st.Addresses[string(k)] = v
		}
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
	c.lastActive = e.clock.Now()
	return c
}

// HandleMessage is the entry point for every new message the adapter sees.
func (e *Engine) HandleMessage(m Message) {
	e.mu.Lock()
	d := e.cfg.Policy.Classify(m)
	if d == Ignore || e.closing {
		e.mu.Unlock()
		return
	}
	e.stats.Seen++
	now := e.clock.Now()
	if m.Time.IsZero() {
		m.Time = now
	}
	if now.Sub(e.lastSweep) >= sweepInterval {
		e.sweepLocked(now)
	}
	e.checkTagLocked(m)
	c := e.conv(m)

	if d == OwnerCommand {
		// Commands are kept out of the transcript: they are instructions
		// to the bot, not conversation, and Claude has no use for them.
		// The answer goes to the owner by DM, so status figures never
		// appear in a shared channel; see answerCommand.
		answer := e.runCommandLocked(c, m)
		e.dmEchoes = append(e.pruneEchoesLocked(now), dmEcho{text: answer, at: now})
		e.mu.Unlock()
		e.answerCommand(m, answer)
		return
	}

	if m.IsDM && m.AuthorID == e.cfg.Policy.BotUserID && e.takeEchoLocked(m.Content, now) {
		// The echo of a command answer sent by DM: not conversation.
		e.mu.Unlock()
		return
	}
	c.history.Add(e.entryFor(m))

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
	// follow-on window open. A message from an allowlisted bot does not:
	// two bots that each answer the other would otherwise keep Claude in
	// the conversation, and paying for turns, indefinitely. For the same
	// reason a bot's message is never offered as a possible continuation,
	// and a bot's direct address never starts following (see
	// followAfterReplyLocked); a bot can still address Claude directly,
	// within the per-user and per-conversation limits.
	engaged := e.engagedLocked(c, now)
	fromPerson := !m.AuthorIsBot
	if engaged && fromPerson {
		c.engagedUntil = now.Add(e.cfg.FollowOnWindow)
	}

	wantsTurn := false
	switch d {
	case Direct:
		if e.userLimiter.Take(m.AuthorID, now) {
			c.triggers = append(c.triggers, pending{msg: m, direct: true, slotAt: now})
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
			c.triggers = append(c.triggers, pending{msg: m, mentioned: true, followOn: engaged && fromPerson, slotAt: now})
			wantsTurn = true
		} else {
			e.stats.Limited++
			e.logf("per-user limit: not answering a message in %s", c.key)
		}
	case RecordOnly:
		if engaged && fromPerson && !e.cfg.Policy.isCommand(m.Content) {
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

// CatchUp hands the engine messages from Discord's history that the bot may
// have missed while it was not connected: the laptop was asleep, the
// network dropped, or the process was not running. The Discord adapter calls
// it on every Ready event (the first connection and every reconnect that
// could not resume the old session), for each conversation Claude listens
// in: the allowlisted channel, its active threads, and the DM channels of
// people allowed to DM the bot. For each it passes the most recent messages
// (about 50, fetched through REST), in any order and including messages the
// engine has already seen; the engine sorts them, ignores duplicates and
// decides what to do.
//
// For each conversation, CatchUp:
//
//   - Records the messages as context, as HandleMessage would, but only
//     those newer than the newest message already in the transcript, so the
//     transcript stays in time order. After a restart the transcript is
//     empty, so this is also the backfill the design describes.
//   - Finds the newest direct address that has not been dealt with: newer
//     than the conversation's mark (see State.Addresses), not answered by a
//     later message from Claude in the fetched history, and no older than
//     Config.CatchUpMaxAge. Only that one is offered to Claude, as a direct
//     address marked late, so that several hours offline cost one reply per
//     conversation, not one per missed message. Earlier missed addresses
//     still appear in the transcript, so Claude can answer them together.
//   - Never runs an owner command sent while the bot was away, and never
//     answers a name mention or ordinary chatter, which live messages may
//     only get through follow-on mode.
//
// The usual limits apply: the offered address is charged to its author's
// per-user limit, and the turn goes through the debounce, the per-
// conversation limit, the daily budget and the pause flag like any other.
func (e *Engine) CatchUp(msgs []Message) {
	sorted := append([]Message(nil), msgs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return
	}
	now := e.clock.Now()

	// Group by conversation, keeping time order within each.
	var order []ConvKey
	byConv := make(map[ConvKey][]Message)
	for _, m := range sorted {
		// Owner commands stay out of the transcript, as they do live.
		if d := e.cfg.Policy.Classify(m); d == Ignore || d == OwnerCommand {
			continue
		}
		k := m.Key()
		if _, ok := byConv[k]; !ok {
			order = append(order, k)
		}
		byConv[k] = append(byConv[k], m)
	}

	for _, k := range order {
		ms := byConv[k]
		c := e.conv(ms[0])

		// Record what is newer than the transcript's newest line.
		var newest time.Time
		if ents := c.history.Entries(); len(ents) > 0 {
			newest = ents[len(ents)-1].Time
		}
		for _, m := range ms {
			if m.Time.IsZero() || m.Time.After(newest) || newest.IsZero() {
				if c.history.Add(e.entryFor(m)) {
					e.stats.Seen++
				}
			}
		}

		// Find the newest unanswered direct address.
		if e.cfg.CatchUpMaxAge <= 0 {
			continue
		}
		mark := e.addresses[k]
		var pick *Message
		for i := len(ms) - 1; i >= 0; i-- {
			m := ms[i]
			if m.AuthorID == e.cfg.Policy.BotUserID {
				// Claude spoke after anything older: those were answered.
				break
			}
			if m.Time.IsZero() || !mark.newerThan(m.ID, m.Time) {
				break
			}
			if e.cfg.Policy.Classify(m) == Direct {
				pick = &ms[i]
				break
			}
		}
		if pick == nil {
			continue
		}
		if now.Sub(pick.Time) > e.cfg.CatchUpMaxAge {
			e.logf("catch-up: missed address in %s is too old to answer", k)
			continue
		}
		if c.hasTrigger(pick.ID) {
			continue // already waiting for an answer
		}
		if !e.userLimiter.Take(pick.AuthorID, now) {
			e.stats.Limited++
			e.logf("per-user limit: not catching up a message in %s", k)
			continue
		}
		e.stats.CaughtUp++
		e.logf("catch-up: answering a missed address in %s", k)
		c.triggers = append(c.triggers, pending{msg: *pick, direct: true, late: true, slotAt: now})
		if !c.inFlight {
			e.armLocked(c)
		} else {
			c.stale = true
		}
	}
}

// hasTrigger reports whether the message with the given ID is already
// waiting for an answer.
func (c *conversation) hasTrigger(id string) bool {
	for _, p := range c.triggers {
		if p.msg.ID == id {
			return true
		}
	}
	return false
}

// markHandledLocked records that the direct addresses among ts have been
// dealt with (answered, met with silence, or withheld by a limit), so that
// catch-up never answers them again, and saves the state if the mark moved.
// The caller holds e.mu.
func (e *Engine) markHandledLocked(c *conversation, ts []pending) {
	mark, changed := e.addresses[c.key], false
	for _, p := range ts {
		if !p.direct || p.msg.Time.IsZero() {
			continue
		}
		if mark.newerThan(p.msg.ID, p.msg.Time) {
			mark, changed = AddressMark{ID: p.msg.ID, Time: p.msg.Time}, true
		}
	}
	if !changed {
		return
	}
	e.addresses[c.key] = mark
	// Keep the state file small: drop the oldest marks beyond the cap.
	for len(e.addresses) > MaxAddressMarks {
		var oldestKey ConvKey
		var oldest time.Time
		first := true
		for k, v := range e.addresses {
			if first || v.Time.Before(oldest) {
				oldestKey, oldest, first = k, v.Time, false
			}
		}
		delete(e.addresses, oldestKey)
	}
	// A damaged state file stays untouched until the owner resumes or
	// pauses the bot (see loadState); the mark is kept in memory meanwhile.
	if e.stateErr == "" {
		e.saveStateLocked()
	}
}

// entryFor turns an incoming message into a transcript entry.
func (e *Engine) entryFor(m Message) Entry {
	return Entry{
		ID:          m.ID,
		AuthorID:    m.AuthorID,
		AuthorName:  m.AuthorName,
		IsSelf:      m.AuthorID == e.cfg.Policy.BotUserID,
		Content:     m.Text(),
		Time:        m.Time,
		Attachments: m.Attachments,
		ReplyToID:   replyToID(m),
		ReplyTo:     e.replyEntry(m),
	}
}

// engagedLocked reports whether Claude is following conversation c at time
// now. The caller holds e.mu.
func (e *Engine) engagedLocked(c *conversation, now time.Time) bool {
	return e.cfg.FollowOnWindow > 0 && !c.engagedUntil.IsZero() && !now.After(c.engagedUntil)
}

// HandleEdit applies an edited message's new text to the transcript. The
// adapter passes the whole message as it now stands, with its original
// posting time.
//
// Discord does not promise that an edit event carries the message's
// content, so an edit with no text and no attachments is ignored rather
// than allowed to blank the transcript line.
//
// An edit that turns a message into a direct address, typically by adding
// an @mention someone forgot, starts a turn as if the message had just been
// sent, provided that:
//
//   - the message is at most Config.EditAddressMaxAge old and is still in
//     the transcript;
//   - it was not already dealt with as a direct address (it is not waiting
//     for a turn, and it is not at or before the conversation's address
//     mark), so fixing a typo in a question Claude answered does not bring
//     a second answer;
//   - Claude has not posted anything since it, so an edit to a message the
//     conversation has moved past is left alone;
//   - its author's per-user limit allows it.
//
// A message already waiting for a turn just has its text updated, and is
// promoted to a direct address if the edit made it one.
func (e *Engine) HandleEdit(m Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.convs[m.Key()]
	if c == nil || e.closing {
		return
	}
	text := m.Text()
	if text == "" {
		return
	}
	if !c.history.Edit(m.ID, text) {
		return
	}
	if m.AuthorID == e.cfg.Policy.BotUserID || e.cfg.Policy.Classify(m) != Direct {
		e.refreshTriggerLocked(c, m, false)
		return
	}
	if e.refreshTriggerLocked(c, m, true) {
		return
	}
	now := e.clock.Now()
	switch {
	case e.cfg.EditAddressMaxAge <= 0, m.Time.IsZero(), now.Sub(m.Time) > e.cfg.EditAddressMaxAge:
		return
	case !e.addresses[c.key].newerThan(m.ID, m.Time):
		return
	case c.history.selfSpokeAfter(m.ID):
		return
	}
	if !e.userLimiter.Take(m.AuthorID, now) {
		e.stats.Limited++
		e.logf("per-user limit: not answering an edited message in %s", c.key)
		return
	}
	if c.inFlight {
		c.stale = true
	}
	e.stats.EditAddresses++
	c.triggers = append(c.triggers, pending{msg: m, direct: true, slotAt: now})
	e.armLocked(c)
}

// refreshTriggerLocked updates a message that is waiting for a turn with
// its edited version, promoting it to a direct address when direct is true.
// It reports whether the message was waiting. The caller holds e.mu.
func (e *Engine) refreshTriggerLocked(c *conversation, m Message, direct bool) bool {
	for i := range c.triggers {
		if c.triggers[i].msg.ID != m.ID {
			continue
		}
		c.triggers[i].msg = m
		if direct {
			// Addressed now, so no longer just a mention or a follow-on.
			c.triggers[i].direct = true
			c.triggers[i].mentioned, c.triggers[i].followOn = false, false
		}
		if c.inFlight {
			c.stale = true
		}
		return true
	}
	return false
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
	if e.closing {
		return // shutting down: no new turns
	}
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
	if e.closing {
		e.mu.Unlock()
		return
	}
	if c.inFlight {
		// A generation is running; it will notice and regenerate, or re-arm
		// afterwards for whatever it did not cover.
		c.stale = true
		e.mu.Unlock()
		return
	}
	snap, ok := e.startTurnLocked(c)
	if ok {
		// Counted under the lock, before Shutdown can set closing, so
		// that Shutdown's Wait always sees this turn.
		e.turns.Add(1)
	}
	e.mu.Unlock()
	if ok {
		defer e.turns.Done()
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
	} else if out, why := e.budgetBlockedLocked(followOnOnly(c.triggers), now); out {
		reason = why
	} else if !e.convLimiter.Allow(string(c.key), now) {
		reason = "per-conversation limit"
	}
	if reason != "" {
		// Go quiet rather than post an error; the owner can ask why.
		e.stats.Limited++
		e.logf("%s: not answering %d message(s) in %s", reason, len(c.triggers), c.key)
		e.markHandledLocked(c, c.triggers)
		e.refundLocked(c.triggers)
		c.triggers = nil
		return snapshot{}, false
	}
	c.inFlight = true
	c.stale = false
	return e.snapshotLocked(c), true
}

// location returns the configured time zone, or UTC when none is set.
func (e *Engine) location() *time.Location {
	if e.cfg.Location != nil {
		return e.cfg.Location
	}
	return time.UTC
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
		Now:          e.clock.Now().In(e.location()),
	}
	req.BudgetUSD = e.turnBudgetLocked(followOnOnly(c.triggers), e.clock.Now())
	humanDirect := false
	for _, p := range c.triggers {
		req.Triggers = append(req.Triggers, p.msg)
		if p.direct {
			req.Direct = true
			if !p.msg.AuthorIsBot {
				humanDirect = true
			}
		}
		if p.mentioned {
			req.Mentioned = true
		}
		if p.followOn {
			req.FollowOn = true
		}
		if p.late {
			req.Late = true
		}
	}
	req.Images = e.turnImagesLocked(c)
	return snapshot{req: req, n: len(c.triggers), humanDirect: humanDirect}
}

// turnImagesLocked picks the pictures to show Claude in a turn (see
// Request.Images): newest first, from the triggers, then from the messages
// they reply to, then from other people's (not Claude's) messages posted
// within Config.ImageLookback before the first trigger, up to
// Config.MaxImagesPerTurn, without repeats; it returns them oldest first.
// The caller holds e.mu.
func (e *Engine) turnImagesLocked(c *conversation) []Image {
	max := e.cfg.MaxImagesPerTurn
	if max <= 0 || len(c.triggers) == 0 {
		return nil
	}
	var out []Image
	seen := make(map[string]bool)
	add := func(msgID, authorID, authorName string, atts []Attachment) {
		for i := len(atts) - 1; i >= 0 && len(out) < max; i-- {
			a := atts[i]
			if !a.IsImage() || seen[a.URL] {
				continue
			}
			seen[a.URL] = true
			out = append(out, Image{Attachment: a, MessageID: msgID, AuthorID: authorID, AuthorName: authorName})
		}
	}
	entries := c.history.Entries()
	byID := make(map[string]Entry, len(entries))
	for _, en := range entries {
		if en.ID != "" {
			byID[en.ID] = en
		}
	}
	for i := len(c.triggers) - 1; i >= 0; i-- {
		m := c.triggers[i].msg
		add(m.ID, m.AuthorID, m.AuthorName, m.Attachments)
	}
	for i := len(c.triggers) - 1; i >= 0; i-- {
		m := c.triggers[i].msg
		if en, ok := byID[m.ID]; ok && en.ReplyTo != nil && !en.ReplyTo.IsSelf {
			add(en.ReplyTo.ID, en.ReplyTo.AuthorID, en.ReplyTo.AuthorName, en.ReplyTo.Attachments)
		}
	}
	first := c.triggers[0].msg.Time
	if e.cfg.ImageLookback > 0 && !first.IsZero() {
		for i := len(entries) - 1; i >= 0 && len(out) < max; i-- {
			en := entries[i]
			if en.IsSelf || en.Time.IsZero() || en.Time.After(first) {
				continue
			}
			if first.Sub(en.Time) > e.cfg.ImageLookback {
				break
			}
			add(en.ID, en.AuthorID, en.AuthorName, en.Attachments)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// runTurn performs one turn: typing indicator (on direct turns only), Brain
// call (regenerating once if the conversation moved on meanwhile), then
// sending. It is called without e.mu held.
func (e *Engine) runTurn(c *conversation, snap snapshot) {
	// ctx lives as long as the turn; the typing indicator is tied to it.
	// Each Brain call and each send gets its own deadline on top.
	ctx, cancelTurn := context.WithCancel(e.base)
	defer cancelTurn()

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
		reply, err := e.callBrain(c, snap.req)

		e.mu.Lock()
		now := e.clock.Now()
		e.stats.Turns++
		e.daily.AddCost(now, reply.CostUSD)
		e.saveStateLocked()

		if errors.Is(err, ErrBudgetExhausted) {
			// The Brain stopped its tool loop because the next API call
			// would have gone over the remaining budget.
			e.stats.Limited++
			if isFollowOnOnly(snap.req) && e.reserveUSD() > 0 {
				e.logf("follow-on budget (above the reserve) used up during a turn in %s", c.key)
			} else {
				e.logf("daily spending limit reached during a turn in %s", c.key)
			}
			e.finishLocked(c, snap.n)
			e.mu.Unlock()
			return
		}
		if errors.Is(err, ErrShuttingDown) {
			// Cut off by Shutdown. Nothing is posted, and the turn's
			// messages are not marked as dealt with, so catch-up answers
			// a direct address among them after the restart.
			e.logf("turn in %s was cut off by the shutdown", c.key)
			c.triggers = nil
			c.inFlight = false
			c.stale = false
			e.mu.Unlock()
			return
		}
		if err != nil {
			notice := e.cfg.ErrorNotice
			switch {
			case errors.Is(err, ErrRefused):
				// Not a failure: Claude (or a safety check on Anthropic's
				// side) declined. Any partial answer was discarded by the
				// Brain.
				e.stats.Refusals++
				e.logf("Claude declined to answer in %s", c.key)
				notice = e.cfg.RefusalNotice
			case errors.Is(err, ErrTurnTimeout):
				e.stats.Errors++
				e.stats.Timeouts++
				e.logf("turn in %s took longer than %v and was cut off", c.key, e.cfg.TurnTimeout)
			default:
				e.stats.Errors++
				e.logf("brain error in %s: %v", c.key, err)
			}
			if !snap.req.Direct {
				// Follow-on and name-mention turns fail quietly: nobody is
				// waiting for an answer, and Claude often says nothing in
				// them anyway.
				notice = ""
			}
			e.finishLocked(c, snap.n)
			e.mu.Unlock()
			if notice != "" {
				endTyping()
				e.sendNotice(c, lastTriggerID(snap.req), notice)
			}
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
		if c.stale && attempt == 0 && !e.closing {
			// The check uses the turn's current kind: if someone addressed
			// Claude meanwhile, the regenerated turn may use the reserve.
			if out, why := e.budgetBlockedLocked(followOnOnly(c.triggers), now); out {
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
					c.followOnReplies = 0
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
		replyTo := lastTriggerID(snap.req)
		var sentIDs []string
		var sentText []string
		for i, p := range pieces {
			to := ""
			if i == 0 {
				to = replyTo
			}
			sendCtx, cancel := e.deadline(e.cfg.SendTimeout, errSendTimeout)
			id, err := e.chat.Send(sendCtx, c.channelID, p, to)
			cancel()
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
		if len(sentIDs) == 0 && context.Cause(e.base) == ErrShuttingDown {
			// The shutdown cut the send off: as for a cut-off Brain call,
			// leave the turn's messages for catch-up.
			e.logf("the reply in %s was cut off by the shutdown", c.key)
			c.triggers = nil
			c.inFlight = false
			c.stale = false
			e.mu.Unlock()
			return
		}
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
			e.followAfterReplyLocked(c, snap, now)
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

// ErrTurnTimeout is the error a turn ends with when its Brain call took
// longer than Config.TurnTimeout. It is also the cause of the cancelled
// context the Brain sees (context.Cause).
var ErrTurnTimeout = errors.New("the turn took longer than its time limit")

// errSendTimeout is the cause of a send's cancelled context.
var errSendTimeout = errors.New("sending took longer than its time limit")

// brainGrace is how long the engine waits, after cancelling a Brain call
// that ran past TurnTimeout, for the Brain to return and report what the
// call cost, before abandoning it.
const brainGrace = 10 * time.Second

// shutdownBrainGrace is the same wait when Shutdown cut the call off.
const shutdownBrainGrace = time.Second

// ErrShuttingDown is the cause of the contexts Shutdown cancels, and the
// error a turn cut off by Shutdown ends with.
var ErrShuttingDown = errors.New("the bot is shutting down")

// deadline returns a context that is cancelled, with cause, once d has
// passed on the engine's clock (so tests can drive it with the fake clock),
// and a function that releases it early. d <= 0 means no deadline.
func (e *Engine) deadline(d time.Duration, cause error) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(e.base)
	if d <= 0 {
		return ctx, func() { cancel(nil) }
	}
	t := e.clock.AfterFunc(d, func() { cancel(cause) })
	return ctx, func() {
		t.Stop()
		cancel(nil)
	}
}

// brainResult carries a Brain call's outcome between goroutines.
type brainResult struct {
	reply Reply
	err   error
}

// callBrain makes one Brain call under Config.TurnTimeout. It is called
// without e.mu held.
//
// The Brain must return promptly once its context is cancelled; the
// production Brain passes the context to every API request, which the SDK
// abandons on cancellation. As a safeguard against a Brain that does not,
// the call runs on its own goroutine: if it has not returned brainGrace
// after the deadline, the turn ends without it, and whatever it reports when
// it does finally return is still added to the daily budget, because the API
// calls it made are billed whether or not anything was posted.
func (e *Engine) callBrain(c *conversation, req Request) (Reply, error) {
	ctx, release := e.deadline(e.cfg.TurnTimeout, ErrTurnTimeout)
	defer release()

	done := make(chan brainResult, 1)
	go func() {
		r, err := e.brain.Respond(ctx, req)
		done <- brainResult{r, err}
	}()
	finish := func(r brainResult) (Reply, error) {
		if r.err != nil && context.Cause(ctx) == ErrShuttingDown && !errors.Is(r.err, ErrShuttingDown) {
			return r.reply, fmt.Errorf("%w: %w", ErrShuttingDown, r.err)
		}
		if r.err != nil && context.Cause(ctx) == ErrTurnTimeout && !errors.Is(r.err, ErrTurnTimeout) {
			// The Brain gave up because of the deadline; say so, keeping
			// its own error for the log.
			return r.reply, fmt.Errorf("%w: %w", ErrTurnTimeout, r.err)
		}
		return r.reply, r.err
	}

	select {
	case r := <-done:
		return finish(r)
	case <-ctx.Done():
	}

	// The deadline passed, or the bot is shutting down. Give the Brain a
	// moment to notice and report what it spent; only a short one when
	// shutting down, because Windows ends the process about five seconds
	// after asking it to stop.
	wait, cause := brainGrace, ErrTurnTimeout
	if context.Cause(ctx) == ErrShuttingDown {
		wait, cause = shutdownBrainGrace, ErrShuttingDown
	}
	grace := make(chan struct{})
	t := e.clock.AfterFunc(wait, func() { close(grace) })
	select {
	case r := <-done:
		t.Stop()
		return finish(r)
	case <-grace:
	}

	e.logf("the brain did not stop when the turn in %s was cut off; abandoning it", c.key)
	go func() {
		r := <-done
		e.mu.Lock()
		e.daily.AddCost(e.clock.Now(), r.reply.CostUSD)
		e.saveStateLocked()
		e.mu.Unlock()
		e.logf("an abandoned turn in %s returned at last; its cost ($%.4f) was added to today's total", c.key, r.reply.CostUSD)
	}()
	return Reply{}, cause
}

// sendNotice posts a fixed ErrorNotice or RefusalNotice as a reply to
// replyTo and records it in the transcript, so Claude knows on later turns
// that the question was not answered, and so catch-up does not offer it
// again. It is called without e.mu held.
func (e *Engine) sendNotice(c *conversation, replyTo, text string) {
	ctx, cancel := e.deadline(e.cfg.SendTimeout, errSendTimeout)
	id, err := e.chat.Send(ctx, c.channelID, text, replyTo)
	cancel()

	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.stats.Errors++
		e.logf("send failed in %s: %v", c.key, err)
		return
	}
	e.stats.Notices++
	c.history.Add(Entry{ID: id, AuthorID: e.cfg.Policy.BotUserID, IsSelf: true, Content: text, ReplyToID: replyTo, Time: e.clock.Now()})
}

// lastTriggerID returns the ID of the message a turn's reply answers: the
// last of its triggers.
func lastTriggerID(req Request) string {
	if len(req.Triggers) == 0 {
		return ""
	}
	return req.Triggers[len(req.Triggers)-1].ID
}

// finishLocked ends a turn: it drops the triggers the turn covered, clears
// the in-flight state, and schedules another turn if messages that want an
// answer arrived after the turn's snapshot. The caller holds e.mu.
func (e *Engine) finishLocked(c *conversation, answered int) {
	if answered > len(c.triggers) {
		answered = len(c.triggers) // "forget" may have cleared them meanwhile
	}
	e.markHandledLocked(c, c.triggers[:answered])
	c.triggers = c.triggers[answered:]
	c.inFlight = false
	c.stale = false
	if len(c.triggers) > 0 && c.timer == nil {
		e.armLocked(c)
	}
}

// followAfterReplyLocked updates the follow-on state after Claude posted a
// reply. The caller holds e.mu.
//
//   - A reply to a direct address from a person starts (or restarts)
//     following, with a fresh count of follow-on replies. A direct address
//     from an allowlisted bot does not, so that bots cannot hold Claude in
//     a conversation; a turn of bot addresses alone changes nothing.
//   - A reply to a follow-on turn keeps following, unless it is the
//     FollowOnMaxReplies-th such reply since the last direct address; then
//     Claude stops following until someone addresses it directly again.
//   - A reply prompted only by name mentions (neither flag set) changes
//     nothing, so a name alone never starts following.
func (e *Engine) followAfterReplyLocked(c *conversation, snap snapshot, now time.Time) {
	if e.cfg.FollowOnWindow <= 0 {
		return
	}
	req := snap.req
	switch {
	case snap.humanDirect:
		c.engagedUntil = now.Add(e.cfg.FollowOnWindow)
		c.followOnSilent = 0
		c.followOnReplies = 0
	case req.FollowOn:
		c.followOnSilent = 0
		c.followOnReplies++
		if e.cfg.FollowOnMaxReplies > 0 && c.followOnReplies >= e.cfg.FollowOnMaxReplies {
			c.engagedUntil = time.Time{}
			c.followOnReplies = 0
			e.logf("stopped following %s after %d follow-on replies", c.key, e.cfg.FollowOnMaxReplies)
			return
		}
		c.engagedUntil = now.Add(e.cfg.FollowOnWindow)
	}
}

// refundLocked gives back the per-user slots taken by triggers whose turn
// was dropped before it ran, so that a pause, an exhausted budget or a busy
// channel does not also use up people's own allowance: they were not
// answered, so the addresses should not count against them. The caller
// holds e.mu.
func (e *Engine) refundLocked(ts []pending) {
	for _, p := range ts {
		if !p.slotAt.IsZero() {
			e.userLimiter.Refund(p.msg.AuthorID, p.slotAt)
		}
	}
}

// sweepInterval is how often sweepLocked runs. It runs from HandleMessage,
// so an idle bot does no work at all.
const sweepInterval = time.Hour

// sweepLocked forgets state that is no longer needed, so that memory and
// the state file do not grow for as long as the process runs:
//
//   - conversations idle for longer than Config.IdleConversationTTL, unless
//     a turn is waiting or running there or Claude is following it;
//   - rate-limit records that have slid out of their windows;
//   - catch-up marks (State.Addresses) older than both CatchUpMaxAge and
//     EditAddressMaxAge, which can no longer stop anything from being
//     answered twice, since every message they cover is too old to be
//     answered by catch-up or an edit anyway;
//   - DM echoes that never arrived.
//
// The caller holds e.mu.
func (e *Engine) sweepLocked(now time.Time) {
	e.lastSweep = now
	if ttl := e.cfg.IdleConversationTTL; ttl > 0 {
		for k, c := range e.convs {
			if c.inFlight || c.timer != nil || len(c.triggers) > 0 || e.engagedLocked(c, now) {
				continue
			}
			if now.Sub(c.lastActive) > ttl {
				delete(e.convs, k)
			}
		}
	}
	e.convLimiter.Sweep(now)
	e.userLimiter.Sweep(now)

	maxAge := e.cfg.CatchUpMaxAge
	if e.cfg.EditAddressMaxAge > maxAge {
		maxAge = e.cfg.EditAddressMaxAge
	}
	dropped := 0
	for k, m := range e.addresses {
		if now.Sub(m.Time) > maxAge {
			delete(e.addresses, k)
			dropped++
		}
	}
	if dropped > 0 && e.stateErr == "" {
		e.saveStateLocked()
	}
	e.dmEchoes = e.pruneEchoesLocked(now)
}

// checkTagLocked logs a warning, once per author, when someone other than
// the owner has the owner's speaker tag. The system prompt tells Claude
// which tag is the owner's, so such a person would look like the owner to
// Claude. With six-digit tags this should never happen by chance (about 1
// in 16.7 million per pair); if it does, the owner can change the tag
// length or remove the person from the allowlist. The caller holds e.mu.
func (e *Engine) checkTagLocked(m Message) {
	if e.ownerTag == "" || m.AuthorID == e.cfg.Policy.OwnerID || m.AuthorID == e.cfg.Policy.BotUserID || e.tagWarned[m.AuthorID] {
		return
	}
	if SpeakerTag(m.AuthorID) == e.ownerTag {
		e.tagWarned[m.AuthorID] = true
		e.logf("WARNING: %s (user %s) has the same speaker tag as the owner (#%s); Claude cannot tell them apart by tag", cleanName(m.AuthorName), m.AuthorID, e.ownerTag)
	}
}

// reserveUSD returns the part of the daily spending cap that follow-on
// turns may not use (see Config.FollowOnReserve), or 0 when there is no
// reserve or no cap.
func (e *Engine) reserveUSD() float64 {
	if e.cfg.DailyMaxUSD <= 0 || e.cfg.FollowOnReserve <= 0 {
		return 0
	}
	return e.cfg.DailyMaxUSD * e.cfg.FollowOnReserve
}

// budgetBlockedLocked reports whether today's budget rules out a turn, and
// why. Every turn stops at the daily caps; a turn in which nobody addressed
// Claude also stops at the reserve. The caller holds e.mu.
func (e *Engine) budgetBlockedLocked(followOnOnly bool, now time.Time) (bool, string) {
	if out, why := e.daily.Exhausted(now); out {
		return true, why
	}
	// The tolerance keeps floating-point rounding (1.00 - 0.70 is not
	// exactly 0.30) from letting a turn through when the reserve is reached
	// to the cent.
	const tolerance = 1e-9
	if r := e.reserveUSD(); followOnOnly && r > 0 && e.daily.RemainingUSD(now) <= r+tolerance {
		return true, "budget reserve for direct questions"
	}
	return false, ""
}

// turnBudgetLocked returns Request.BudgetUSD for a turn: what is left of
// today's spending cap, less the reserve when nobody addressed Claude in
// the turn. The caller holds e.mu.
func (e *Engine) turnBudgetLocked(followOnOnly bool, now time.Time) float64 {
	left := e.daily.RemainingUSD(now)
	if followOnOnly {
		left -= e.reserveUSD()
		if left < 0 {
			left = 0
		}
	}
	return left
}

// followOnOnly reports whether a set of pending messages holds only
// follow-on triggers: nobody addressed Claude directly or by name.
func followOnOnly(triggers []pending) bool {
	if len(triggers) == 0 {
		return false
	}
	for _, p := range triggers {
		if p.direct || p.mentioned {
			return false
		}
	}
	return true
}

// isFollowOnOnly is followOnOnly for a Request that has been built.
func isFollowOnOnly(req Request) bool {
	return req.FollowOn && !req.Direct && !req.Mentioned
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
		if !c.inFlight {
			// Waiting messages will not be answered now, so their authors
			// get their slots back. (While a turn is running, the messages
			// it is answering are still answered, so nothing is refunded.)
			e.refundLocked(c.triggers)
		}
		c.triggers = nil
		c.engagedUntil = time.Time{}
		c.followOnSilent = 0
		c.followOnReplies = 0
		return "I've forgotten the history of the conversation where you sent that."
	default:
		return "Owner commands: status, pause, resume, forget."
	}
}

// answerCommand sends an owner command's answer to the owner by DM and,
// when the command was typed in a channel, adds a ✅ reaction to it there so
// the owner can see it arrived. If the DM cannot be sent (for example
// because the owner's privacy settings refuse DMs from the bot), the
// command still took effect: the engine adds ⚠️ instead and logs the
// answer, and never falls back to posting it in the channel. It is called
// without e.mu held.
func (e *Engine) answerCommand(m Message, answer string) {
	ctx, cancel := e.deadline(e.cfg.SendTimeout, errSendTimeout)
	defer cancel()
	_, err := e.chat.SendDM(ctx, e.cfg.Policy.OwnerID, answer)
	emoji := "✅"
	if err != nil {
		e.mu.Lock()
		e.stats.Errors++
		e.dropEchoLocked(answer)
		e.mu.Unlock()
		e.logf("could not DM the owner the answer to a command (%v); the answer was: %s", err, answer)
		emoji = "⚠️"
	} else if m.IsDM {
		return // the answer is right there in the DM
	}
	rctx, rcancel := e.deadline(e.cfg.SendTimeout, errSendTimeout)
	defer rcancel()
	if err := e.chat.React(rctx, m.ChannelID, m.ID, emoji); err != nil {
		e.logf("could not react to a command in %s: %v", m.Key(), err)
	}
}

// pruneEchoesLocked drops DM echoes that are too old to still arrive and
// returns the rest. The caller holds e.mu.
func (e *Engine) pruneEchoesLocked(now time.Time) []dmEcho {
	kept := e.dmEchoes[:0]
	for _, x := range e.dmEchoes {
		if now.Sub(x.at) <= dmEchoMaxAge {
			kept = append(kept, x)
		}
	}
	return kept
}

// takeEchoLocked reports whether text is the echo of a command answer sent
// by DM, and if so stops waiting for it. The answer is registered before it
// is sent, so the echo is recognised even if the Gateway delivers it before
// SendDM returns. The caller holds e.mu.
func (e *Engine) takeEchoLocked(text string, now time.Time) bool {
	e.dmEchoes = e.pruneEchoesLocked(now)
	for i, x := range e.dmEchoes {
		if x.text == text {
			e.dmEchoes = append(e.dmEchoes[:i], e.dmEchoes[i+1:]...)
			return true
		}
	}
	return false
}

// dropEchoLocked stops waiting for the echo of a DM that was not sent. The
// caller holds e.mu.
func (e *Engine) dropEchoLocked(text string) {
	for i := len(e.dmEchoes) - 1; i >= 0; i-- {
		if e.dmEchoes[i].text == text {
			e.dmEchoes = append(e.dmEchoes[:i], e.dmEchoes[i+1:]...)
			return
		}
	}
}

// Shutdown stops the engine cleanly, for when the bot is told to exit
// (Ctrl+C, or Windows closing the console, logging off or shutting down).
//
//   - From the moment it is called, no new message, edit or catch-up is
//     taken and no new turn starts. Messages waiting out their quiet period
//     are dropped without being marked as dealt with, so catch-up answers a
//     direct address among them after the restart.
//   - A turn already running is given until ctx is done to finish and post
//     its answer; it does not regenerate.
//   - When ctx is done, any turn still running is cut off: its Brain call
//     and sends are cancelled (with ErrShuttingDown as the cause), nothing
//     is posted, and its messages are left for catch-up, as above. The
//     Brain gets shutdownBrainGrace to report what the call cost.
//   - Finally the state (budget, pause, catch-up marks) is saved.
//
// Shutdown returns nil if every turn finished, and an error if any had to
// be cut off. The caller should pick ctx's deadline to fit the platform:
// Windows ends a console program about five seconds after a close, logoff
// or shutdown signal, so the simulator (and the bot, in stage 2) give
// turns three seconds.
// Calling Shutdown again just waits for the first call's turns to end.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		e.turns.Wait()
		return nil
	}
	e.closing = true
	for _, c := range e.convs {
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		c.timerGen++ // a timer already firing will find itself superseded
		if !c.inFlight {
			c.triggers = nil
		}
	}
	e.mu.Unlock()

	done := make(chan struct{})
	go func() {
		e.turns.Wait()
		close(done)
	}()
	var err error
	select {
	case <-done:
	case <-ctx.Done():
		e.logf("shutting down: cutting off turns still running")
		e.cancelBase(ErrShuttingDown)
		<-done
		err = fmt.Errorf("shutdown cut off running turns: %w", context.Cause(ctx))
	}
	e.cancelBase(ErrShuttingDown)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stateErr == "" {
		// A state file that could not be read is left alone, as at
		// startup, until the owner resumes the bot.
		e.saveStateLocked()
	}
	return err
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
		ID:          r.ID,
		AuthorID:    r.AuthorID,
		AuthorName:  r.AuthorName,
		IsSelf:      e.cfg.Policy.BotUserID != "" && r.AuthorID == e.cfg.Policy.BotUserID,
		Content:     r.Text(),
		Time:        r.Time,
		Attachments: r.Attachments,
	}
}

// newHistory returns an empty transcript with the configured budgets and
// gap-marker setting.
func (e *Engine) newHistory() *History {
	h := NewHistory(e.cfg.HistoryChars, e.cfg.HistoryEntries, e.cfg.MaxEntryChars)
	h.GapMarkerAfter = e.cfg.GapMarkerAfter
	return h
}
