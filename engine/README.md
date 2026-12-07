# engine: the conversation engine

This package is the Discord-free heart of disclaude. It decides when Claude should speak in a Discord channel and what Claude sees when it does: it listens to everyone, answers when addressed, keeps taking part in a discussion it has joined, waits out bursts so that several people typing at once get one considered answer, and keeps a separate, speaker-labelled transcript for each channel, thread and DM. The full design, including the parts not built yet, is in the design document "Claude in Discord: design for a conversational bot".

## What is here

| File | What it does |
|---|---|
| `policy.go` | Decides, per message, whether to ignore it, just remember it, treat it as a direct address to Claude, treat it as ambient chatter, or run an owner command. Identity is always by user ID, never by display name. |
| `history.go` | The bounded per-conversation transcript. Renders lines as `[Name #tag]: text`, where the tag comes from the user ID, and escapes multi-line messages so nobody can forge a line from someone else or from Claude. Discord replies are labelled (`[Sam #ab12e4, replying to Alex #cd3471]: ...`), a replied-to message that has left the window is quoted to Claude separately, and a line such as `(3 days later)` marks a long silence. |
| `engine.go` | Debounce (quiet period plus a maximum wait), one generation in flight per conversation, regenerate-once when the conversation moves on mid-generation, follow-on mode (after answering someone, Claude keeps taking part until the discussion has been quiet for 15 minutes, it has stayed silent three times in a row, or it has posted four follow-on replies since someone last addressed it directly), per-conversation and per-user rate limits, daily reply and spending caps with 30% of the spending cap kept for direct questions, owner commands (kept out of the transcript and answered to the owner by DM, with a ✅ reaction on the command), `Shutdown` (stops new turns, gives running ones until a deadline, cuts them off after it and saves the state), an hourly sweep that forgets conversations idle for 30 days, expired rate-limit records and old catch-up marks, and `CatchUp`, which the adapter calls after every (re)connect with recent history so the engine can backfill its transcripts and answer the newest direct address it missed in each conversation, if it is under 6 hours old. Each brain call has a 2-minute limit, and a failed or declined turn after a direct address gets a short fixed reply. `HandleEdit` applies edits, and starts a turn when an edit within the hour adds an @mention to a message Claude has not yet dealt with. |
| `types.go` | The engine's `Message` type. `Message.Text` is what Claude reads: the content plus a note such as `(sent an image: cat.jpg)` for each attachment. The engine also picks up to three pictures per turn for Claude to see (`Request.Images`); the brain will download and shrink them. |
| `outgoing.go` | Defuses `@everyone`, `@here` and role mentions, and splits long replies into pieces under Discord's 2,000-character limit, closing and reopening code blocks across pieces. |
| `answer.go` | `BuildReply`, which the brain will use to turn a response's content blocks into the reply: it keeps the text after Claude's last tool call, joins the pieces a web search answer arrives in, and adds a small line linking up to three cited sources. |
| `prompt.go` | A draft system prompt (which gives the owner's tag, so nobody can pass as him by copying his name), the user-turn text a real brain would send to the Claude API (ending with the current date and time and the messages to answer, so the start of the request stays the same for prompt caching), and `ParseModelOutput`, which cleans Claude's answer: it removes a copied `[Claude]:` label, cuts the answer where Claude starts writing someone else's line, and handles the `<silent/>` token wherever it appears. |
| `clock.go`, `transport.go`, `brain.go` | The three seams: time, the chat platform, and Claude. Each has a fake for tests. |
| `../cmd/disclaude-sim` | A terminal simulator: play several people in a pretend channel and see when Claude would answer. Uses a stand-in brain, so it costs nothing and needs no network. |

## Trying it

```
go test ./engine/
go run ./cmd/disclaude-sim
```

In the simulator, type lines such as `sam: hey Claude, any ideas for dinner?` or `alex: @claude me too`. The person called `fran` is the owner and may type `!disclaude status`, `!disclaude pause`, `!disclaude resume` or `!disclaude forget`; the answer is shown as a DM to Fran. The stand-in always answers a direct address; on a name mention or a follow-on turn it answers only a question (a message with a `?`) and otherwise stays silent, so you can watch follow-on mode end after three silent turns. Type `/transcript` to see what Claude would see and `/quit` (or Ctrl+C) to leave.

## Not built yet

The Discord adapter (discordgo, Gateway intents, sending with restricted `allowed_mentions`, 429 handling) and the real brain (the Claude Messages API through the official Go SDK, with the web search and memory tools). Both need network access to Discord that was not available when this was written.
