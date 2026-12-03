package engine

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// memStore is an in-memory StateStore. loadErr, when set, is returned by
// Load to simulate a damaged state file.
type memStore struct {
	mu      sync.Mutex
	st      State
	saves   int
	loadErr error
}

func (m *memStore) Load() (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadErr != nil {
		return State{}, m.loadErr
	}
	return m.st, nil
}

func (m *memStore) Save(st State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st = st
	m.saves++
	return nil
}

func (m *memStore) get() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

// withStore returns a config modifier that sets a $0.05 daily cap and the
// given store.
func withStore(s *memStore) func(*Config) {
	return func(c *Config) {
		c.DailyMaxUSD = 0.05
		c.State = s
	}
}

// costly answers every turn with a $0.03 reply.
func costly(*harness, Request, int) (Reply, error) {
	return Reply{Text: "ok", CostUSD: 0.03}, nil
}

// ask sends a direct address from a new user and lets the turn run.
func ask(h *harness, n int) {
	h.eng.HandleMessage(msg(fmt.Sprintf("m%d", n), fmt.Sprintf("user%d", n), "hey", true))
	h.clock.Advance(15 * time.Second)
}

// A restart does not reset the day's spending: the second engine, loading
// the first one's state, refuses a turn the cap no longer allows.
func TestBudgetSurvivesRestart(t *testing.T) {
	store := &memStore{}
	h1 := newHarness(t, costly, withStore(store))
	ask(h1, 1)
	ask(h1, 2) // $0.06 spent: over the $0.05 cap
	if got := store.get().Budget; got.Replies != 2 || got.USD < 0.059 || got.Day == "" {
		t.Fatalf("saved budget = %+v", got)
	}

	h2 := newHarness(t, costly, withStore(store))
	ask(h2, 3)
	if n := len(h2.calls()); n != 0 {
		t.Fatalf("restarted engine called the brain %d times despite a spent budget", n)
	}
}

// Counts saved on an earlier day do not count against today.
func TestOldDayBudgetIsDiscarded(t *testing.T) {
	store := &memStore{st: State{Version: StateVersion, Budget: BudgetState{Day: "2000-01-01", Replies: 999, USD: 99}}}
	h := newHarness(t, costly, withStore(store))
	ask(h, 1)
	if n := len(h.chat.Sent()); n != 1 {
		t.Fatalf("yesterday's spending blocked today's reply (sent=%d)", n)
	}
	if got := store.get().Budget; got.Replies != 1 || got.Day == "2000-01-01" {
		t.Fatalf("saved budget = %+v", got)
	}
}

// The owner's pause survives a restart, and so does the resume.
func TestPauseSurvivesRestart(t *testing.T) {
	store := &memStore{}
	h1 := newHarness(t, reply("ok"), withStore(store))
	h1.eng.HandleMessage(msg("c1", "fran", "!disclaude pause", false))
	if !store.get().Paused {
		t.Fatal("pause was not saved")
	}

	h2 := newHarness(t, reply("ok"), withStore(store))
	ask(h2, 1)
	if n := len(h2.calls()); n != 0 {
		t.Fatal("restarted engine answered although the owner had paused it")
	}
	h2.eng.HandleMessage(msg("c2", "fran", "!disclaude resume", false))
	if store.get().Paused {
		t.Fatal("resume was not saved")
	}
}

// A state file that cannot be loaded starts the engine paused, says why in
// status, and writes nothing until the owner resumes.
func TestUnreadableStateStartsPaused(t *testing.T) {
	store := &memStore{loadErr: errors.New("bad JSON")}
	h := newHarness(t, reply("ok"), withStore(store))
	ask(h, 1)
	if n := len(h.calls()); n != 0 {
		t.Fatal("answered with an unreadable state file")
	}
	h.eng.HandleMessage(msg("c1", "fran", "!disclaude status", false))
	sent := h.chat.Sent()
	if last := sent[len(sent)-1].Text; !strings.Contains(last, "state file could not be read") {
		t.Fatalf("status does not explain the pause: %q", last)
	}
	if store.saves != 0 {
		t.Fatalf("damaged state was overwritten before the owner resumed (%d saves)", store.saves)
	}
	h.eng.HandleMessage(msg("c2", "fran", "!disclaude resume", false))
	if store.saves != 1 || store.get().Paused {
		t.Fatalf("resume did not save an unpaused state: %+v", store.get())
	}
	ask(h, 2)
	if n := len(h.calls()); n != 1 {
		t.Fatal("not answering after resume")
	}
}

// The Brain is told how much of the day's cap is left, and zero when there
// is no cap.
func TestBrainIsToldRemainingBudget(t *testing.T) {
	h := newHarness(t, costly, withStore(&memStore{}))
	ask(h, 1)
	ask(h, 2)
	calls := h.calls()
	if len(calls) != 2 || calls[0].BudgetUSD != 0.05 || calls[1].BudgetUSD < 0.0199 || calls[1].BudgetUSD > 0.0201 {
		t.Fatalf("budgets passed: %v, %v", calls[0].BudgetUSD, calls[1].BudgetUSD)
	}

	h2 := newHarness(t, costly, nil) // DefaultConfig has a cap; remove it
	h2.eng.cfg.DailyMaxUSD = 0
	h2.eng.daily.MaxUSD = 0
	ask(h2, 1)
	if b := h2.calls()[0].BudgetUSD; b != 0 {
		t.Fatalf("uncapped budget passed as %v, want 0", b)
	}
}

// When the first draft uses up the budget, the engine posts that draft
// instead of paying for a regeneration.
func TestNoRegenerationOverBudget(t *testing.T) {
	h := newHarness(t, func(h *harness, req Request, call int) (Reply, error) {
		if call == 1 {
			h.eng.HandleMessage(msg("m2", "alex", "Claude, also this", false))
		}
		return Reply{Text: fmt.Sprintf("draft %d", call), CostUSD: 0.06}, nil
	}, withStore(&memStore{}))
	h.eng.HandleMessage(msg("m1", "sam", "Claude, hi", false))
	h.clock.Advance(4 * time.Second)
	if n := len(h.calls()); n != 1 {
		t.Fatalf("brain called %d times, want 1 (no regeneration over budget)", n)
	}
	if sent := h.chat.Sent(); len(sent) != 1 || sent[0].Text != "draft 1" {
		t.Fatalf("unexpected sends: %+v", sent)
	}
}

// A Brain that stops its tool loop on the budget posts nothing, but its
// cost still counts and the turn is counted as limited, not as an error.
func TestBrainBudgetStop(t *testing.T) {
	store := &memStore{}
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{CostUSD: 0.04}, fmt.Errorf("round 3: %w", ErrBudgetExhausted)
	}, withStore(store))
	ask(h, 1)
	if n := len(h.chat.Sent()); n != 0 {
		t.Fatalf("sent %d messages after a budget stop", n)
	}
	if s := h.eng.Stats(); s.Limited != 1 || s.Errors != 0 {
		t.Fatalf("stats after budget stop: %+v", s)
	}
	if got := store.get().Budget.USD; got != 0.04 {
		t.Fatalf("saved spend = %v, want 0.04", got)
	}
}
