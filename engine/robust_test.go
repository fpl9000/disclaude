package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// spent returns today's estimated spend so far.
func spent(h *harness) float64 {
	h.eng.mu.Lock()
	defer h.eng.mu.Unlock()
	now := h.clock.Now()
	return h.eng.cfg.DailyMaxUSD - h.eng.daily.RemainingUSD(now)
}

// advanceUntil runs Advance(first) on its own goroutine, as the turn it
// starts may block in the Brain, then keeps advancing the fake clock in
// steps from the test's goroutine until that first Advance returns (or two
// seconds of real time pass). It is how a test drives a turn's time limit,
// whose timer can only fire while another goroutine advances the clock.
func advanceUntil(t *testing.T, h *harness, first, step time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		h.clock.Advance(first)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case <-done:
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the turn did not finish")
		}
		if len(h.calls()) > 0 {
			h.clock.Advance(step)
		}
		time.Sleep(time.Millisecond)
	}
}

// A failed turn after a direct address gets the fixed error notice as a
// reply, so the person is not left waiting, and the notice goes into the
// transcript.
func TestBrainErrorPostsNotice(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{CostUSD: 0.01}, errors.New("overloaded_error")
	}, nil)
	h.eng.HandleMessage(msg("m1", "sam", "@claude who played Cornell 77?", true))
	h.clock.Advance(5 * time.Second)
	sent := h.chat.Sent()
	if len(sent) != 1 || sent[0].Text != DefaultConfig().ErrorNotice || sent[0].ReplyTo != "m1" {
		t.Fatalf("sends = %+v", sent)
	}
	if s := h.eng.Stats(); s.Errors != 1 || s.Notices != 1 || s.Replies != 0 {
		t.Fatalf("stats = %+v", s)
	}
	if tr := h.eng.Transcript("ch:general"); !strings.Contains(tr, "couldn't answer") {
		t.Fatalf("notice not in transcript: %q", tr)
	}
	if got := spent(h); got < 0.0099 {
		t.Fatalf("spent = %v, want the failed turn's cost counted", got)
	}
}

// A failed follow-on turn stays silent: nobody asked.
func TestBrainErrorSilentOnFollowOnTurn(t *testing.T) {
	h := newHarness(t, func(_ *harness, _ Request, call int) (Reply, error) {
		if call == 1 {
			return Reply{Text: "Hi Sam."}, nil
		}
		return Reply{}, errors.New("overloaded_error")
	}, nil)
	h.eng.HandleMessage(msg("m1", "sam", "@claude hi", true))
	h.clock.Advance(5 * time.Second)
	h.eng.HandleMessage(msg("m2", "alex", "anyone up for Saturday?", false))
	h.clock.Advance(5 * time.Second)
	if n := len(h.calls()); n != 2 {
		t.Fatalf("brain called %d times, want 2", n)
	}
	if sent := h.chat.Sent(); len(sent) != 1 {
		t.Fatalf("sends = %+v, want only the first reply", sent)
	}
}

// A refusal is not an error: the direct address gets the refusal notice,
// and the turn's cost is still counted.
func TestRefusalPostsRefusalNotice(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{CostUSD: 0.02}, fmt.Errorf("turn ended: %w", ErrRefused)
	}, nil)
	h.eng.HandleMessage(msg("m1", "sam", "@claude something", true))
	h.clock.Advance(5 * time.Second)
	sent := h.chat.Sent()
	if len(sent) != 1 || sent[0].Text != DefaultConfig().RefusalNotice {
		t.Fatalf("sends = %+v", sent)
	}
	if s := h.eng.Stats(); s.Refusals != 1 || s.Errors != 0 || s.Notices != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if got := spent(h); got < 0.0199 {
		t.Fatalf("spent = %v", got)
	}
}

