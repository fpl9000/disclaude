package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests for review issue 12 (operations): owner commands answered by DM
// and kept out of the transcript, and a clean shutdown.

// dm builds a direct message to the bot in the DM channel "dm-fran".
func dm(id, author, content string) Message {
	return Message{ID: id, ChannelID: "dm-fran", AuthorID: author, AuthorName: author, Content: content, IsDM: true}
}

// If the owner cannot be sent a DM, the command still takes effect, the
// command gets a ⚠️ instead of a ✅, and nothing is posted in the channel.
func TestCommandDMFailure(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	h.chat.DMErr = errors.New("cannot send messages to this user")
	h.eng.HandleMessage(msg("c1", "fran", "!disclaude pause", false))
	if !h.eng.paused {
		t.Fatal("pause did not take effect")
	}
	if r := h.chat.Reactions(); len(r) != 1 || r[0].Emoji != "⚠️" || r[0].MessageID != "c1" {
		t.Fatalf("reactions: %+v", r)
	}
	if n := len(h.chat.Sent()); n != 0 {
		t.Fatalf("answer fell back to the channel (%d sends)", n)
	}
	if s := h.eng.Stats(); s.Errors != 1 {
		t.Fatalf("Errors = %d, want 1", s.Errors)
	}
}

// A command sent by DM is answered in the DM with no reaction, and neither
// the command nor the answer's echo enters the DM conversation's
// transcript, whether the echo arrives before SendDM returns or after.
func TestCommandByDM(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	echo := func(text string) Message {
		return Message{ID: "echo", ChannelID: "dm-fran", AuthorID: "bot", AuthorName: "Claude", Content: text, IsDM: true}
	}

	// Echo delivered while SendDM is still running.
	h.chat.OnDM = func(d SentDM) { h.eng.HandleMessage(echo(d.Text)) }
	h.eng.HandleMessage(dm("c1", "fran", "!disclaude status"))
	h.chat.OnDM = nil

	// Echo delivered after SendDM returned.
	h.eng.HandleMessage(dm("c2", "fran", "!disclaude status"))
	dms := h.chat.DMs()
	if len(dms) != 2 {
		t.Fatalf("want 2 DMs, got %+v", dms)
	}
	h.eng.HandleMessage(echo(dms[1].Text))

	if r := h.chat.Reactions(); len(r) != 0 {
		t.Fatalf("a DM command got a reaction: %+v", r)
	}
	if tr := h.eng.Transcript("dm:dm-fran"); tr != "" {
		t.Fatalf("command or answer in the DM transcript:\n%s", tr)
	}
	if n := len(h.eng.dmEchoes); n != 0 {
		t.Fatalf("%d echoes still awaited", n)
	}

	// Ordinary DMs, and Claude's ordinary DM replies, are still recorded.
	h.eng.HandleMessage(dm("d1", "fran", "Claude, hi"))
	h.eng.HandleMessage(echo("Hello!"))
	tr := h.eng.Transcript("dm:dm-fran")
	if !strings.Contains(tr, "Claude, hi") || !strings.Contains(tr, "Hello!") {
		t.Fatalf("DM conversation not recorded:\n%s", tr)
	}
}

// count returns how many times the state was saved.
func (m *memStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saves
}

// opsEngine is an engine whose Brain is supplied by the test, for the
// shutdown tests, which need a Brain that blocks.
type opsEngine struct {
	eng   *Engine
	chat  *FakeChat
	clock *FakeClock
	store *memStore
}

func newOpsEngine(t *testing.T, store *memStore, brain BrainFunc) *opsEngine {
	t.Helper()
	o := &opsEngine{chat: &FakeChat{}, clock: NewFakeClock(t0), store: store}
	cfg := DefaultConfig()
	cfg.Policy = testPolicy()
	cfg.Logf = func(string, ...any) {}
	cfg.State = store
	o.eng = New(cfg, o.chat, brain, o.clock)
	return o
}

// closing reports whether Shutdown has begun.
func (o *opsEngine) closing() bool {
	o.eng.mu.Lock()
	defer o.eng.mu.Unlock()
	return o.eng.closing
}

// startTurn sends a direct address and runs the quiet-period timer on a
// goroutine (the turn runs on it, inside Advance), returning a channel that
// is closed when the turn has ended.
func (o *opsEngine) startTurn() chan struct{} {
	ended := make(chan struct{})
	go func() {
		o.eng.HandleMessage(msg("a1", "sam", "@Claude what's the time?", true))
		o.clock.Advance(4 * time.Second)
		close(ended)
	}()
	return ended
}

