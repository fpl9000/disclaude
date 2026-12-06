package engine

import "time"

// WindowLimiter allows at most Limit events per key within any sliding window
// of length Window. The engine uses one keyed by conversation (replies per
// minute in a channel) and one keyed by user (direct addresses per person).
//
// It is not safe for concurrent use; the engine guards it with its lock.
type WindowLimiter struct {
	Limit  int           // maximum events per window; <= 0 means unlimited
	Window time.Duration // length of the sliding window

	events map[string][]time.Time
}

// NewWindowLimiter returns a limiter allowing limit events per window.
func NewWindowLimiter(limit int, window time.Duration) *WindowLimiter {
	return &WindowLimiter{Limit: limit, Window: window, events: make(map[string][]time.Time)}
}

// prune forgets events for key that have slid out of the window.
func (l *WindowLimiter) prune(key string, now time.Time) []time.Time {
	ev := l.events[key]
	cutoff := now.Add(-l.Window)
	i := 0
	for i < len(ev) && !ev[i].After(cutoff) {
		i++
	}
	ev = ev[i:]
	if len(ev) == 0 {
		delete(l.events, key)
	} else {
		l.events[key] = ev
	}
	return ev
}

// Allow reports whether one more event for key would be within the limit,
// without recording anything.
func (l *WindowLimiter) Allow(key string, now time.Time) bool {
	if l.Limit <= 0 {
		return true
	}
	return len(l.prune(key, now)) < l.Limit
}

// Record notes that an event for key happened at now.
func (l *WindowLimiter) Record(key string, now time.Time) {
	if l.Limit <= 0 {
		return
	}
	l.events[key] = append(l.prune(key, now), now)
}

// Take is Allow followed, if allowed, by Record.
func (l *WindowLimiter) Take(key string, now time.Time) bool {
	if !l.Allow(key, now) {
		return false
	}
	l.Record(key, now)
	return true
}

// Refund gives back one event for key recorded at t, so that it no longer
// counts against the limit. The engine uses it when a direct address took a
// per-user slot but its turn never ran (paused, out of budget, or over the
// per-conversation limit): the person was not answered, so the address
// should not count against them. It does nothing if no event was recorded
// at t (for example because it has already slid out of the window).
func (l *WindowLimiter) Refund(key string, t time.Time) {
	ev := l.events[key]
	for i := len(ev) - 1; i >= 0; i-- {
		if ev[i].Equal(t) {
			ev = append(ev[:i], ev[i+1:]...)
			break
		}
	}
	if len(ev) == 0 {
		delete(l.events, key)
	} else {
		l.events[key] = ev
	}
}

// Sweep forgets every key whose events have all slid out of the window. The
// per-key lists are only pruned when the key is used again, so without a
// sweep a key seen once (a person who spoke once, a channel that went
// quiet) would stay in the map for good.
func (l *WindowLimiter) Sweep(now time.Time) {
	for key := range l.events {
		l.prune(key, now) // deletes the key when nothing is left
	}
}

// Len returns the number of keys the limiter is tracking.
func (l *WindowLimiter) Len() int { return len(l.events) }

// DailyBudget caps replies and estimated spending per calendar day, in a
// configured time zone. Silent turns cost money too, so cost is recorded for
// every Brain call, while the reply count only increases when something is
// actually posted.
type DailyBudget struct {
	MaxReplies int            // <= 0 means unlimited
	MaxUSD     float64        // <= 0 means unlimited
	Location   *time.Location // nil means UTC

	day     string
	replies int
	usd     float64
}

// roll resets the counters when the calendar day changes.
func (b *DailyBudget) roll(now time.Time) {
	loc := b.Location
	if loc == nil {
		loc = time.UTC
	}
	d := now.In(loc).Format("2006-01-02")
	if d != b.day {
		b.day, b.replies, b.usd = d, 0, 0
	}
}

// Exhausted reports whether today's budget is used up, and which part.
func (b *DailyBudget) Exhausted(now time.Time) (bool, string) {
	b.roll(now)
	if b.MaxReplies > 0 && b.replies >= b.MaxReplies {
		return true, "daily reply limit"
	}
	if b.MaxUSD > 0 && b.usd >= b.MaxUSD {
		return true, "daily spending limit"
	}
	return false, ""
}

// AddCost records the estimated cost of one Brain call.
func (b *DailyBudget) AddCost(now time.Time, usd float64) {
	b.roll(now)
	b.usd += usd
}

// AddReply records one posted reply.
func (b *DailyBudget) AddReply(now time.Time) {
	b.roll(now)
	b.replies++
}

// RemainingUSD returns how much of today's spending cap is left, never less
// than zero. It returns 0 when there is no spending cap (MaxUSD <= 0); the
// caller must check MaxUSD to tell the two apart.
func (b *DailyBudget) RemainingUSD(now time.Time) float64 {
	b.roll(now)
	if b.MaxUSD <= 0 || b.usd >= b.MaxUSD {
		return 0
	}
	return b.MaxUSD - b.usd
}

// Snapshot returns today's counts in the form saved to the state file.
func (b *DailyBudget) Snapshot(now time.Time) BudgetState {
	b.roll(now)
	return BudgetState{Day: b.day, Replies: b.replies, USD: b.usd}
}

// Restore loads counts saved by Snapshot. Counts saved on an earlier day are
// discarded the next time the budget is used, because roll sees that the day
// has changed; counts from today carry on where they left off.
func (b *DailyBudget) Restore(s BudgetState) {
	b.day, b.replies, b.usd = s.Day, s.Replies, s.USD
}

// Today returns today's reply count and estimated spend.
func (b *DailyBudget) Today(now time.Time) (int, float64) {
	b.roll(now)
	return b.replies, b.usd
}
