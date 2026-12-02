# disclaude

A standalone app to bridge an LLM into Discord as a full conversational participant.

disclaude lets Claude take part in a Discord channel the way a person does. It reads everything said in the channels it is allowed in, answers when someone addresses it, keeps taking part in a discussion it has joined without having to be named every time, and stays quiet when it has nothing useful to add. It is meant for a small, quiet server, so it is built to be cheap: it calls Claude only when there is something to answer, and it stops for the day at a spending cap.

## Status

This is a prototype. What exists today is the conversation engine and a terminal simulator; neither talks to Discord or to the Claude API yet.

| Path | What it is |
|---|---|
| `engine/` | The conversation engine: who Claude listens to, when it answers, the per-channel transcript, rate limits and budgets. See [engine/README.md](engine/README.md). |
| `cmd/disclaude-sim/` | A terminal simulator that drives the engine with a stand-in for Claude, so you can see when Claude would answer without any network access or cost. |

Still to build: the Discord adapter (Gateway connection with the Message Content intent, sending with restricted mentions, rate-limit handling) and the brain that calls the Claude Messages API.

## Trying it

Go 1.24 or later, no dependencies beyond the standard library:

```
go test ./...
go run ./cmd/disclaude-sim
```

## History

The engine started in the [fpl9000/disbot](https://github.com/fpl9000/disbot) repository under the working name "parley" and moved here with its commit history.
