# Claude in Discord: design for a conversational bot

Nov 27, 2026 · Francis Litterio

**Contents**

1. [Summary and recommendation](#summary-and-recommendation)
2. [Goals and non-goals](#goals-and-non-goals)
3. [What disbot does today, and what carries over](#what-disbot-does-today-and-what-carries-over)
4. [Discord platform facts that shape the design](#discord-platform-facts-that-shape-the-design)
5. [Which Claude answers: the options compared](#which-claude-answers-the-options-compared)
6. [Recommended architecture](#recommended-architecture)
7. [Conversation behaviour](#conversation-behaviour)
   - [A small, quiet server](#a-small-quiet-server)
   - [An alternative considered: reply chains as the history](#an-alternative-considered-reply-chains-as-the-history)
8. [Identity, safety and trust](#identity-safety-and-trust)
9. [Cost, hosting and operations](#cost-hosting-and-operations)
10. [Staged implementation plan](#staged-implementation-plan)
11. [Open questions and network access](#open-questions-and-network-access)
    - [Decisions](#decisions)

## Summary and recommendation

The recommendation is a new, always-on Go program in the disbot repo (working name **parley**) that joins Discord as a bot account, listens in the channels you allow, and uses the Claude API to take part in the conversation the way a thoughtful person in the room would: it answers when spoken to, stays quiet most of the rest of the time, and occasionally chimes in when it has something genuinely useful to add.

The program has three layers. A thin **Discord adapter** (discordgo, the library disbot already uses) holds the Gateway WebSocket connection and makes REST calls. A **conversation engine**, written in plain Go with no Discord or Anthropic dependency, decides *whether* and *when* to speak, keeps a multi-speaker transcript per channel and per thread, enforces rate and cost limits, and splits long replies into Discord-sized messages. A **brain** turns a transcript into either a reply or a deliberate silence, by calling the Claude Messages API with prompt caching, adaptive thinking at low effort, the server-side web search tool, and the API's memory tool, whose files the bot keeps on its own disk ([see Where Claude's memory lives, below](#where-claudes-memory-lives)).

The conversation engine is the part disbot does not have, and it is the part I prototyped tonight: it is pure logic, so it can be built and unit-tested against a fake Discord client and a fake brain without any network access. The PR is linked in the plan section below.

Two alternatives were considered and set aside as the main design, for reasons spelled out in the options section:

- **Claude Code Channels**, Anthropic's research-preview feature, already ships an official Discord plugin that pipes Discord messages into a running Claude Code session on your machine. It is excellent for *you* driving your own Claude Code session from Discord, but it is built around a single trusted user, one session, and full access to your files and shell, which is the wrong trust model for a channel full of other people.
- **Bridging into this Claude Duet conversation** is not possible through any public interface I could find, and it would be undesirable even if it were: this Claude can see your mail, calendar and other connected accounts, and none of that should be one prompt away from strangers in a Discord channel.

So the Claude in Discord should be its own Claude: same model, a persona written for that community, its own memory, and no access to your private data.

## Goals and non-goals

The goal is a Claude that real people in a Discord server can talk *with*, as a participant in the conversation rather than as a command interpreter.

Goals:

- People address it the way they address each other: an @mention, a Discord reply to one of its messages, or just using its name in a sentence. No `!` prefix.
- It knows who said what. Each person in the channel is a distinct speaker, so it can say "Dana, I think Pat already answered that" instead of treating the whole channel as one anonymous user.
- It keeps separate context per channel and per Discord thread, and it survives restarts by re-reading recent history from Discord.
- It behaves well in a group: it does not answer every message, does not talk over people, waits for someone to finish a burst of messages, and never gets into a loop with another bot.
- It writes like a person in a chat: short, conversational, in Discord markdown, one or two messages rather than a wall of text.
- It is honest about what it is. The account is marked BOT by Discord, and the persona says plainly that it is Claude, an AI model, run by you.
- It is cheap and safe to leave running: hard caps on replies and tokens per day, no access to your private accounts, secrets kept out of the repo.
- It runs on your Windows laptop for development and on Linux for always-on hosting, from the same code.

Non-goals for the first version:

- Voice channels. Discord voice is a separate protocol (UDP plus Opus audio) and would be a project of its own.
- Acting in the world on anyone's behalf: no shell, no file access, no email, no purchases. The only tools are web search and its own memory.
- Running in hundreds of servers. The design assumes one or a few servers you control, which keeps it under Discord's thresholds for verification and sharding.
- Replacing disbot. disbot keeps working exactly as it does now; parley is a separate program in the same repo.

## What disbot does today, and what carries over

disbot is a question-answering bot: a message that starts with `!` is sent to Claude, and Claude's answer is posted back. It is a good base for the Discord plumbing, but its conversation model is built for one asker at a time, which is the "different problem" you suspected.

How it works now (from reading `disbot.go` and `convhist.go` at commit `9ef0007`):

- It uses discordgo v0.29.0, which speaks Discord API version 9, and registers one handler for `MessageCreate` Gateway events.
- It triggers only on a leading `!`. `!help`, `!status` and `!!say` are local commands; everything else goes to Claude.
- It calls the Messages API with hand-built JSON over `net/http`, model `claude-sonnet-4-20250514`, `max_tokens` 2048, extended thinking with `budget_tokens` 1024, and the `web_search_20250305` tool limited to one search.
- History is a list of alternating user/assistant pairs per channel (or per user in DMs), 10 messages by default. All humans in a channel are folded into the single `user` role, and the system prompt tells Claude it "cannot distinguish one user from another". The sender's display name is looked up but never sent to the model.
- It throttles each conversation to one AI call per 10 seconds and answers "Sorry, I'm overloaded" inside that window.
- When thinking is on, the thinking text is posted to the channel and also stored in history, so it is re-sent (and billed) on every later turn.

What carries over into parley:

- The discordgo session setup, the handler style, and the secrets-from-environment-variables pattern.
- The idea of a conversation key per channel or DM, extended to threads.
- `!help` and `!status`, reworked as slash commands or mention commands, and the owner-only check behind `!!say`, generalised into an owner allowlist.

What does not carry over:

- The pair-based history. A group conversation is a transcript of many speakers, and it has to be rendered that way for the model (see the conversation section).
- The prefix trigger, which people forget and which makes the bot feel like a command line rather than a participant.
- The raw HTTP client. The official Go SDK (`github.com/anthropics/anthropic-sdk-go/v2`) handles retries, streaming, typed errors and prompt caching for free.
- The model settings. `budget_tokens` is rejected with HTTP 400 on current models such as Claude Opus 5.5 and Claude Sonnet 5.5; they take `thinking: {type: "adaptive"}` plus an `effort` level instead. The current web search tool version is `web_search_20260209`.

Three things I noticed in disbot that you may want to look at separately. I have not changed disbot.

1. **Message content in server channels.** disbot sets `Identify.Intents` to `GuildMessages | DirectMessages` and does not request `MessageContent`. Discord's docs say that without the Message Content intent, `content` arrives as an empty string except in DMs, in messages that @mention the bot, and in pinging replies to the bot's own messages. If that applies to your bot, a plain `!question` typed in a server channel would arrive empty and be ignored, so disbot would effectively work only in DMs. I could not test this tonight.
2. **`!!say` forwards its own command words.** The handler trims the prefix `"!say "`, but the command is `!!say`, so the trim never matches and neither does the following trim of the channel name. The posted text would read "Fran asked me to say this: !!say general hello". This is from reading the code, not from running it.
3. **Hard-coded IDs.** Your Discord user ID and the server (guild) ID are literals in the source. Neither is a secret, but both belong in configuration.

## Discord platform facts that shape the design

A conversational bot must use the **Gateway**, not interactions alone, and it must have the privileged **Message Content** intent. Everything else in this section follows from those two facts.

Discord offers two ways for an app to receive events. *Interactions* (slash commands, buttons) can be delivered to an HTTPS endpoint you host, but they only fire when someone deliberately invokes your app, so an interactions-only app never sees ordinary conversation. The *Gateway* is a long-lived WebSocket on which Discord pushes every event your app subscribed to, including each new message in channels it can see. Subscriptions are chosen with *intents*, a bitmask sent when the bot identifies itself. A conversational participant needs to see ordinary messages, so it needs the Gateway. A useful side effect: the Gateway is an outbound connection, so the bot needs no public IP address, port forwarding or web server, which suits a laptop.

I read Discord's current developer docs (now at docs.discord.com) tonight through web fetches; I could not reach Discord's API itself. In the table, **Docs** means I read it on Discord's site tonight, and **Prior** means it comes from my general knowledge and should be checked before relying on it.

| Topic | Fact | Basis |
| --- | --- | --- |
| Connecting | `GET /gateway/bot` returns the WebSocket URL, recommended shard count and Identify budget. The hostname in the docs' example is `gateway.discord.gg`. | Docs |
| Session lifecycle | Hello (op 10) gives `heartbeat_interval`; the client heartbeats (op 1), sends Identify (op 2), receives Ready with `session_id` and `resume_gateway_url`, and after a drop sends Resume (op 6) to that URL instead of identifying again. discordgo does all of this. | Docs |
| Identify budget | 1000 Identify calls per 24 hours across all shards. Hitting it ends all sessions and **resets the bot token**. A crash loop that reconnects from scratch can therefore lock you out. | Docs |
| Gateway send limit | 120 events per connection per 60 seconds; exceeding it disconnects immediately. Typing indicators go over REST, not this budget. | Docs |
| Intents needed | `GUILDS` (1), `GUILD_MESSAGES` (512), `DIRECT_MESSAGES` (4096), `MESSAGE_CONTENT` (32768, privileged); optionally `GUILD_MESSAGE_REACTIONS` (1024). Requesting a privileged intent that is not enabled closes the socket with code 4014. | Docs |
| Message Content intent | Without it, `content`, `embeds`, `attachments`, `components` and `poll` arrive empty, except in DMs, messages that @mention the app, the app's own messages, and replies to the app's messages made with "ping on reply" on. | Docs |
| Enabling privileged intents | Apps with fewer than 10,000 server-installed users toggle them in the Developer Portal; larger apps apply for access. | Docs |
| Sharding | Required at 2,500 servers per shard. Not a concern here. | Docs |
| REST rate limits | 50 requests per second per bot globally, plus per-route buckets counted separately per channel. A 429 carries `retry_after` in seconds. 10,000 invalid requests (401, 403, 429) in 10 minutes earns a temporary IP ban. discordgo honours the bucket headers. | Docs |
| Developer Policy | Message content from the API must not be used to train AI models, and API data may only be used for the app's stated function. I found no explicit rule requiring disclosure that an app is an AI, but the bot will disclose anyway. | Docs |
| Message length | 2,000 characters per message for bots; longer replies must be split. | Prior |
| Threads | A message in a thread arrives as an ordinary message whose `channel_id` is the thread's ID, and the thread channel carries a `parent_id`. Thread lifecycle events need the `GUILDS` intent, and replying needs the Send Messages in Threads permission. | Prior |
| Typing indicator | `POST /channels/{id}/typing` shows "Claude is typing…" for about 10 seconds, or until the bot posts. | Prior |
| Mentions safety | `allowed_mentions` on each send controls whom a message may ping; setting it empty means model output can never ping `@everyone` or anyone else. | Prior |
| Hosts | REST at `discord.com/api/v10/…`, Gateway at `gateway.discord.gg` and the regional hosts named in `resume_gateway_url`, attachments at `cdn.discordapp.com`. | Prior, except the Gateway host |

One more practical fact: the official Claude Code Discord plugin's setup instructions ask for the bot permissions View Channels, Send Messages, Send Messages in Threads, Read Message History, Attach Files and Add Reactions, and for the Message Content intent. That is a good independent check on the list above, and it is the same set parley needs (Attach Files can be dropped).

Sources: [privileged intents](https://docs.discord.com/developers/gateway/you-might-not-need-a-privileged-intent), [Gateway](https://docs.discord.com/developers/events/gateway), [rate limits](https://docs.discord.com/developers/topics/rate-limits), [Developer Policy](https://support-dev.discord.com/hc/en-us/articles/8563934450327), [Claude Code channels](https://code.claude.com/docs/en/channels).

## Which Claude answers: the options compared

The hard question is not how to talk to Discord but which Claude is on the other end, because that decides what it remembers, what it can do, and what a stranger in the channel could make it do. A standalone bot on the Messages API wins for a multi-person channel; Claude Code Channels is worth keeping as a separate, owner-only mode.

| Option | What "Claude" is | Safe with strangers? | Always on? | Effort | Verdict |
| --- | --- | --- | --- | --- | --- |
| 1. Standalone Go bot on the Messages API | A Claude with a persona, transcript and memory that parley owns; tools limited to web search and memory | Yes: it can do nothing beyond talking and searching | Yes, on any small machine | Medium: the engine is the work, and it is prototyped | **Recommended** |
| 2. Standalone bot on Managed Agents | An Anthropic-hosted agent loop with a per-session sandbox, persistent sessions and memory stores | Yes, if its tools are kept to search and memory | Yes, but parley still has to hold the Gateway | Medium-high; beta API, billed for session runtime on top of tokens | A later upgrade path if the bot needs to run code |
| 3. Go bot shelling out to Claude Code (`claude -p`) or the Agent SDK | The Claude Code harness with file, shell and web tools | Risky: its built-in tools act on the machine it runs on | Yes | Medium; the Agent SDK has no Go version, so it means a Node or Python sidecar or a CLI process per turn | Not for a public channel |
| 4. Claude Code Channels with the official Discord plugin | Your own running Claude Code session, with your files, MCP servers and `CLAUDE.md` memory | No: designed for one trusted sender, and allowlisted senders can even approve tool permission prompts | Only while that session is open | Low: install and pair | **Good for you alone**, controlling your own Claude Code from your phone |
| 5. Bridge into this Claude Duet conversation | This Claude, with your mail, calendar, Drive and other connectors | No: your private data would be one prompt injection away from strangers | n/a | Not possible: I found no public interface for pushing outside messages into a Duet session | Rejected |

Some detail behind the table:

**Option 1** is what disbot already is, done properly. parley owns the whole conversation state, so it can render a true multi-speaker transcript, choose when to stay silent, and cap spending. Memory is a small set of files, kept by the bot on its own disk, that Claude reads and updates through the API's memory tool, so it can remember that Pat is the one who runs the Thursday game night without anyone setting that up.

**Option 2** moves the agent loop and its workspace to Anthropic. That buys persistence and a code-execution sandbox, but parley would still need its Gateway connection and all of the turn-taking logic, because Managed Agents does not listen to Discord. For a chat participant the sandbox is mostly unused cost. The engine's `Brain` interface makes this a drop-in later if you want it.

**Option 3** gives the richest Claude, but its strength is the problem: Claude Code's built-in Bash and file tools would be driven by text that anyone in the channel can type. It could be locked down with permission settings, but at that point it is option 1 with more moving parts.

**Option 4** surprised me in a good way. Anthropic's Claude Code Channels feature, currently a research preview, has an official Discord plugin: you create a bot, run `/plugin install discord@claude-plugins-official`, start Claude Code with `claude --channels plugin:discord@claude-plugins-official`, DM the bot, and pair your Discord account with `/discord:access pair <code>`. Messages from allowlisted senders arrive in your running session as `<channel>` events, and Claude answers through the plugin's reply tool. The docs are explicit that the sender allowlist exists because an ungated channel is a prompt-injection path, that events from several senders queue into one session in order, and that anyone allowlisted can approve or deny tool use. That is exactly right for "Fran talks to his own Claude Code from Discord" and exactly wrong for "a channel of people talk with Claude". I could not read the plugin's source tonight (GitHub refused the fetch), so I do not know how it handles server channels as opposed to DMs.

**Option 5** is the one the coordinator note anticipated. I looked for a way to push Discord messages into a claude.ai or Duet session from outside and found none; Remote Control goes the other way (it lets claude.ai drive a session on your machine). It is also the option most worth refusing on principle, for the privacy reason in the table.

One licensing note for options 3 and 4: Claude Code can sign in with your claude.ai subscription. For a bot that other people use, an Anthropic Console API key is the clean choice, both for billing visibility and because consumer plans are meant for your own use. Option 1 uses an API key, as disbot already does.

## Recommended architecture

The recommendation is a new Go program in the disbot repository, called **parley** here as a working name. It lives beside disbot, shares its `go.mod`, and leaves disbot's code and behaviour exactly as they are. It is one process with three layers, and only the outermost layer knows that Discord exists.

![Architecture: the Discord adapter, conversation engine and Brain in one Go program, with Discord, the memory folder, config and the Claude API outside it](docs/architecture.svg)

The dashed box is the program. The highlighted engine is the part that is genuinely new; the other two layers are thin wrappers around well-understood libraries.

### The three layers

**Discord adapter.** This is the only code that imports `discordgo` or talks to Discord. It opens the Gateway connection with the `GUILDS`, `GUILD_MESSAGES`, `DIRECT_MESSAGES` and privileged `MESSAGE_CONTENT` intents, converts each `MESSAGE_CREATE` event into the engine's own small `Message` type (author ID, display name, bot flag, whether it mentions or replies to the bot, channel, and parent channel for threads), and drops anything from a server or channel that is not on the allowlist. In the other direction it sends replies through REST, triggers the typing indicator, sets `allowed_mentions` so a reply can never ping `@everyone` or a role, and backs off when Discord returns HTTP 429 with a `retry_after` value. Because it is thin, swapping discordgo for another library later would touch only this layer.

**Conversation engine.** This is where the "different problem" from disbot is solved. It keeps a transcript per conversation (one per channel, one per thread, one per DM), decides for every incoming message whether Claude should consider replying, waits out bursts so that three people typing at once get one considered answer instead of three, enforces per-conversation, per-user and daily cost limits, and splits long replies into Discord-sized pieces. It has no network access and no Discord dependency, and it takes its clock as a parameter, so every rule can be unit-tested deterministically with a fake clock and a fake chat. This layer is what the prototype in the pull request implements.

**Brain.** This is a Go interface with one method: given the system prompt, the rendered multi-speaker transcript and the message that triggered the turn, return either reply text or an explicit decision to stay silent. The production implementation calls the Claude Messages API through the official Go SDK (`github.com/anthropics/anthropic-sdk-go`, major version 2, rather than disbot's hand-built HTTP requests), with a cached system prompt, adaptive thinking at low effort, and the web search tool. Keeping it behind an interface means the model, the effort level, or even the whole backend (for example Managed Agents later, or a cheap model that only decides whether to speak) can change without touching the engine.

### One message, start to finish

1. Someone posts in an allowlisted channel. Discord pushes a `MESSAGE_CREATE` event over the Gateway websocket, and the adapter turns it into a `Message`.
2. The engine appends it to that channel's or thread's transcript and asks the policy whether this message warrants a reply. A direct address (a DM, an @mention, a reply to one of Claude's messages, or Claude's name used in the text) always does. Anything else is ambient chatter, which by default is only remembered, not answered (the next section explains the optional ambient mode).
3. If a reply is warranted, the turn scheduler starts a short quiet-period timer, a few seconds by default. Each new message in the same conversation restarts it, up to a maximum wait, so a burst is answered once, at the end. When the timer fires, the adapter shows the typing indicator.
4. The brain sends the request. The system prompt (persona and house rules; Claude reads its memory files through the memory tool when it needs them) is marked for prompt caching, so after the first call in a conversation most input tokens are billed at the cache-read rate. The transcript goes in as one user turn in which every line is labelled with its speaker, so Claude can tell people apart, which disbot's prompt explicitly says it cannot do.
5. When the answer comes back, the engine checks whether new messages arrived while Claude was thinking. If they did, it regenerates once with the newer transcript instead of answering a conversation that has moved on. Otherwise it scrubs any mass mentions, splits the text into pieces of at most 2,000 characters on paragraph and code-block boundaries, and hands them to the adapter to send, the first as a reply to the triggering message.

### Why this shape

The hard questions in this project (when to speak, how to share a channel with several people, how to stay cheap) are all engine questions, and none of them needs Discord to answer. Putting them in a dependency-free layer means they can be designed, tested and argued about before any egress exists, and the Discord-facing part that cannot be tested yet stays small enough to review in a few minutes once it can. It also keeps disbot untouched: parley is a separate `main` package under `cmd/`, so building the existing program produces exactly the same binary as before.

## Conversation behaviour

This section is the heart of the design: how a bot shares a room with several people without either ignoring them or drowning them. Every number below is a configurable default chosen as a sensible starting point, not something measured; they are the values the prototype uses so that its tests describe concrete behaviour.

### When Claude speaks

Each incoming message is classified before anything else happens.

| Message | What parley does |
| --- | --- |
| From Claude itself | Recorded in the transcript as Claude's own line, never answered. |
| From another bot or a webhook | Ignored entirely by default, which rules out two bots answering each other forever. Specific bots can be allowlisted by ID. |
| From a channel or server not on the allowlist | Ignored and not stored. |
| A DM to the bot | Answered, if DMs are enabled and the sender is allowed to DM (by default only the owner). |
| Mentions the bot, replies to one of Claude's messages, or uses Claude's configured name as a word | A **direct address**: always answered, subject to the rate limits below. |
| Anything else in an allowlisted channel | **Ambient**: added to the transcript so Claude has context later, but not answered unless ambient mode is on. |

Ambient mode is off by default because a bot that chimes in uninvited is the fastest way to make a channel stop wanting it. When it is turned on for a channel, an ambient message becomes a *candidate* for a reply only if the channel has had no Claude message for a cooldown period (10 minutes by default), and then the brain is asked whether there is something genuinely worth adding. It may answer with an explicit "stay silent" decision, which costs a little but sends nothing. A later refinement is to make that yes/no decision with a much cheaper model (Haiku 5.5 costs about one-fortieth of Opus 5.5 per token) and only call the main model when the answer is yes.

The silent option exists for direct addresses too. If someone says "thanks Claude" at the end of an exchange, the brain may decide that a reaction emoji or nothing at all is the human thing to do; the engine treats a silent reply as a normal, successful turn.

### Turn-taking among several people

The engine handles one conversation at a time, and inside a conversation it never runs two generations at once.

1. **Debounce.** When a message warrants a reply, the engine does not answer immediately. It waits for a quiet period (3 seconds by default) with no new messages in that conversation. Every new message restarts the wait, but never beyond a maximum (12 seconds by default after the first triggering message), so a busy channel cannot postpone Claude forever. The effect is that a burst such as "Claude, what's the weather?" followed by "in Blackstone" followed by "tomorrow" produces one answer to the whole question.
2. **One generation in flight.** While Claude is generating, new messages are still recorded, and they mark the in-flight turn as *stale*.
3. **Regenerate once.** When a stale turn finishes, the engine throws the draft away and generates again against the newer transcript, at most once per turn, so a fast-moving channel cannot trap it in an endless loop. The second answer is sent even if more messages arrived meanwhile.
4. **Answer everyone at once.** If two people addressed Claude during the same window, Claude sees both in the transcript and is asked to address each by name in a single message, the way a person catching up on a channel would, rather than posting two separate replies.
5. **Typing indicator.** The adapter shows "Claude is typing" when generation starts and refreshes it while generation continues, because the indicator expires after about ten seconds (prior knowledge, not checked tonight).

### How Claude sees the conversation

Each conversation (a channel, a thread, or a DM) has its own transcript, held in memory. A thread is its own conversation, separate from its parent channel, because people start threads precisely to move a topic out of the main flow. When Claude is first addressed in a thread, the engine seeds its transcript with the message the thread was started from, so Claude knows what the thread is about.

The transcript is a bounded window: the most recent messages up to a character budget (24,000 characters, roughly 6,000 tokens, by default) and a message count (60). Older lines fall off the front. Long single messages are truncated in the transcript, not dropped, so a pasted log does not push the whole conversation out.

The transcript is rendered for Claude as plain text with one line per message, each labelled with the speaker's display name and a short stable tag derived from their Discord user ID, for example `[Fran #a3f9]: anyone tried the new Go release?`. The tag matters because display names are not unique and can be changed at will; the ID-based tag is what lets Claude (and the engine) tell two people called "Sam" apart, and it means a user who renames themselves "Claude" still shows up with their own tag. Lines that try to forge the format, such as a message containing a newline followed by `[Claude #...]:`, are neutralised by escaping, so one participant cannot put words in another's mouth or in Claude's.

After a restart the in-memory transcripts are empty. The first time a conversation is addressed after startup, the adapter can backfill it by fetching the last few dozen messages through REST (this needs the Read Message History permission). Edits and deletions arriving over the Gateway update or remove the matching transcript line, so a message someone deleted stops being part of what Claude sees.

### A small, quiet server

parley is for Fran's own Discord server: about 10 former co-workers, and days can pass with no message at all. Three things follow from that.

- **Time gaps are shown.** The transcript gets a line such as `(3 days later)` between two messages posted at least an hour apart (configurable, zero turns it off). The line starts with `(`, so it can never pass for a speaker's line, and it counts toward the transcript's size budget. The system prompt tells Claude that a question asked before such a gap may be stale. This is built, in draft PR 1.
- **Backfill after a restart is standard, not optional.** A 60-message window may hold a month of this server's talk, but it lives only in memory. So the first time a conversation is addressed after startup, the adapter fetches its last 50 messages through REST before the engine runs. Not built yet, because it needs the Discord adapter.
- **Missed mentions (optional, off by default).** If parley is not running when someone addresses Claude, nobody answers. On startup parley could look back over the last 24 hours for messages that addressed Claude and got no reply, and answer them with a short note that it was offline. Fran decides whether to turn this on.

The features meant for busy channels stay where they are simple and already built: the debounce, one reply in flight per conversation, the rate limits and the daily spending cap. At this volume they rarely act, but they still stop a bot loop or a sudden burst. Prompt caching saves little here, because the cache expires between messages. The cost estimates below assume two-thirds of each request comes from the cache, so the cost of each reply will be somewhat higher on this server, while the monthly total stays small because there are few replies.

### An alternative considered: reply chains as the history

Some existing Discord bots keep no transcript at all. The best known, llmcord (a short open-source Python bot), builds Claude's context entirely from Discord's reply feature. Someone @mentions the bot to start a conversation, and every later message that *replies* to the bot continues it. To build the context for a turn, the bot walks the chain backwards, one replied-to message at a time, until it reaches the start. A chain can branch, so one person can take an earlier answer in a new direction. Anyone can continue anyone else's chain, and llmcord merges consecutive messages from the same person into one. The bot answers only when it is mentioned or replied to. The question is whether parley should do the same instead of keeping a transcript per channel and thread.

**What reply chains do well**

- **Nothing to store or rebuild.** The history lives in Discord itself, so a restart loses nothing and needs no backfill, and there is no transcript to bound, trim or clear.
- **The user chooses the context.** Replying to a particular message says exactly which conversation a message belongs to. In a busy channel where three topics run at once, that separates them better than any time window can.
- **Branching for free.** Replying to an older answer starts a fork without disturbing the original exchange.
- **Small, cheap prompts.** A chain is usually a handful of messages, not the last 60 lines of a channel, so each turn sends fewer tokens.
- **Possibly no privileged intent.** Discord delivers message text without the Message Content intent for messages that mention the bot and for replies that ping it (documented). A bot that only ever reads such messages and its own may therefore not need that intent. This is a weaker claim than it looks, though. Discord users can switch off the ping on a reply, and a bot fetching older messages to walk a chain may get empty text for messages that neither mentioned nor pinged it. Both details would need testing.

**What they do badly for parley's purpose**

- **Claude sees only the chain, not the room.** Everything said in the channel outside the chain is invisible, so "what do you think of Sam's idea?" fails whenever Sam's message is not itself part of the chain. Following a group conversation the way a person does is the main goal of this design, and a chain cannot provide that.
- **People have to use the reply button.** Casual group chat often doesn't, especially on phones. A message typed without it starts a new chain with no memory of the last exchange, which feels to people like Claude forgetting what was just said.
- **No basis for joining in.** Ambient mode, where Claude may offer something without being addressed, needs to see unaddressed chatter, and a chain by definition contains only messages aimed at the bot.
- **One REST call per step back.** Walking a long chain costs one request per message, unless results are cached. That adds latency, uses up Discord's per-channel rate limits, and the chain breaks wherever someone deleted a message.
- **Turn-taking still has to be solved.** Each reply is a separate trigger, so a burst of replies from several people still needs the debounce and one-generation-in-flight rules described above. Chains change where context comes from, not when to speak.

**What parley takes from the idea**

The recommendation is to keep the per-channel and per-thread transcript as the main context, and to use reply chains as a strong *hint* inside it, in three ways:

1. **A reply to Claude is a direct address.** The prototype already does this.
2. **Pull in the message being replied to.** When any message is a reply, whether to Claude or to another person, the transcript line says what it replies to, for example `[Sam #ab12, replying to Alex]`. If the replied-to message has already fallen out of the transcript window, it is fetched with one REST call and shown to Claude as quoted context. This gives Claude the precision of a reply chain while it keeps seeing the rest of the room.
3. **Use the chain to recover after a restart.** When Claude is addressed by a reply soon after startup, walking that chain back a few steps is a cheap, focused alternative to backfilling the whole channel.

Threads need no special treatment. A Discord thread is already a scoped conversation that people chose to start, so its transcript gives the separation a reply chain would, without anyone having to press reply. A pure reply-chain mode, as llmcord has, could be offered later as a per-channel option for very busy channels, but it is not recommended as the default.

Point 2 is now in the prototype. A message carries `ReplyToID` (and the original `ReplyTo` when the adapter has it), the transcript labels it `[Sam #ab12, replying to Alex #cd34]` (or `replying to Claude`, or `replying to an earlier message` when the original is unknown or deleted), Claude's own answers are labelled as replies, and up to three out-of-window originals, 500 characters each, are sent in a separate `<quoted>` section. Deleting a message also drops the copies kept on replies to it. Point 3 is not built yet.

### Rate limits, ours and Discord's

There are two kinds of limit, and parley's own are deliberately much stricter than Discord's.

**Parley's own limits** exist to protect the channel's patience and Fran's wallet. By default: at most 6 replies per minute in any one conversation; at most 10 replies to any one person in 10 minutes (so one enthusiastic user cannot monopolise Claude); a daily cap on replies across all servers; and a daily cap on estimated spend, computed from the token usage the API reports with every response. When a limit is hit, Claude goes quiet in that scope rather than posting an error, and the owner can see why with a status command. Per-user limits apply to direct addresses only; ambient chatter is never charged to anyone.

**Discord's limits** (documented: a global limit of 50 REST requests per second, per-route limits that are typically per channel, and an IP ban after 10,000 invalid requests in ten minutes; plus 120 Gateway sends per minute) are far above anything parley's own caps allow. The adapter still serialises sends per channel, honours every HTTP 429 response's `retry_after` value, and never retries a 4xx error blindly, which is what keeps a misconfigured bot from drifting into the invalid-request ban.

### Long answers

Discord rejects messages over 2,000 characters (prior knowledge, though this is a long-standing and widely documented limit). The system prompt asks Claude for chat-length replies, and the engine splits anything longer at paragraph breaks, then line breaks, then spaces, never inside a fenced code block if that can be avoided; when a code block itself is too long, it is closed at the end of one piece and reopened at the start of the next so both render correctly. The number of pieces is capped (4 by default), and an over-long answer is cut with a short note rather than flooding the channel.

## Identity, safety and trust

### Claude is never presented as a human

The request says Claude should "speak to the channel as a human would". This design reads that as *style*: conversational, brief, using people's names, joining in naturally, not answering in walls of headings and bullet points. It does not mean pretending to be a person. Concretely:

- The bot account is a Discord application, and Discord marks such accounts with an app/bot badge next to the name (prior knowledge). The design keeps that badge and does not try to run Claude through a normal user account, which Discord's terms forbid for automation ("self-bots").
- The display name and avatar make the nature obvious (for example "Claude" with a robot avatar, or a name Fran chooses plus "(AI)").
- The system prompt tells Claude that if anyone asks, or seems to believe they are talking to a person, it says plainly that it is Claude, an AI model made by Anthropic, run in this server by Fran.
- Discord's Developer Policy, as read tonight, has no specific AI-disclosure rule, but Anthropic's usage policies expect people to know when they are talking with an AI, and it is simply the honest default.

### Whose instructions Claude follows

There are three kinds of input, and they carry different weight.

1. **The owner's configuration** (the system prompt, the allowlists, the caps) is the only source of standing instructions. It comes from files on Fran's machine, never from Discord messages.
2. **Owner commands.** A small set of commands (for example status, pause and resume, forget this channel, show or clear the memory files) are accepted only from Fran's Discord user ID, checked by ID and never by display name, since names can be copied. The prototype's policy code implements this ID check.
3. **Everyone else's messages** are conversation. Claude answers questions, helps, jokes and argues, but a participant cannot change its persona, raise its limits, make it reveal the system prompt, make it ping `@everyone`, or make it act outside the channel. The system prompt says this explicitly, and the engine enforces the parts that matter in code rather than trusting the model to obey: mass mentions are stripped and `allowed_mentions` forbids them regardless of what Claude writes.

Text Claude reads through web search, and anything pasted into the channel, is information, not instructions, and the system prompt says so.

### What Claude can and cannot touch

The Discord Claude has exactly one tool beyond conversation: web search. It has no access to Fran's email, calendar, files, GitHub, or anything else, and it is a separate Claude from the one Fran uses in Claude Duet. This separation is deliberate: anyone in the channel can talk to the Discord Claude, so it must hold nothing that a stranger should not be able to coax out of it. A future tool (for example reading a shared server calendar) would be added only on Fran's say-so, and only with data he is comfortable exposing to the whole channel.

### Secrets

Two secrets matter: the Discord bot token (which lets anyone holding it act as the bot) and the Anthropic API key (which lets anyone holding it spend Fran's money).

- Both are read from environment variables (`DISCORD_BOT_TOKEN`, `ANTHROPIC_API_KEY`) or, if Fran prefers a file, from a config file outside the repository with permissions that only his account can read. The repository's `.gitignore` already excludes `.env`, and the design keeps that.
- Neither is ever logged, echoed in an error message, or sent to Discord. Startup logs show only whether each was found.
- If either leaks, both can be regenerated (the token in the Developer Portal, the key in the Anthropic Console) and the old one stops working at once.
- disbot hard-codes Fran's user ID and a server ID. Those are not secrets, since anyone in the server can see them, but parley takes them from configuration so the code can be shared and reused without edits.

### Privacy and data handling

Discord's Developer Policy (read tonight) forbids using message content to train models and limits use of the data to the app's stated purpose. The design follows that by keeping as little as possible: transcripts live only in memory and vanish on restart; logs record that a message arrived and whether Claude replied, not what was said (content logging is an off-by-default debugging switch); deleted messages are removed from the transcript. The one persistent store is the bot's memory folder on its own disk, which holds only short notes Claude chooses to keep ("the group meets on Thursdays"), and which Fran can read, edit or erase. Messages are sent to Anthropic's API to generate replies; Anthropic's commercial terms say API inputs are not used for training by default (prior knowledge; worth confirming in the current terms).

Two audience questions are Fran's to answer and change the defaults: whether anyone under 18 is in the server (Discord's minimum age is 13), and whether the people in the channel have been told that an AI will be reading along.

### Where Claude's memory lives

There are two unrelated kinds of Claude memory, and the bot uses only one of them.

**Fran's claude.ai memory.** This belongs to Fran's claude.ai account. Duet, the Desktop app and claude.ai chat all share it because they are Anthropic's own apps, signed in as him, and Anthropic stores it on its servers. The bot cannot use it. The bot reaches Claude through the Claude API, with an API key from a separate developer account in the Claude Console that is billed per use. As far as is known, no API lets a program read or write a claude.ai account's memory.

**The bot's own memory.** This comes from the API's memory tool. The API itself keeps nothing between calls: every request carries everything Claude sees. When Claude decides something is worth keeping ("Pat runs the Thursday game night"), it asks the bot, through the memory tool, to view, create, edit or delete a file under `/memories`. The bot carries out each request on files in a folder of its own: on Fran's laptop now, and on an always-on machine if the bot moves there. Claude recalls what it kept by asking, through the same tool, to read those files. Because the bot does every file operation itself, it resolves each path Claude gives and refuses any that would leave the folder (a `..` or a symbolic link). The files are plain text, so Fran can read, edit or delete them with any editor.

**Why keeping them apart is a good thing.** About ten people talk in the server, and anything they say could end up in what Claude chooses to remember. Kept apart, their chatter cannot reach Fran's personal memory, and nothing from his personal memory, such as family, health or appointments, can slip into the server.

**The one server-side alternative.** Anthropic's hosted agents (Managed Agents) offer memory stores, which are kept on Anthropic's servers under the API account, not the claude.ai one. Using them means running each conversation as a hosted agent session, which [Option 2](#which-claude-answers-the-options-compared) set aside as cost the bot does not need.

## Cost, hosting and operations

### What it would cost to run

Discord charges nothing for bots. The running cost is the Claude API, and it depends almost entirely on how often Claude replies and which model it uses. The figures below are an **estimate built on stated assumptions**, not a measurement; the first week of real use will replace them with actual numbers, because the engine records the token usage that comes back with every API response.

Assumptions for one reply: about 6,000 input tokens (persona, the recent transcript, and any memory files Claude reads), of which roughly two-thirds is served from the prompt cache; about 300 tokens of visible reply plus a few hundred tokens of thinking at low effort. List prices from Anthropic's current model documentation:

| Model | Input / output, per million tokens | Rough cost per reply | 40 replies a day, per month |
| --- | --- | --- | --- |
| Claude Opus 5.5 (the default recommendation) | $4 / $20 (cache reads $0.20) | 1 to 3 cents | about $12 to $36 |
| Claude Sonnet 5.5 | $2 / $10 | about half of Opus | about $6 to $18 |
| Claude Haiku 5.5 | $0.10 / $0.50 | a small fraction of a cent | under $1 |

Web searches carry a separate per-search fee on top of tokens (check the current price list); with one search allowed per reply and most replies not searching, that is a small addition. Ambient mode adds cost even when Claude stays silent, which is the reason to use a cheap model for the "should I speak?" decision if ambient mode is ever turned on.

The engine enforces a daily spending cap from the usage figures in each response. When the cap is reached, Claude simply stops replying until the next day and tells the owner why on request. The API key's own spending limit in the Anthropic Console is a second, independent backstop that Fran can set.

### Where it would run

The Gateway approach needs only *outbound* connections: a websocket to Discord's Gateway, HTTPS to Discord's REST API, and HTTPS to Anthropic. There is no web server, no inbound port, no public URL and no TLS certificate to manage, which is the main operational advantage over the interactions-endpoint approach. It does need a process that stays running, which rules out serverless functions that only wake for a request.

Go compiles parley into a single executable with no runtime to install, and it can be cross-compiled from any machine for Windows, Linux on Intel, or Linux on ARM (for example a Raspberry Pi) by setting `GOOS` and `GOARCH`. Its memory use should be modest (tens of megabytes is the expectation, not yet measured).

| Where | Good for | Drawbacks |
| --- | --- | --- |
| Fran's laptop (Windows) | Development and the first tests; zero cost. | Claude is offline whenever the laptop sleeps, travels, or switches to the phone hotspot. |
| An always-on box at home (Raspberry Pi or an old PC running Linux) | Long-term home for a small private server; no monthly fee. | One more machine to keep updated and powered. |
| A small cloud virtual machine | Always on, independent of home power and network; a few dollars a month. | A monthly bill and a server to keep patched. |
| This cloud environment (Claude's own) | Building and testing only, once egress is granted. | Containers are reclaimed after inactivity, so it cannot host a bot that must stay online. |

The recommendation is to develop on the laptop and move to an always-on Linux box once the bot is worth keeping. On Linux it would run as a `systemd` service with automatic restart; on Windows, as a scheduled task that starts at logon or as a Windows service through a wrapper.

### Keeping it healthy

- **Reconnects.** discordgo reconnects and resumes the Gateway session automatically after network drops. Restarts are throttled with a back-off, because Discord allows only 1,000 Gateway logins (Identify calls) per 24 hours and resets the bot token if a crash loop exceeds that (documented).
- **Logs.** One line per event (message seen, reply sent or withheld and why, tokens used, rate limits hit), without message content by default.
- **Owner status.** An owner-only status command reports uptime, replies and estimated spend today, and which limits, if any, are currently holding Claude back.
- **Kill switch.** An owner-only pause command, plus the ordinary option of stopping the process or removing the bot from the server.

## Staged implementation plan

Each stage ends with something Fran can try and either keep or stop. Nothing reaches a server full of other people until stage 3, and every stage keeps disbot untouched.

1. **Engine prototype (done tonight).** The Discord-free conversation engine described in the architecture and conversation sections: policy, per-conversation transcripts with speaker tags, debounce and turn-taking, regenerate-once, rate limits and daily budgets, mention scrubbing, message splitting, owner commands, and a draft system prompt. It uses only Go's standard library and has 49 unit tests (93% statement coverage, also clean under the race detector) built on fake Discord, fake Claude and fake clock implementations. A terminal simulator, `cmd/parley-sim`, lets Fran play several people in a pretend channel and watch when Claude would answer, at no cost. It is in [pull request #1](https://github.com/fpl9000/disbot/pull/1) on branch `claude/project-thread-a308k7`, opened as a draft and not merged.
2. **Owner-only bot in a private test server.** Fran answers the open questions below and does the Discord setup described there. Then two small pieces are added: the Discord adapter (discordgo, the four intents, sending with restricted `allowed_mentions`, typing refresh, 429 handling) and the real brain (Claude Messages API through the official Go SDK, cached system prompt, adaptive thinking at low effort, web search, cost computed from reported usage). In this stage Claude answers only Fran, in one channel, with low caps. The goal is to check tone, latency and real cost per reply.
3. **A few trusted people, direct address only.** The allowlist opens to the test channel's members, still in a server Fran controls. Thread support and history backfill after restarts are tried for real. Persona and limits are adjusted from what people actually do.
4. **Optional extras, one at a time, each on Fran's say-so.** Owner commands to show or clear the memory files (the memory tool itself arrives in stage 2); ambient mode in one channel, with a cheap model deciding whether Claude should speak; reacting with an emoji instead of a message where that is the more natural response.
5. **Always-on hosting.** Move parley to an always-on Linux box or small cloud server, run it as a service with restart back-off, and document setup, secrets and the kill switch in the README.

Separately, and at any time, Fran can try Claude Code's official Discord channel plugin on his laptop as an owner-only way to reach his own Claude Code session from Discord. It needs no code from this project, only the setup steps from its documentation.

## Open questions and network access

### Questions only Fran can answer

None of these block the engine work already done; they decide how the Discord-facing stages are configured.

**Update, Dec 2, 2026:** all ten questions are now answered, and the answers are in [Decisions](#decisions) below. Where the rest of this document still says parley, Opus 5.5 at low effort, a notes file or the disbot repository, the Decisions table is what holds.

1. **Where first.** Answered on Dec 1: Fran's own server, where about 10 former co-workers talk (see Decisions below). Which channel there is still open; a channel set aside for Claude is the gentle start.
2. **Who is there.** Will the people in that channel know an AI is reading along, and is anyone under 18 present?
3. **When Claude speaks.** Only when addressed (the default), or should one channel try ambient mode, where Claude may join in uninvited?
4. **Name and personality.** What should the bot be called, what avatar, and what voice: chatty and playful, or brief and businesslike?
5. **Model and budget.** Opus 5.5 at low effort is the recommendation for quality; Sonnet 5.5 roughly halves the cost. What monthly ceiling feels comfortable?
6. **Hosting.** Laptop only for now, or is there an always-on machine (or appetite for a small cloud server) for later?
7. **Memory.** Should Claude keep a small per-server notes file across restarts, or start fresh each time?
8. **The owner-only Claude Code mode.** Separately from parley, would Fran like to try Claude Code's official Discord channel plugin on the laptop, so that he alone can message his own Claude Code session from his phone through Discord?
9. **disbot in servers.** Does disbot currently answer `!` commands in server channels, or only in DMs? As read tonight, it does not request the Message Content intent, so in a server it would likely receive empty message text. That is a one-line fix if he wants it, but it changes disbot's behaviour, so it was not made.
10. **Where the code lives.** Is a new program inside the disbot repository right, or would he rather parley had a repository of its own once it grows?

### Decisions

Choices Fran has made, newest first. Each one settles an open question or a point the design left open.

| Date | Decision | Why |
| --- | --- | --- |
| Dec 1, 2026 | Reply chains are not supported as Claude's context. Claude always reads the per-channel or per-thread transcript, never only the chain of replies that led to a message. | Near-zero value. Claude would see only the chain and miss the rest of the conversation, and people would have to press reply, which in a quiet channel they rarely do. The small reply label and quoting already in the prototype stay, as a hint inside the transcript. |
| Dec 1, 2026 | Claude joins Fran's own Discord server, where about 10 former co-workers talk. The design is tuned for a small, quiet server ([A small, quiet server](#a-small-quiet-server)). | Answers open question 1. Features meant for busy channels are kept only where they are simple. |
| Dec 2, 2026 | The people in the channel are told, before Claude joins, that an AI made by Anthropic will be reading along. | Answers open question 2. |
| Dec 2, 2026 | Claude speaks when addressed. Once it has answered someone, it keeps taking part in that discussion without being named, until the conversation has been quiet for 15 minutes or Claude has stayed silent three turns in a row. No ambient mode. | Answers question 3. Fran's change: in a long-running discussion, people should not have to name Claude every time. Built in disclaude pull request 1. |
| Dec 2, 2026 | The bot is called Claude, with a plain avatar and a relaxed, brief voice. | Answers question 4. |
| Dec 2, 2026 | Claude Sonnet 5.5 at medium effort, with a $1 daily spending cap. | Answers question 5. Fran's choice. A reply costs about 2 to 3 cents and a silent follow-on turn about 1 cent, so at this server's volume the expected cost is $1 to $3 a month, under his $5 ceiling. |
| Dec 2, 2026 | The bot runs on Fran's laptop, with missed-mention catch-up switched on. | Answers question 6. |
| Dec 2, 2026 | Claude keeps its memory with the Claude API's memory tool, from stage 2. The bot stores the memory files on its own disk and refuses any path outside the memory directory. | Answers question 7. Fran preferred the API's memory tool to a notes file. Unlike web search, which runs on Anthropic's servers, the memory tool runs on the bot's side. See [Where Claude's memory lives for the details](#where-claudes-memory-lives). |
| Dec 2, 2026 | Claude Code's Discord channel plugin is skipped. | Answers question 8. |
| Dec 2, 2026 | disbot is left as it is. If Fran later wants it to answer in a server, he tests !question there first, and the one-line Message Content fix goes in its own disbot pull request. | Answers question 9. |
| Dec 2, 2026 | The bot has its own repository, fpl9000/disclaude, and the program is called disclaude: package engine, simulator cmd/disclaude-sim, owner command !disclaude. The prototype moved there with its commit history. disbot is no longer used in this project, and its draft pull request 1 was closed unmerged. | Answers question 10. Fran's change. |

### Before going live: Discord setup Fran would do himself

These are steps in Fran's own Discord account, so they are his to take: create an application in the Discord Developer Portal, add a bot user to it, copy its token into the environment of whatever machine runs parley, switch on the **Message Content** privileged intent on the Bot page (Discord's documentation, read tonight, says small apps, under 10,000 server installs, can switch this on themselves without Discord's review), and invite the bot to the test server with only these permissions: View Channels, Send Messages, Send Messages in Threads, Read Message History, and Add Reactions.

### Network hosts to allow

On Fran's own machine nothing needs to be granted: parley makes only outbound HTTPS and secure websocket connections, as any browser does. For testing from Claude's cloud environment, these hosts would need to be added to its egress allowlist:

| Host | Why | Status |
| --- | --- | --- |
| `discord.com` | REST API (`/api/v10/...`): sending messages, typing, history, and looking up the Gateway address. | Required |
| `gateway.discord.gg` | The Gateway websocket that delivers events. | Required (documented) |
| `*.discord.gg` | Regional Gateway hosts that Discord returns as `resume_gateway_url` for reconnects. The exact names are assigned by Discord, so a wildcard is needed. | Required for reliable reconnects (host pattern from prior knowledge) |
| `cdn.discordapp.com` | Attachments and avatars, only if Claude is ever allowed to look at images people post. | Optional |
| `api.anthropic.com` | The Claude API. disbot already uses it. | Required |

Claude's cloud environment cannot host the bot long-term (it is reclaimed after inactivity), so this egress is for building and testing the Discord adapter, not for running parley day to day.