// waitFor polls cond for up to two seconds of real time.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A turn that finishes within the grace period posts its answer; input
// arriving during the shutdown is ignored; the state is saved at the end.
func TestShutdownLetsRunningTurnFinish(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	o := newOpsEngine(t, &memStore{}, func(_ context.Context, req Request) (Reply, error) {
		close(started)
		<-release
		return Reply{Text: "Half past ten.", CostUSD: 0.01}, nil
	})
	ended := o.startTurn()
	<-started

	result := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result <- o.eng.Shutdown(ctx)
	}()
	waitFor(t, "shutdown to begin", o.closing)
	o.eng.HandleMessage(msg("a2", "alex", "@Claude me too", true))
	saves := o.store.count()
	close(release)

	if err := <-result; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	<-ended
	if sent := o.chat.Sent(); len(sent) != 1 || sent[0].Text != "Half past ten." {
		t.Fatalf("sends: %+v", sent)
	}
	if strings.Contains(o.eng.Transcript("ch:general"), "me too") {
		t.Fatal("a message arriving during the shutdown was taken")
	}
	if o.store.count() <= saves || o.store.get().Budget.USD != 0.01 {
		t.Fatalf("state not saved at shutdown: saves %d -> %d, %+v", saves, o.store.count(), o.store.get().Budget)
	}
}

// A turn still running when the grace period ends is cut off: nothing is
// posted (not even the error notice), its cost still counts, Shutdown says
// so, and the address is left for catch-up, which answers it after the
// restart.
func TestShutdownCutsOffSlowTurn(t *testing.T) {
	store := &memStore{}
	started := make(chan struct{})
	var once sync.Once
	o := newOpsEngine(t, store, func(ctx context.Context, req Request) (Reply, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return Reply{CostUSD: 0.02}, context.Cause(ctx)
	})
	ended := o.startTurn()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := o.eng.Shutdown(ctx)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want an error saying turns were cut off", err)
	}
	<-ended
	if sent := o.chat.Sent(); len(sent) != 0 {
		t.Fatalf("a cut-off turn posted: %+v", sent)
	}
	st := store.get()
	if st.Budget.USD != 0.02 {
		t.Fatalf("cost of the cut-off call not saved: %+v", st.Budget)
	}
	if _, ok := st.Addresses["ch:general"]; ok {
		t.Fatalf("cut-off address marked as dealt with: %+v", st.Addresses)
	}

	// After the restart, catch-up answers it.
	o2 := newOpsEngine(t, store, func(context.Context, Request) (Reply, error) {
		return Reply{Text: "Sorry, it's half past ten."}, nil
	})
	o2.clock.Advance(time.Minute)
	missed := msg("a1", "sam", "@Claude what's the time?", true)
	missed.Time = t0
	o2.eng.CatchUp([]Message{missed})
	o2.clock.Advance(4 * time.Second)
	if sent := o2.chat.Sent(); len(sent) != 1 || sent[0].ReplyTo != "a1" {
		t.Fatalf("catch-up after restart: %+v", sent)
	}
}

// Messages waiting out their quiet period are not answered by an engine
// that is shutting down, and are not marked as dealt with.
func TestShutdownDropsWaitingMessages(t *testing.T) {
	store := &memStore{}
	calls := 0
	o := newOpsEngine(t, store, func(context.Context, Request) (Reply, error) {
		calls++
		return Reply{Text: "hi"}, nil
	})
	o.eng.HandleMessage(msg("a1", "sam", "@Claude hello", true))
	if err := o.eng.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	o.clock.Advance(time.Minute)
	if calls != 0 {
		t.Fatalf("answered %d time(s) after shutdown", calls)
	}
	if store.count() != 1 || len(store.get().Addresses) != 0 {
		t.Fatalf("saves=%d addresses=%+v", store.saves, store.get().Addresses)
	}
	if err := o.eng.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

// A state file that could not be read is not overwritten at shutdown.
func TestShutdownKeepsUnreadableState(t *testing.T) {
	store := &memStore{loadErr: errors.New("bad JSON")}
	o := newOpsEngine(t, store, func(context.Context, Request) (Reply, error) { return Reply{}, nil })
	if err := o.eng.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if n := store.count(); n != 0 {
		t.Fatalf("damaged state overwritten at shutdown (%d saves)", n)
	}
}
