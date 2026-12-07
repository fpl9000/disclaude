// Command disclaude-sim is a terminal simulator for the disclaude conversation
// engine. It lets you play several people in one pretend Discord channel and
// watch when and how "Claude" would answer, without Discord and without
// calling the Claude API: the brain here is a stand-in that only describes
// what it was asked, so the simulator costs nothing to run.
//
// Usage:
//
//	go run ./cmd/disclaude-sim
//
// Then type lines of the form "name: message", for example:
//
//	sam: anyone around?
//	sam: Claude, what's a good name for a cat?
//	alex: @claude and for a dog?
//
// "@claude" addresses the bot directly and starts follow-on mode, and so
// does opening a message with "Claude," or "Claude:" (optionally after "hey"
// or "hi"). The word "Claude" anywhere else is a softer mention: the bot is
// told it was named and may stay silent, and answering it does not start
// follow-on mode. The stand-in always answers a direct address; on a name
// mention or a follow-on turn it answers only a question (a message with
// "?") and otherwise stays silent, as the real Claude often will. The person
// named "fran" is the owner and may use "!disclaude status|pause|resume|forget"; the
// answer is shown as a DM to Fran, and the command gets a ✅ reaction. Type
// "/transcript" to see what Claude would see, and "/quit" (or Ctrl+C) to
// exit, which shuts the engine down the way the real bot will.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fpl9000/disclaude/engine"
)

func main() {
	policy := &engine.Policy{
		BotUserID:       "bot",
		BotName:         "Claude",
		OwnerID:         "user-fran",
		AllowedChannels: map[string]bool{"sim": true},
		CommandPrefix:   "!disclaude",
	}

	cfg := engine.DefaultConfig()
	cfg.Policy = policy
	cfg.SystemPrompt = engine.DefaultSystemPrompt("Claude", "Fran", "user-fran")
	cfg.QuietPeriod = 2 * time.Second // a little shorter than production, for a snappier demo
	cfg.Logf = func(format string, args ...any) { fmt.Printf("  (log) "+format+"\n", args...) }

	chat := &engine.FakeChat{
		OnSend: func(m engine.SentMessage) {
			fmt.Printf("\n[Claude] %s\n> ", m.Text)
		},
		OnDM: func(d engine.SentDM) {
			fmt.Printf("\n[Claude, DM to %s] %s\n> ", strings.TrimPrefix(d.UserID, "user-"), d.Text)
		},
		OnReact: func(r engine.Reaction) {
			fmt.Printf("\n[Claude reacted %s to %s]\n> ", r.Emoji, r.MessageID)
		},
	}

	// The stand-in brain: it reports what a real brain would have been asked.
	// Like the real one, it may decline to speak when it was not addressed
	// directly: on a name mention or a follow-on turn it answers only if
	// one of the messages asks a question (contains "?"), and otherwise
	// stays silent, so that the simulator shows how follow-on mode winds
	// down after FollowOnMaxSilent silent turns.
	brain := engine.BrainFunc(func(_ context.Context, req engine.Request) (engine.Reply, error) {
		time.Sleep(700 * time.Millisecond) // pretend to think
		var who []string
		asks := false
		for _, t := range req.Triggers {
			who = append(who, t.AuthorName)
			if strings.Contains(t.Text(), "?") {
				asks = true
			}
		}
		if !req.Direct && !asks {
			fmt.Printf("\n[Claude stayed silent: %s did not ask anything]\n> ", strings.Join(who, " and "))
			return engine.Reply{Silent: true}, nil
		}
		lines := strings.Count(req.Transcript, "\n") + 1
		kind := "addressed by"
		switch {
		case req.Direct:
		case req.Mentioned:
			kind = "mentioned by name (not @mentioned) by"
		default:
			kind = "following the discussion, prompted by"
		}
		return engine.Reply{Text: fmt.Sprintf("(stand-in reply) I'd answer %s, %s, having read %d transcript lines.",
			strings.Join(who, " and "), kind, lines)}, nil
	})

	eng := engine.New(cfg, chat, brain, nil)

	// shutdown stops the engine as the real bot will: a turn already
	// running gets three seconds to finish (Windows allows about five
	// before it ends a program that was asked to close).
	shutdown := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := eng.Shutdown(ctx); err != nil {
			fmt.Println("\n  (log)", err)
		}
	}
	interrupt := make(chan os.Signal, 1)
	// Ctrl+C is os.Interrupt; on Windows, closing the console window, logging
	// off and shutting down arrive as syscall.SIGTERM.
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-interrupt
		shutdown()
		os.Exit(0)
	}()

	fmt.Println(`disclaude simulator. Type "name: message" (e.g. "sam: hey Claude"), "/transcript", or "/quit".`)
	var nextID atomic.Int64
	in := bufio.NewScanner(os.Stdin)
	fmt.Print("> ")
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		switch {
		case line == "":
		case line == "/quit":
			shutdown()
			return
		case line == "/transcript":
			fmt.Println(eng.Transcript("ch:sim"))
		default:
			name, text, ok := strings.Cut(line, ":")
			if !ok {
				fmt.Println(`Please type "name: message".`)
				break
			}
			name, text = strings.TrimSpace(name), strings.TrimSpace(text)
			mention := strings.Contains(strings.ToLower(text), "@claude")
			eng.HandleMessage(engine.Message{
				ID:          fmt.Sprintf("m%d", nextID.Add(1)),
				ChannelID:   "sim",
				AuthorID:    "user-" + strings.ToLower(name),
				AuthorName:  name,
				Content:     text,
				MentionsBot: mention,
			})
		}
		fmt.Print("> ")
	}
}
