package engine

import "time"

// State is what the engine keeps across restarts, so that stopping and
// starting the bot (a reboot, a crash, a Windows update) does not reset the
// daily spending cap or silently resume a paused bot.
//
// The engine itself does no file I/O: it reads and writes State through the
// StateStore interface, and the program supplies an implementation (see
// package statefile for the JSON file used in production). Tests use an
// in-memory fake.
type State struct {
	// Version is the format version, StateVersion when written by this code.
	// A store must refuse a file whose version is newer than it understands.
	Version int `json:"version"`

	// Budget is today's spending and reply count.
	Budget BudgetState `json:"budget"`

	// Paused records the owner's pause command, so a restart does not
	// quietly resume a bot the owner paused.
	Paused bool `json:"paused"`

	// Addresses records, for each conversation, the newest direct address
	// the engine has dealt with (answered, chose silence for, or withheld
	// by a limit). Catch-up (see Engine.CatchUp) answers only direct
	// addresses newer than this, so a restart or reconnect never answers
	// the same message twice. Keyed by ConvKey; at most MaxAddressMarks
	// entries are kept, the oldest dropped first. Older state files have no
	// such field, which simply means nothing has been recorded yet.
	Addresses map[string]AddressMark `json:"addresses,omitempty"`
}

// AddressMark identifies one message: the newest direct address dealt with
// in a conversation.
type AddressMark struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
}

// newerThan reports whether a message with the given ID and time is newer
// than the mark. Messages are ordered by time; a message with the same time
// but another ID counts as newer, so that two messages posted in the same
// millisecond are not confused.
func (a AddressMark) newerThan(id string, t time.Time) bool {
	if a.ID == "" {
		return true
	}
	return t.After(a.Time) || (t.Equal(a.Time) && id != a.ID)
}

// MaxAddressMarks caps how many conversations' marks the state file keeps.
// This server has one channel, its threads and a few DMs, so the cap only
// matters if threads pile up over months.
const MaxAddressMarks = 200

// BudgetState is the persisted part of DailyBudget.
type BudgetState struct {
	// Day is the calendar day the counts belong to, as YYYY-MM-DD in the
	// engine's configured time zone (Config.Location). Counts from an
	// earlier day are discarded when loaded.
	Day string `json:"day"`

	// Replies is how many replies were posted on Day.
	Replies int `json:"replies"`

	// USD is the estimated spend on Day, from every Brain call, silent turns
	// and failed turns included.
	USD float64 `json:"usd"`
}

// StateVersion is the State format version this code writes.
const StateVersion = 1

// StateStore loads and saves the engine's State.
//
// Load returns the zero State and a nil error when nothing has been saved
// yet (the first run). Any other failure (an unreadable or corrupt file, or
// a version newer than StateVersion) is an error; the engine then starts
// paused rather than with a fresh daily budget, so a damaged file cannot
// reset the spending cap.
//
// Save must replace the stored state atomically, so that a crash or power
// loss during a write leaves either the old state or the new one, never a
// partial file. The engine calls Save while holding its lock, after every
// change to the persisted fields, so saves are never concurrent.
type StateStore interface {
	Load() (State, error)
	Save(State) error
}
