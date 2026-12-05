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
// or "hi"). The word "Claude" anywhere else is a softer mention: the bot is told it was named and may
// stay silent, and answering it does not start follow-on mode. The person
// named "fran"
// is the owner and may use "!disclaude status|pause|resume|forget". Type
// "/transcript" to see what Claude would see, and "/quit" to exit.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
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

	chat := &engine.FakeChat{OnSend: func(m engine.SentMessage) {
		fmt.Printf("\n[Claude] %s\n> ", m.Text)
	}}

	// The stand-in brain: it reports what a real brain would have been asked.
	brain := engine.BrainFunc(func(_ context.Context, req engine.Request) (engine.Reply, error) {
		time.Sleep(700 * time.Millisecond) // pretend to think
		var who []string
		for _, t := range req.Triggers {
			who = append(who, t.AuthorName)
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

	fmt.Println(`disclaude simulator. Type "name: message" (e.g. "sam: hey Claude"), "/transcript", or "/quit".`)
	var nextID atomic.Int64
	in := bufio.NewScanner(os.Stdin)
	fmt.Print("> ")
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		switch {
		case line == "":
		case line == "/quit":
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