// With the notices switched off, failures and refusals are silent.
func TestNoticesSwitchedOff(t *testing.T) {
	h := newHarness(t, func(*harness, Request, int) (Reply, error) {
		return Reply{}, errors.New("boom")
	}, func(c *Config) { c.ErrorNotice = ""; c.RefusalNotice = "" })
	h.eng.HandleMessage(msg("m1", "sam", "@claude hi", true))
	h.clock.Advance(5 * time.Second)
	if sent := h.chat.Sent(); len(sent) != 0 {
		t.Fatalf("sends = %+v", sent)
	}
}

// A Brain call that runs past TurnTimeout is cancelled; the Brain sees the
// cause, its cost is counted, the person gets the error notice, and the
// conversation answers again afterwards.
func TestTurnTimeoutCancelsBrain(t *testing.T) {
	var cause error
	h := newHarness(t, nil, nil)
	h.eng.brain = BrainFunc(func(ctx context.Context, req Request) (Reply, error) {
		h.mu.Lock()
		h.requests = append(h.requests, req)
		n := len(h.requests)
		h.mu.Unlock()
		if n > 1 {
			return Reply{Text: "back now"}, nil
		}
		<-ctx.Done() // a hung request, until the deadline
		cause = context.Cause(ctx)
		return Reply{CostUSD: 0.03}, ctx.Err()
	})
	h.eng.HandleMessage(msg("m1", "sam", "@claude hi", true))
	advanceUntil(t, h, 5*time.Second, 10*time.Second)

	if !errors.Is(cause, ErrTurnTimeout) {
		t.Fatalf("brain saw cause %v", cause)
	}
	if s := h.eng.Stats(); s.Timeouts != 1 || s.Errors != 1 || s.Notices != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if got := spent(h); got < 0.0299 {
		t.Fatalf("spent = %v", got)
	}
	h.eng.HandleMessage(msg("m2", "sam", "@claude hello?", true))
	h.clock.Advance(5 * time.Second)
	sent := h.chat.Sent()
	if len(sent) != 2 || sent[0].Text != DefaultConfig().ErrorNotice || sent[1].Text != "back now" {
		t.Fatalf("sends = %+v", sent)
	}
}

// A Brain that ignores cancellation is abandoned after the grace period, so
// the conversation is not stuck; whatever it reports when it does return is
// still added to the day's spending.
func TestHungBrainIsAbandoned(t *testing.T) {
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	h := newHarness(t, nil, nil)
	h.eng.brain = BrainFunc(func(ctx context.Context, req Request) (Reply, error) {
		h.mu.Lock()
		h.requests = append(h.requests, req)
		h.mu.Unlock()
		defer wg.Done()
		<-release // ignores ctx entirely
		return Reply{Text: "too late", CostUSD: 0.05}, nil
	})
	h.eng.HandleMessage(msg("m1", "sam", "@claude hi", true))
	advanceUntil(t, h, 5*time.Second, time.Second)

	if s := h.eng.Stats(); s.Timeouts != 1 || s.Notices != 1 {
		t.Fatalf("stats = %+v", s)
	}
	if got := spent(h); got != 0 {
		t.Fatalf("spent = %v before the abandoned call returned", got)
	}
	close(release)
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for spent(h) < 0.0499 {
		if time.Now().After(deadline) {
			t.Fatalf("abandoned call's cost never counted (spent %v)", spent(h))
		}
		time.Sleep(time.Millisecond)
	}
	for _, s := range h.chat.Sent() {
		if s.Text == "too late" {
			t.Fatal("an abandoned answer was posted")
		}
	}
}

// deadline cancels its context with the given cause on the engine's clock.
func TestDeadline(t *testing.T) {
	h := newHarness(t, reply("ok"), nil)
	ctx, release := h.eng.deadline(time.Minute, errSendTimeout)
	defer release()
	h.clock.Advance(59 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("cancelled early")
	}
	h.clock.Advance(time.Second)
	if !errors.Is(context.Cause(ctx), errSendTimeout) {
		t.Fatalf("cause = %v", context.Cause(ctx))
	}
	ctx2, release2 := h.eng.deadline(0, errSendTimeout)
	release2()
	if !errors.Is(ctx2.Err(), context.Canceled) {
		t.Fatal("release did not cancel a no-deadline context")
	}
}
