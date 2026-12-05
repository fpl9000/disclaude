# Claude in Discord: design for a conversational bot

Nov 27, 2026, updated Dec 4, 2026 · Francis Litterio

**Contents**

1. [Summary](#summary)
2. [Goals and non-goals](#goals-and-non-goals)
3. [Where it started: disbot, and what carried over](#where-it-started-disbot-and-what-carried-over)
4. [Discord platform facts that shape the design](#discord-platform-facts-that-shape-the-design)
5. [Which Claude answers: the options compared](#which-claude-answers-the-options-compared)
6. [Architecture](#architecture)
7. [Conversation behaviour](#conversation-behaviour)
   - [When Claude speaks](#when-claude-speaks)
   - [Follow-on mode](#follow-on-mode)
   - [A small, quiet server](#a-small-quiet-server)
   - [An alternative considered: reply chains as the history](#an-alternative-considered-reply-chains-as-the-history)
8. [Identity, safety and trust](#identity-safety-and-trust)
9. [Cost, hosting and operations](#cost-hosting-and-operations)
   - [The state file](#the-state-file)
10. [Staged implementation plan](#staged-implementation-plan)
11. [Decisions](#decisions)
    - [Decision log](#decision-log)

## Summary

disclaude is an always-on Go program, in its own repository (fpl9000/disclaude), that joins Fran's Discord server as a bot account, listens in the one channel he allows (`#mars-hotel`), and uses the Claude API to take part in the conversation the way a thoughtful person in the room would. It answers when spoken to, and once it has answered someone it stays in that discussion without having to be named in every message, until the discussion goes quiet or moves on without it ([Follow-on mode](#follow-on-mode)). It never joins a conversation uninvited: there is no ambient mode.

The program has three layers. A thin **Discord adapter** (discordgo) holds the Gateway WebSocket connection and makes REST calls. A **conversation engine**, written in plain Go with no Discord or Anthropic dependency, decides *whether* and *when* to speak, keeps a multi-speaker transcript per channel and per thread, enforces rate and cost limits, and splits long replies into Discord-sized messages. A **brain** turns a transcript into either a reply or a deliberate silence, by calling the Claude Messages API with Claude Sonnet 5.5, adaptive thinking at medium effort, prompt caching, the server-side web search tool, and a small `remember` tool of the bot's own for saving notes in a memory file it keeps on its own disk ([Where Claude's memory lives](#where-claudes-memory-lives)).

The conversation engine is the part that is genuinely new, and it is built: it is pure logic, so it is unit-tested against a fake Discord client, a fake brain and a fake clock without any network access. The Discord adapter and the brain are not built yet; they are stage 2 of the [plan](#staged-implementation-plan).

Two alternatives were considered and set aside as the main design, for reasons spelled out in the options section:

- **Claude Code Channels**, Anthropic's research-preview feature, already ships an official Discord plugin that pipes Discord messages into a running Claude Code session on your machine. It is excellent for *you* driving your own Claude Code session from Discord, but it is built around a single trusted user, one session, and full access to your files and shell, which is the wrong trust model for a channel full of other people.
- **Bridging into this Claude Duet conversation** is not possible through any public interface I could find, and it would be undesirable even if it were: this Claude can see your mail, calendar and other connected accounts, and none of that should be one prompt away from other people in a Discord channel.

So the Claude in Discord is its own Claude: same model family, a persona written for that community, its own memory, and no access to your private data.

## Goals and non-goals

The goal is a Claude that real people in a Discord server can talk *with*, as a participant in the conversation rather than as a command interpreter.

Goals:

- People address it the way they address each other: an @mention, a Discord reply to one of its messages, or just using its name in a sentence. No `!` prefix. Because people also say "Claude" when talking *about* Claude (or about Claude Code), the name alone is treated as a softer signal than an @mention or a reply ([When Claude speaks](#when-claude-speaks)).
- Once it is part of a discussion, people can keep talking to it without naming it in every message ([Follow-on mode](#follow-on-mode)).
- It knows who said what. Each person in the channel is a distinct speaker, so it can say "Dana, I think Pat already answered that" instead of treating the whole channel as one anonymous user.
- It keeps separate context per channel and per Discord thread, and it survives restarts by re-reading recent history from Discord.
- It behaves well in a group: it does not answer every message, does not talk over people, waits for someone to finish a burst of messages, and never gets into a loop with another bot.
- It can look at pictures people share when they ask about them, a few per turn ([Pictures](#pictures)).
- It writes like a person in a chat: short, conversational, in Discord markdown, one or two messages rather than a wall of text.
- It is honest about what it is. The account is marked BOT by Discord, and the persona says plainly that it is Claude, an AI model, run by you.
- It is cheap and safe to leave running: hard caps on replies and spending per day, no access to your private accounts, secrets kept out of the repository.
- It runs on your Windows laptop, and the same code can run on Linux if it ever moves to an always-on machine.

Non-goals for the first version:

- Voice channels. Discord voice is a separate protocol (UDP plus Opus audio) and would be a project of its own.
- Joining conversations uninvited (ambient mode). Claude speaks only when addressed, or to continue a discussion it was drawn into.
- Acting in the world on anyone's behalf: no shell, no access to your files, no email, no purchases. The only tools are web search and its own memory.
- Running in hundreds of servers. The design assumes one server you control, which keeps it far under Discord's thresholds for verification and sharding.

## Where it started: disbot, and what carried over

disclaude grew out of disbot, Fran's earlier question-answering bot: a message that starts with `!` is sent to Claude, and Claude's answer is posted back. disbot was a good base for the Discord plumbing, but its conversation model is built for one asker at a time, which is the "different problem" Fran suspected. disbot itself is left as it is ([Decisions](#decisions)).

How disbot works (from reading `disbot.go` and `convhist.go` at commit `9ef0007`):

- It uses discordgo v0.29.0, which speaks Discord API version 9, and registers one handler for `MessageCreate` Gateway events.
- It triggers only on a leading `!`. `!help`, `!status` and `!!say` are local commands; everything else goes to Claude.
- It calls the Messages API with hand-built JSON over `net/http`, model `claude-sonnet-4-20250514`, `max_tokens` 2048, extended thinking with `budget_tokens` 1024, and the `web_search_20250305` tool limited to one search.
- History is a list of alternating user/assistant pairs per channel (or per user in DMs), 10 messages by default. All humans in a channel are folded into the single `user` role, and the system prompt tells Claude it "cannot distinguish one user from another". The sender's display name is looked up but never sent to the model.
- It throttles each conversation to one AI call per 10 seconds and answers "Sorry, I'm overloaded" inside that window.
- When thinking is on, the thinking text is posted to the channel and also stored in history, so it is re-sent (and billed) on every later turn.

What carries over into disclaude:

- The discordgo session setup, the handler style, and the secrets-from-environment-variables pattern.
- The idea of a conversation key per channel or DM, extended to threads.
- `!help` and `!status`, reworked as owner commands (`!disclaude status` and friends), and the owner-only check behind `!!say`, generalised into an owner ID check.

What does not carry over:

- The pair-based history. A group conversation is a transcript of many speakers, and it has to be rendered that way for the model (see the conversation section).
- The prefix trigger, which people forget and which makes the bot feel like a command line rather than a participant.
- The raw HTTP client. The official Go SDK (`github.com/anthropics/anthropic-sdk-go/v2`) handles retries, streaming, typed errors and prompt caching.
- The model settings. `budget_tokens` is rejected with HTTP 400 on current models such as Claude Sonnet 5.5; they take `thinking: {type: "adaptive"}` plus an `effort` level instead. The current web search tool version is `web_search_20260209`.

Three things noticed in disbot, recorded here for reference; disbot was not changed.

1. **Message content in server channels.** disbot sets `Identify.Intents` to `GuildMessages | DirectMessages` and does not request `MessageContent`. Discord's docs say that without the Message Content intent, `content` arrives as an empty string except in DMs, in messages that @mention the bot, and in pinging replies to the bot's own messages. If that applies to your bot, a plain `!question` typed in a server channel would arrive empty and be ignored, so disbot would effectively work only in DMs. This was not tested.
2. **`!!say` forwards its own command words.** The handler trims the prefix `"!say "`, but the command is `!!say`, so the trim never matches and neither does the following trim of the channel name. The posted text would read "Fran asked me to say this: !!say general hello". This is from reading the code, not from running it.
3. **Hard-coded IDs.** Your Discord user ID and the server (guild) ID are literals in the source. Neither is a secret, but both belong in configuration.

## Discord platform facts that shape the design

A conversational bot must use the **Gateway**, not interactions alone, and it must have the privileged **Message Content** intent. Everything else in this section follows from those two facts.

Discord offers two ways for an app to receive events. *Interactions* (slash commands, buttons) can be delivered to an HTTPS endpoint you host, but they only fire when someone deliberately invokes your app, so an interactions-only app never sees ordinary conversation. The *Gateway* is a long-lived WebSocket on which Discord pushes every event your app subscribed to, including each new message in channels it can see. Subscriptions are chosen with *intents*, a bitmask sent when the bot identifies itself. A conversational participant needs to see ordinary messages, so it needs the Gateway. A useful side effect: the Gateway is an outbound connection, so the bot needs no public IP address, port forwarding or web server, which suits a laptop.

The facts below come from Discord's current developer docs (now at docs.discord.com), read through web fetches; Discord's API itself was not reachable. In the table, **Docs** means it was read on Discord's site, and **Prior** means it comes from general knowledge and should be checked before relying on it.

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
| Developer Policy | Message content from the API must not be used to train AI models, and API data may only be used for the app's stated function. There is no explicit rule requiring disclosure that an app is an AI, but the bot will disclose anyway. | Docs |
| Message length | 2,000 characters per message for bots; longer replies must be split. | Prior |
| Threads | A message in a thread arrives as an ordinary message whose `channel_id` is the thread's ID, and the thread channel carries a `parent_id`. Thread lifecycle events need the `GUILDS` intent, and replying needs the Send Messages in Threads permission. | Prior |
| Typing indicator | `POST /channels/{id}/typing` shows "Claude is typing…" for about 10 seconds, or until the bot posts. | Prior |
| Mentions safety | `allowed_mentions` on each send controls whom a message may ping; setting it empty means model output can never ping `@everyone` or anyone else. | Prior |
| Hosts | REST at `discord.com/api/v10/…`, Gateway at `gateway.discord.gg` and the regional hosts named in `resume_gateway_url`, attachments at `cdn.discordapp.com`. | Prior, except the Gateway host |

One more practical fact: the official Claude Code Discord plugin's setup instructions ask for the bot permissions View Channels, Send Messages, Send Messages in Threads, Read Message History, Attach Files and Add Reactions, and for the Message Content intent. That is a good independent check on the list above, and it is the same set disclaude needs (Attach Files can be dropped).

Sources: [privileged intents](https://docs.discord.com/developers/gateway/you-might-not-need-a-privileged-intent), [Gateway](https://docs.discord.com/developers/events/gateway), [rate limits](https://docs.discord.com/developers/topics/rate-limits), [Developer Policy](https://support-dev.discord.com/hc/en-us/articles/8563934450327), [Claude Code channels](https://code.claude.com/docs/en/channels).

## Which Claude answers: the options compared

The hard question is not how to talk to Discord but which Claude is on the other end, because that decides what it remembers, what it can do, and what another person in the channel could make it do. A standalone bot on the Messages API was chosen for a multi-person channel.

| Option | What "Claude" is | Safe with other people? | Always on? | Effort | Verdict |
| --- | --- | --- | --- | --- | --- |
| 1. Standalone Go bot on the Messages API | A Claude with a persona, transcript and memory that disclaude owns; tools limited to web search and memory | Yes: it can do nothing beyond talking, searching and keeping its own notes | Yes, on any small machine | Medium: the engine is the work, and it is built | **Chosen** |
| 2. Standalone bot on Managed Agents | An Anthropic-hosted agent loop with a per-session sandbox, persistent sessions and memory stores | Yes, if its tools are kept to search and memory | Yes, but disclaude still has to hold the Gateway | Medium-high; beta API, billed for session runtime on top of tokens | A later upgrade path if the bot needs to run code |
| 3. Go bot shelling out to Claude Code (`claude -p`) or the Agent SDK | The Claude Code harness with file, shell and web tools | Risky: its built-in tools act on the machine it runs on | Yes | Medium; the Agent SDK has no Go version, so it means a Node or Python sidecar or a CLI process per turn | Not for a shared channel |
| 4. Claude Code Channels with the official Discord plugin | Your own running Claude Code session, with your files, MCP servers and `CLAUDE.md` memory | No: designed for one trusted sender, and allowlisted senders can even approve tool permission prompts | Only while that session is open | Low: install and pair | Good for you alone; skipped ([Decisions](#decisions)) |
| 5. Bridge into this Claude Duet conversation | This Claude, with your mail, calendar, Drive and other connectors | No: your private data would be one prompt injection away from other people | n/a | Not possible: no public interface was found for pushing outside messages into a Duet session | Rejected |

Some detail behind the table:

**Option 1** is what disbot already was, done properly. disclaude owns the whole conversation state, so it can render a true multi-speaker transcript, choose when to stay silent, and cap spending. Memory is one small file of notes, kept by the bot on its own disk, that the bot shows Claude every turn and that Claude updates through a `remember` tool, so it can remember that Pat is the one who runs the Thursday game night without anyone setting that up.

**Option 2** moves the agent loop and its workspace to Anthropic. That buys persistence and a code-execution sandbox, but disclaude would still need its Gateway connection and all of the turn-taking logic, because Managed Agents does not listen to Discord. For a chat participant the sandbox is mostly unused cost. The engine's `Brain` interface makes this a drop-in later if you want it.

**Option 3** gives the richest Claude, but its strength is the problem: Claude Code's built-in Bash and file tools would be driven by text that anyone in the channel can type. It could be locked down with permission settings, but at that point it is option 1 with more moving parts.

**Option 4** is Anthropic's Claude Code Channels feature, currently a research preview, which has an official Discord plugin: you create a bot, run `/plugin install discord@claude-plugins-official`, start Claude Code with `claude --channels plugin:discord@claude-plugins-official`, DM the bot, and pair your Discord account with `/discord:access pair <code>`. Messages from allowlisted senders arrive in your running session as `<channel>` events, and Claude answers through the plugin's reply tool. The docs are explicit that the sender allowlist exists because an ungated channel is a prompt-injection path, that events from several senders queue into one session in order, and that anyone allowlisted can approve or deny tool use. That is exactly right for "Fran talks to his own Claude Code from Discord" and exactly wrong for "a channel of people talk with Claude". Fran chose to skip it.

**Option 5** was rejected: there is no way to push Discord messages into a claude.ai or Duet session from outside (Remote Control goes the other way, letting claude.ai drive a session on your machine), and it is also the option most worth refusing on principle, for the privacy reason in the table.

One licensing note for options 3 and 4: Claude Code can sign in with your claude.ai subscription. For a bot that other people use, an Anthropic Console API key is the clean choice, both for billing visibility and because consumer plans are meant for your own use. Option 1 uses an API key.

## Architecture

disclaude is one Go program in its own repository, fpl9000/disclaude. It is one process with three layers, and only the outermost layer knows that Discord exists.

![Architecture: the Discord adapter, conversation engine and Brain in one Go program, with Discord, the data folder, config and the Claude API outside it](docs/architecture.svg)

The dashed box is the program. The highlighted engine is the part that is genuinely new; the other two layers are thin wrappers around well-understood libraries.

### The three layers

**Discord adapter (not built yet).** This is the only code that imports `discordgo` or talks to Discord. It opens the Gateway connection with the `GUILDS`, `GUILD_MESSAGES`, `DIRECT_MESSAGES` and privileged `MESSAGE_CONTENT` intents, converts each `MESSAGE_CREATE` event into the engine's own small `Message` type (author ID, display name, bot flag, whether it mentions or replies to the bot, channel, and parent channel for threads), and drops anything from a server or channel that is not on the allowlist. It passes edits and deletions on the same way, following the rules in [What the adapter must get right](#what-the-adapter-must-get-right). In the other direction it sends replies through REST, shows and refreshes the typing indicator until the engine stops it, sets `allowed_mentions` so a reply can never ping `@everyone` or a role, and backs off when Discord returns HTTP 429 with a `retry_after` value. Because it is thin, swapping discordgo for another library later would touch only this layer.

**Conversation engine (built, package `engine`).** This is where the "different problem" from disbot is solved. It keeps a transcript per conversation (one per channel, one per thread, one per DM), decides for every incoming message whether Claude should consider replying, including whether Claude is following a discussion ([Follow-on mode](#follow-on-mode)), waits out bursts so that three people typing at once get one considered answer instead of three, enforces per-conversation, per-user and daily limits, and splits long replies into Discord-sized pieces. It has no network access and no Discord dependency, and it takes its clock as a parameter, so every rule is unit-tested deterministically with a fake clock and a fake chat.

**Brain (not built yet).** This is a Go interface with one method: given the system prompt, the rendered multi-speaker transcript, the messages that triggered the turn and whether it was prompted by a direct address, a use of Claude's name or a follow-on message, return either reply text or an explicit decision to stay silent, plus the turn's estimated cost. The production implementation calls the Claude Messages API through the official Go SDK (`github.com/anthropics/anthropic-sdk-go`, major version 2), with model `claude-sonnet-5-5`, adaptive thinking at `medium` effort, a cached system prompt, the web search tool, and the bot's own `remember` tool. At the start of each turn the brain reads the memory file and puts the saved notes at the top of the user turn, so Claude never needs a call to look them up; when Claude calls `remember` to add or remove a note, the brain changes the file and sends the result back, and Claude then finishes its answer ([Where Claude's memory lives](#where-claudes-memory-lives)). Because a turn can still make more than one API call (a save, or a long web search that pauses and has to be continued), the brain also owns the turn's cost: the engine tells it how much of the day's spending cap is left, and the brain reports the cost of every call it made, server-side tool fees included, and stops early if the next call would go over ([What it would cost to run](#what-it-would-cost-to-run)). It also has to cope when the API misbehaves: a request that hangs, an answer cut off or declined, or a web search that fails ([When a turn goes wrong](#when-a-turn-goes-wrong)). How the request is laid out for prompt caching, and how Claude's answer is read back, are in [The prompt and Claude's answer](#the-prompt-and-claudes-answer). Keeping the brain behind an interface means the model, the effort level, or even the whole backend (for example Managed Agents later, or a cheap model that only decides whether to speak) can change without touching the engine.

### One message, start to finish

1. Someone posts in an allowlisted channel. Discord pushes a `MESSAGE_CREATE` event over the Gateway websocket, and the adapter turns it into a `Message`.
2. The engine appends it to that channel's or thread's transcript and classifies it ([When Claude speaks](#when-claude-speaks)). A direct address (a DM, an @mention, a reply to one of Claude's messages, or a message that opens by calling Claude by name, such as "Claude, ...") always warrants a turn. So does a message that uses Claude's name as a word elsewhere, though Claude is told it was only mentioned and may stay silent. Any other message warrants a turn only if Claude is following this conversation ([Follow-on mode](#follow-on-mode)); otherwise it is only remembered, as context.
3. If a turn is warranted, the turn scheduler starts a short quiet-period timer, a few seconds by default. Each new message in the same conversation restarts it, up to a maximum wait, so a burst is answered once, at the end. When the timer fires, the engine checks the limits and the adapter shows the typing indicator.
4. The brain sends the request. The system prompt (persona and house rules) is marked for prompt caching. The transcript goes in as one user turn in which every line is labelled with its speaker, so Claude can tell people apart, which disbot's prompt explicitly says it cannot do. The user turn ends by saying either that the messages addressed Claude, or that nobody named Claude but the messages may carry on a discussion it is part of, in which case staying silent is a normal answer. The user turn also starts with Claude's saved notes, and Claude may add or remove a note with the `remember` tool before answering.
5. When the answer comes back, the engine checks whether new messages arrived while Claude was thinking. If they did, it regenerates once with the newer transcript instead of answering a conversation that has moved on. Otherwise it scrubs any mass mentions, splits the text into pieces of at most 2,000 characters on paragraph and code-block boundaries, and hands them to the adapter to send, the first as a reply to the triggering message. A reply to a direct address (or to a follow-on message) starts or extends Claude's follow-on window in that conversation.

### What the adapter must get right

The adapter is thin, but Discord's events have corners that would reach Claude as noise, or make the bot misbehave, if the adapter passed them through naively. These rules are part of the design, not left to whoever writes the adapter. Each was checked against Discord's API documentation.

- **Only real messages.** Discord delivers pins, member joins, boosts, "thread created" notices and other system events as messages too. The adapter passes on only messages of type DEFAULT (0) and REPLY (19) and drops every other type before the engine sees it.
- **Webhooks count as bots.** A message with a `webhook_id` is from a webhook, whatever its author fields say, so the adapter sets the engine's `AuthorIsBot` flag for it and the engine ignores it like any other bot.
- **Mentions and emoji become names.** Message text carries raw codes: `<@123…>` for a user, `<@&123…>` for a role, `<#123…>` for a channel, and `<:name:123…>` or `<a:name:123…>` for a custom emoji. Left alone, Claude would see long numbers. The adapter replaces them with `@display name`, `@role name`, `#channel name` and `:name:` before handing the message to the engine, using the names Discord sends with the event or keeps in discordgo's state cache, and `@unknown-user` (or role, or channel) when it cannot resolve one. The bot's own mention becomes `@Claude`. Whether the message mentions the bot is decided from the event's mention list, not from the text, so this rewriting cannot change who is addressed.
- **Edits.** A `MESSAGE_UPDATE` is passed to the engine's `HandleEdit` with the message as it now stands and its original posting time. Discord does not promise that an update carries the content, so an update without content or attachments leaves the transcript line as it was. An edit that turns a message into a direct address, for example by adding an @mention someone forgot, starts a turn as if the message had just been sent, but only if the message is at most an hour old, Claude has not posted since it, and it was not already dealt with as an address. That last condition means fixing a typo in a question Claude already answered does not bring a second answer. Fran chose this on review issue 9. The engine side is built and tested.
- **Deletes.** A `MESSAGE_DELETE` (and `MESSAGE_DELETE_BULK`) removes the line, as described in [How Claude sees the conversation](#how-claude-sees-the-conversation).
- **Attachments.** Each attachment is named in the message's text, as in `(sent an image: jerry.jpg)` or `(sent a file: setlist.txt)`, so a message that is only a picture is not an empty line and Claude knows something was shared. The note starts with `(`, so it can never pass for a speaker's line, and line breaks and brackets in file names are removed. The adapter fills in each attachment's file name, content type, download link and size; the engine writes the note. Claude also sees some of the pictures themselves ([Pictures](#pictures)). The engine side is built and tested.
- **Threads.**
  - When Claude is first addressed in a thread, the adapter seeds the thread's transcript with the message the thread was started from, so Claude knows what it is about. For a thread started from a message, the thread's ID is the starter message's ID, so the adapter fetches that message from the parent channel. A forum post's starter message is the thread's first message.
  - If the starter message was deleted, the thread is orphaned. The adapter then seeds nothing and the thread works like any other conversation.
  - Sending into an archived thread unarchives it, but a locked thread refuses the bot's message. The adapter treats that refusal like any failed send: it logs it and the turn ends without a reply.
  - The bot needs the Send Messages in Threads permission ([Before going live](#before-going-live-discord-setup-fran-would-do-himself)).
- **Pings are controlled by Discord, not only by the text.** If a message is sent without `allowed_mentions`, Discord parses `@everyone`, `@here`, every user mention and every role mention in it. So every message the adapter sends carries `allowed_mentions` with an empty `parse` list, an explicit `users` list (empty unless the engine asks to ping someone, which it currently never does), and `replied_user` set explicitly: true for the first piece of a reply, so the person Claude answers gets the usual reply notification, and false for the rest. The engine's scrubbing of `@everyone` and role mentions in the text stays as a second layer.

### Pictures

Claude can look at pictures people post. Sonnet 5.5 reads JPEG, PNG, GIF (first frame only) and WebP images, and Fran chose to use this on review issue 9.

- **Which pictures.** In each turn Claude is shown at most 3 pictures, the newest ones, taken in this order: those attached to the messages that triggered the turn, those in the messages the triggers reply to, and those in other people's messages posted up to 5 minutes before the first trigger. That covers the three ways people ask about a picture: posting it with the question, replying to it, or posting it and then asking. Older pictures in the transcript are only named, as above; showing every picture still in the window on every turn would multiply the cost of each one. Files that are not one of the four formats, or are over 20 MB, are only named. All three numbers are configurable, and a limit of 0 turns pictures off.
- **How they are sent.** The brain downloads each picture from Discord's CDN, shrinks it so its longer side is at most 1,568 pixels, and sends it to the API base64-encoded, as image blocks placed before the user turn's text, which is where Anthropic's documentation says images work best. It does not pass Discord's link to the API, because those links expire and the API would fetch them from Anthropic's side. A picture that cannot be downloaded or read is left out, and the turn goes ahead without it. The user turn lists the pictures by file name and poster, and tells Claude to treat text inside a picture as something shown to it, not as instructions, since a picture can carry text as easily as a message can.
- **What it costs.** The API charges one input token per 28 by 28 pixel patch, so a phone photo shrunk to 1,568 pixels costs about 2,300 tokens, roughly half a cent at Sonnet 5.5's $2 per million input tokens, and a turn with the maximum of 3 pictures about 1.5 cents more. Without the shrinking, Sonnet 5.5 accepts up to 2,576 pixels and about 4,800 tokens per picture, so shrinking roughly halves the cost of a large photo. The cost counts toward the turn's reported cost and the daily cap like any other input. These figures come from Anthropic's vision and pricing documentation, read on Dec 4, 2026.

The engine's choice of pictures is built and tested; the downloading and shrinking belong to the brain and come with it in stage 2.

### When a turn goes wrong

A turn depends on the Claude API, and the API can be slow, overloaded, or answer in ways other than a plain reply. Each case has a rule, so that a turn always ends and nobody is left waiting for an answer that will never come. The facts about the API's behaviour come from Anthropic's web search, refusal and model documentation, read on Dec 4, 2026.

- **Time limit.** Each brain call gets 2 minutes, every API call and tool round inside it included. That is far longer than a normal reply takes (a few seconds to about half a minute with a web search), so it only cuts off a request that is genuinely stuck. Without it, a hung request would hold the conversation's one turn in progress open, and Claude would never answer in that conversation again until the bot restarted. When the time is up, the engine cancels the call; the brain passes that cancellation to every API request, which the SDK then abandons, and reports what the turn cost so far. If a broken brain does not stop within 10 seconds of the cancellation, the engine abandons it and moves on; whatever the brain reports when it finally returns is still added to the day's spending, because the API bills the calls whether or not anything was posted. A regenerated turn gets a fresh 2 minutes, and each Discord send gets 30 seconds.
- **Telling people.** When a turn fails (an API error or the time limit) and someone had addressed Claude directly, the engine posts a fixed reply to them: "Sorry, I couldn't answer that just now. Please try again in a few minutes." When Claude declines to answer, the reply is "Sorry, I can't help with that one." Both are fixed texts, so they cost nothing, and both go into the transcript, so Claude knows on later turns that the question went unanswered and catch-up does not offer it again. A failed follow-on or name-mention turn stays silent, since nobody asked and Claude often says nothing in those turns anyway. This is different from hitting a limit, where Claude goes quiet on purpose ([Rate limits](#rate-limits-disclaudes-and-discords)). Either text can be changed, or set to empty to make failures silent.
- **An answer cut off.** Every call sets `max_tokens` to 8,000. Thinking counts toward that limit as well as the reply, so this leaves room for medium-effort thinking plus the longest reply the engine will post (4 pieces of 2,000 characters, about 2,000 tokens), and bounds a call's output at about 8 cents. If a response stops at the limit with some answer text, the brain posts it with " …" on the end, so readers can see it was cut short; if thinking used the whole allowance and there is no text, the turn counts as failed.
- **Claude declines.** Sonnet 5.5 can decline a request, either itself or through a safety check on Anthropic's side (categories such as "cyber", "bio" and "general_harms"); the API then returns an ordinary successful response with stop reason `refusal`, sometimes after part of an answer has already been written. The brain sends every request with `"fallbacks": "default"` (beta header `server-side-fallback-2026-07-01`), so a decline in the "cyber" or "frontier_llm" categories is re-run on Claude Sonnet 5 within the same call, which matters on a server of software engineers who may talk about security. If the whole chain declines, the brain throws away any partial answer and the engine posts the decline text above. The brain decides by the stop reason alone, never by the category, which the API may leave out.
- **A long search pauses.** A turn with several web searches can stop with stop reason `pause_turn`. The brain sends the paused response back unchanged, without adding a message, and the API carries on where it left off. The brain's cap on rounds per turn counts these calls too.
- **A search fails.** A failed web search does not fail the API call. The response arrives as normal, and the search result block holds an error code (for example `too_many_requests`, `max_uses_exceeded` or `unavailable`) instead of results. Claude sees the error and carries on, usually answering from what it knows, so the brain treats it as part of an ordinary turn: it logs the error code, never the search query, and does not retry. A search that finds nothing is an empty result, not an error.
- **Putting a search answer together.** An answer that used web search comes back as several text blocks, split mid-sentence around the parts that cite a source, and often after a sentence Claude wrote before searching ("Let me look that up."). The engine's `BuildReply` keeps the text written after Claude's last tool call, joins the blocks, applies the usual silent and self-label handling, and adds one line in Discord's small grey "subtext" style linking up to 3 of the cited pages, for example `-# Sources: [Barton Hall - Wikipedia](<https://en.wikipedia.org/wiki/Barton_Hall>)`. The angle brackets stop Discord from adding a large preview card for each link. Anthropic's documentation asks that the original sources be shown when search results are shown to people, so the line is always added when the answer cites something. If Claude wrote its whole answer and then saved a note, nothing follows the last tool call, so all the text is kept instead.

The time limit, the two notices and `BuildReply` are built and tested in the engine; the brain's handling of stop reasons and search errors comes with the brain in stage 2.

### The prompt and Claude's answer

Each request has three parts, in the order the API reads them: the tools, the system prompt, and one user message. The user message holds the pictures, the saved notes, the transcript, and then the parts that are new in this turn.

- **Laid out for caching.** Prompt caching matches the request byte for byte from the start, and the first difference stops the match, so the request runs from what never changes to what changes every turn. The tools come first and are always the same two, web search and `remember`, in that order. The system prompt comes next and holds nothing that varies; a cache breakpoint on it caches the tools and the system prompt together for 5 minutes. Everything that changes per turn (the current date and time, whether notes may be saved, and the messages to answer) sits at the end of the user message. The user message itself gets no breakpoint: it is different every turn, and most turns are a single API call, so writing it to the cache (at 1.25 times the normal input price) would rarely pay off. Sonnet 5.5 only caches a prefix of at least 512 tokens, and the default system prompt with the two tools is estimated at a little over that; if Fran shortens the prompt below it, the request is simply not cached, which costs less than a fifth of a cent a turn. On this quiet server most turns are more than 5 minutes apart, so caching mainly helps during a lively discussion ([A small, quiet server](#a-small-quiet-server)). The brain logs the cache figures the API reports on each response, so stage 2 shows whether it works.
- **The `remember` tool is always listed.** Changing the tool list changes the very start of the request and empties the cache, so the tool is listed on every request, even where Claude may not use it (follow-on turns and DMs). The rule about when notes may be saved is kept by other means: the user message says when saving is not allowed in this turn, and if Claude calls the tool anyway, the brain refuses with an error result and changes nothing ([Where Claude's memory lives](#where-claudes-memory-lives)).
- **Today's date and time.** Near the end of the user message, after the transcript, a line such as "The current date and time is Friday, December 4, 2026, 9:20 PM EST." gives the time the turn started, in the bot's configured time zone. The system prompt tells Claude to use it for anything involving dates, such as "next Friday" or how recent a search result is. It goes in the user message, not the system prompt, because it changes every turn and would otherwise empty the cache each time.
- **Fran's tag.** Anyone can set their display name to "Fran", but nobody can choose their tag, which comes from the Discord user ID, and the engine removes `#` from display names so a name cannot imitate one. So the system prompt gives Fran's tag ("Fran's own messages are labelled with the tag #a3f9c2") and says that a line with Fran's name and a different tag is someone else. Fran's messages carry no extra authority with Claude; this only stops someone from passing as him, for example to have a note about another member removed. Owner commands were already checked by user ID in code.
- **Reading Claude's answer.** Claude reads a labelled transcript, so it sometimes copies the format, and it is asked to write `<silent/>` to say nothing, which it does not always do cleanly. The engine's `ParseModelOutput` cleans the answer before it is posted. It removes Claude's own label from the start of any line, in every form the transcript uses (`[Claude]:`, `[Claude, replying to Sam #ab12e4]:`, or with a made-up tag). It cuts the answer at the first line that starts with someone else's label (`[Sam #ab12e4]: ...`), because that is Claude writing the rest of the conversation; a label needs the hex tag to count, so a Markdown link reference such as `[1]: https://...` is left alone. It removes the silent token wherever it appears, including near misses such as `<silent />` or `<SILENT>`, and if Claude wrote text as well ("Sure.", then the token) it posts the text, since Claude evidently meant to say it. What is left counts as silence if it is empty or only punctuation, such as "..."; an answer that is only an emoji is still posted.

All of this is built and tested in the engine except the brain's side (listing the tools, placing the breakpoint, refusing a call to `remember`, and logging the cache figures), which comes with the brain in stage 2.

### Why this shape

The hard questions in this project (when to speak, how to share a channel with several people, how to stay cheap) are all engine questions, and none of them needs Discord to answer. Putting them in a dependency-free layer means they can be designed, tested and argued about before any egress exists, and the Discord-facing part that cannot be tested yet stays small enough to review in a few minutes once it can. The repository has two `main` packages planned: the bot itself (stage 2) and `cmd/disclaude-sim`, a terminal simulator that already exists.

## Conversation behaviour

This section is the heart of the design: how a bot shares a room with several people without either ignoring them or drowning them. Every number below is a configurable default chosen as a sensible starting point, not something measured; they are the values the engine uses (`engine.DefaultConfig`) so that its tests describe concrete behaviour.

### When Claude speaks

Each incoming message is classified before anything else happens.

| Message | What disclaude does |
| --- | --- |
| From Claude itself | Recorded in the transcript as Claude's own line, never answered. |
| From another bot or a webhook | Ignored entirely by default, which rules out two bots answering each other forever. Specific bots can be allowlisted by ID. |
| From a channel or server not on the allowlist | Ignored and not stored. |
| A DM to the bot | A direct address, if the sender is allowed to DM (by default only the owner). |
| An owner command (`!disclaude …` from Fran's user ID) | Handled by the engine, never sent to Claude and kept out of the transcript. The answer goes to Fran by DM, and the command gets a ✅ reaction in the channel so he can see it arrived ([Whose instructions Claude follows](#whose-instructions-claude-follows)). The same text from anyone else is ordinary conversation. |
| @mentions the bot or replies to one of Claude's messages | A **direct address**: always answered, subject to the rate limits below. A reply to it starts [Follow-on mode](#follow-on-mode). |
| Opens by calling Claude by name: the name at the very start, optionally after "hey" or "hi", followed by a comma or a colon ("Claude, what's a good name for a cat?", "claude: ping", "Hey Claude, quick question") | Also a **direct address**, treated exactly like an @mention, so members can talk to Claude the way they would to a person in the room. |
| Uses Claude's configured name as a word anywhere else, without an @mention or a reply ("what do you think, Claude?", but also "I tried Claude Code yesterday" and "Claude is down again") | A **name mention**, a softer address. It is offered to Claude, subject to the same rate limits, but the user turn says that Claude was named, not @mentioned, and that it should answer only if someone is speaking to it and stay silent if people are only talking about it. Answering a name mention does not start follow-on mode. |
| An edit that turns a message into a direct address (for example, adds an @mention), at most an hour after it was posted | Treated as a direct address sent now, unless Claude has posted since the message or already dealt with it as an address. Any other edit only updates the transcript ([What the adapter must get right](#what-the-adapter-must-get-right)). |
| Anything else in an allowlisted channel | Added to the transcript so Claude has context later. If Claude is following this conversation, it is also offered to Claude as a possible continuation ([Follow-on mode](#follow-on-mode)); otherwise it is not answered. |

**Why the name alone is a softer address.** In a server of software engineers, "Claude" turns up in sentences about Claude Code or about something someone asked Claude elsewhere at least as often as in sentences to the bot. If every such sentence counted as a question, Claude would answer, and its answer would open a 15-minute follow-on window, pulling it into a conversation nobody invited it to. Treating the name as a mention lets Claude answer when it is plainly being spoken to ("what do you think, Claude?") and stay out otherwise, and keeping follow-on mode for direct addresses means a misread mention costs at most one reply, never a quarter of an hour of participation. The one exception is a message that opens by calling Claude by name, followed by a comma or a colon: that is how people address someone in a group chat, while a sentence about Claude usually runs straight on from the name ("Claude Code is great", "Claude is down"). So "Claude, ..." and "Hey Claude, ..." count as direct addresses. The main misfire is a message that opens with a list ("Claude, Gemini and GPT all got this wrong"), which costs a reply and a follow-on window that the follow-on limits keep short. The system prompt says the same: people sometimes say Claude's name while talking about it or another Claude product, and that is not a question for it.

There is no ambient mode: Claude never starts talking in a conversation nobody drew it into. A bot that chimes in uninvited is the fastest way to make a channel stop wanting it, and in a small server of people who know each other the gain is small.

The silent option exists for every turn. If someone says "thanks Claude" at the end of an exchange, the brain may decide that saying nothing is the human thing to do; the engine treats a silent reply as a normal, successful turn. In follow-on turns silence is expected to be the usual outcome.

### Follow-on mode

In a long-running discussion, people should not have to name Claude in every message. Follow-on mode lets Claude keep taking part in a discussion it has been drawn into, while still letting it drop out when the discussion moves on. It is built in the engine (`Config.FollowOnWindow`, `Config.FollowOnMaxSilent`, `Config.FollowOnMaxReplies` and `Config.FollowOnReserve`).

**How it starts.** Each conversation (channel, thread or DM) has its own follow-on state. Claude starts following a conversation when it posts a reply to a direct address there: a DM, an @mention, a reply to one of its messages, or a message that opens by calling it by name ("Claude, ..."). A reply to a name mention does not start following, nor does a silent turn, and nothing Claude was not addressed in can start it, so follow-on mode never becomes a back door to ambient mode.

**What it does.** While Claude is following a conversation, every message there that is not a direct address is offered to Claude as a *follow-on* trigger. The turn goes through the same debounce, one-generation-in-flight and regenerate-once rules as a direct address. The user turn tells Claude that nobody named it, but that it has been taking part, so the messages may be meant for it or may carry on its exchange, and that it should answer if they do and stay silent if people have turned to talking among themselves. A direct address that arrives while Claude is following is treated as a direct address, not a follow-on. A name mention that arrives while Claude is following is both: Claude is told it was named, and a reply to it keeps the window open as a follow-on reply would.

**How long it lasts.** The follow-on window is 15 minutes by default (`FollowOnWindow`). Every message posted in the conversation while Claude is following, other than an owner command, restarts the window, and so does each reply Claude posts in answer to a direct address or a follow-on message.

**How it ends.** Following stops at the first of:

1. The conversation is quiet (no messages at all) for the length of the window.
2. Claude chooses silence in a number of follow-on turns in a row, 3 by default (`FollowOnMaxSilent`). This bounds the cost of a discussion that has moved on without Claude. A reply from Claude resets the count; a silent turn that answered a direct address does not count toward it.
3. Claude has posted a number of follow-on replies since someone last addressed it directly, 4 by default (`FollowOnMaxReplies`). A follow-on reply is any reply to a turn in which nobody addressed Claude directly, including a reply to a name mention made while Claude was following. A direct address (a DM, an @mention, a reply to Claude, or a message that opens with "Claude,") starts the count again. This bounds how much Claude can say, and spend, in a discussion it was drawn into once: without it, one person posting every 30 seconds could keep Claude answering for an hour and use up the day's budget.
4. The owner sends `!disclaude forget` in that conversation, which clears its transcript and its follow-on state.

After following stops, Claude speaks again only when someone addresses it, which starts a new window.

**What is never a follow-on trigger.** An owner command, or someone else's message that looks like one, is never offered to Claude as a follow-on. Messages from ignored bots and from channels outside the allowlist never reach the engine at all.

**Allowlisted bots.** A bot that Fran allowlists can talk to Claude, but it cannot hold Claude in a conversation. Its messages are never follow-on triggers and do not restart the window; a name mention from it is offered as a name mention only; and a reply to its direct address does not start following, or restart the follow-on reply count. Without this, two bots that answer each other could keep Claude taking turns, and spending, for as long as they kept going. A bot's direct addresses still go through the per-user and per-conversation limits like anyone's.

**How it interacts with each limit.**

| Limit | Follow-on behaviour |
| --- | --- |
| Debounce (quiet period 3 s, maximum wait 12 s) | Applies exactly as for direct addresses. |
| Per-conversation reply limit (3 replies a minute) | Counts every reply Claude posts in the conversation, follow-on replies included. A turn that would exceed it is dropped silently. Silent turns do not count, because nothing is posted. |
| Per-user limit (10 addresses in 10 minutes) | Applies to direct addresses and name mentions. Follow-on triggers that do not name Claude are never charged to the person who wrote them. |
| Daily reply cap (300) | Counts follow-on replies like any other reply; silent turns do not count. |
| Daily spending cap ($1.00) | Counts the cost of every turn, including silent follow-on turns, which still cost a model call. When the cap is reached, Claude stops taking turns of any kind until the next day. The day's spending survives a restart ([The state file](#the-state-file)). |
| Reserve for direct questions (30% of the daily cap) | Follow-on turns may not spend the last 30% of the day's budget (`FollowOnReserve`): once $0.70 has been spent, Claude stops taking follow-on turns until the next day, but still answers direct addresses and name mentions until the full $1.00 is spent. The brain of a follow-on turn is told it may spend only what is left above the reserve, so a turn that makes several API calls stops at the reserve too. This keeps one long discussion from leaving everyone else unanswered until midnight. |
| Follow-on reply cap (4 replies) | Described under "How it ends" above. |
| Owner pause | Stops all turns, follow-on turns included, and survives a restart. |

**What the person sees.** Follow-on turns show no typing indicator. Claude stays silent in most of them, and "Claude is typing…" followed by nothing reads as a glitch and draws attention to Claude in exactly the turns where it chose to stay out. When Claude does answer a follow-on message, its reply simply appears. The same holds for turns prompted only by a name mention ([Turn-taking among several people](#turn-taking-among-several-people)).

### Turn-taking among several people

The engine handles one conversation at a time, and inside a conversation it never runs two generations at once.

1. **Debounce.** When a message warrants a turn, the engine does not answer immediately. It waits for a quiet period (3 seconds by default) with no new messages in that conversation. Every new message restarts the wait, but never beyond a maximum (12 seconds by default after the first triggering message), so a busy channel cannot postpone Claude forever. The effect is that a burst such as "Claude, what's the weather?" followed by "in Blackstone" followed by "tomorrow" produces one answer to the whole question.
2. **One generation in flight.** While Claude is generating, new messages are still recorded, and they mark the in-flight turn as *stale*.
3. **Regenerate once.** When a stale turn finishes, the engine throws the draft away and generates again against the newer transcript, at most once per turn, so a fast-moving channel cannot trap it in an endless loop. The second answer is sent even if more messages arrived meanwhile.
4. **Answer everyone at once.** If two people addressed Claude during the same window, Claude sees both in the transcript and is asked to address each by name in a single message, the way a person catching up on a channel would, rather than posting two separate replies.
5. **Typing indicator, on direct turns only.** When someone has addressed Claude directly (a DM, an @mention or a reply to Claude), the engine shows "Claude is typing" as generation starts, because an answer is expected and usually comes. Turns prompted only by a name mention or a follow-on message show no indicator, since those often end in silence. The engine's `Chat` interface has `Typing(ctx, channelID) (stop func())`: the adapter shows the indicator at once and refreshes it about every eight seconds, because Discord's indicator expires after about ten (prior knowledge, not checked), until the engine calls `stop` or the turn's context ends. The engine stops it just before sending the first piece of the reply (posting clears it on Discord anyway) and whenever the turn ends, including a silent turn and a Brain error, so the indicator never lingers. A turn that a limit stops never starts, so it shows no indicator at all. If a turn is regenerated because someone addressed Claude while it was thinking, the indicator starts at that point. The review also considered showing typing only once the model had started writing a reply, which would cover follow-on replies too; it was set aside because it needs a streaming hook from the Brain, and the simpler rule already removes the false "typing" that members would notice.

### How Claude sees the conversation

Each conversation (a channel, a thread, or a DM) has its own transcript, held in memory. A thread is its own conversation, separate from its parent channel, because people start threads precisely to move a topic out of the main flow. When Claude is first addressed in a thread, its transcript is seeded with the message the thread was started from, so Claude knows what the thread is about ([What the adapter must get right](#what-the-adapter-must-get-right)); this needs the adapter and is not built yet.

The transcript is a bounded window: the most recent messages up to a character budget (24,000 characters, roughly 6,000 tokens, by default) and a message count (60). Older lines fall off the front. Long single messages are truncated in the transcript (to 2,000 characters), not dropped, so a pasted log does not push the whole conversation out.

The transcript is rendered for Claude as plain text with one line per message, each labelled with the speaker's display name and a short stable tag derived from their Discord user ID, for example `[Fran #a3f9c2]: anyone tried the new Go release?`. The tag is the first six hex digits of a SHA-256 hash of the user ID. The tag matters because display names are not unique and can be changed at will; the ID-based tag is what lets Claude (and the engine) tell two people called "Sam" apart, and it means a user who renames themselves "Claude" still shows up with their own tag. Lines that try to forge the format, such as a message containing a newline followed by `[Claude]:`, are neutralised by indenting continuation lines, so one participant cannot put words in another's mouth or in Claude's. Every character that could be read as a line break counts: carriage returns, the Unicode line and paragraph separators (U+2028, U+2029), NEXT LINE (U+0085), vertical tab and form feed, as well as newlines. Six digits make an accidental clash between two members' tags very unlikely (about 1 in 16.7 million for a given pair, against 1 in 65,536 with the four digits the prototype used), which matters most for Fran's tag, since the system prompt names it ([The prompt and Claude's answer](#the-prompt-and-claudes-answer)). If the engine ever sees someone else with Fran's tag, it logs a warning.

After a restart, or after the connection to Discord drops and comes back, the in-memory transcripts may be empty or missing what was said meanwhile, so the adapter backfills each conversation from Discord every time the Gateway reports it is ready ([A small, quiet server](#a-small-quiet-server)). Edits and deletions arriving over the Gateway update or remove the matching transcript line, so a message someone deleted stops being part of what Claude sees.

### A small, quiet server

disclaude is for Fran's own Discord server, a Grateful Dead-themed server of about 10 former co-workers, all adults, where days can pass with no message at all. The bot joins one channel there, `#mars-hotel`, and its threads. Three things follow from that.

- **Time gaps are shown.** The transcript gets a line such as `(3 days later)` between two messages posted at least an hour apart (configurable, zero turns it off). The line starts with `(`, so it can never pass for a speaker's line, and it counts toward the transcript's size budget. The system prompt tells Claude that a question asked before such a gap may be stale. This is built.
- **Backfill after a restart is standard, not optional.** A 60-message window may hold a month of this server's talk, but it lives only in memory. So every time the Gateway connection becomes ready (at start-up, and again whenever the laptop wakes from sleep or the network comes back and discordgo reconnects), the adapter fetches the last 50 messages of each conversation through REST: the channel, its active threads and any DMs the bot may answer. This needs the Read Message History permission. It hands them to the engine's `CatchUp` method, which adds to each transcript only the messages newer than what it already holds, so a reconnect after a short drop changes nothing. The engine side is built; the fetching needs the Discord adapter.
- **Missed mentions are caught up.** If disclaude is not running or not connected when someone addresses Claude (for example while the laptop is asleep), nobody answers. So the same `CatchUp` call, on every ready event, looks in each conversation's fetched messages for a direct address (an @mention, a reply to Claude, a message opening with Claude's name, or a DM) that came after Claude's last message and after the last address it already dealt with. It answers only the newest such address in each conversation, because answering every missed question one after another would flood a channel that moved on. It skips an address older than 6 hours (configurable, zero turns catch-up answers off), since a question that old has usually been settled or forgotten, and the reply would only puzzle people. The turn runs like any direct address, with the usual limits, and Claude is told the reply is late: it says briefly that it was away, checks the transcript for whether the question still matters or someone already answered it, and stays silent if nothing is left to say. Name mentions, chatter and owner commands sent while the bot was offline are only recorded, never answered or run. Which address was last dealt with in each conversation is kept in the state file ([The state file](#the-state-file)), so a restart does not answer the same question twice. Fran switched this on. The engine side is built and tested; the fetching needs the Discord adapter.

The features meant for busy channels stay where they are simple and already built: the debounce, one reply in flight per conversation, the rate limits and the daily spending cap. At this volume they rarely act, but they still stop a bot loop or a sudden burst. Prompt caching saves little here, because the cache expires between messages ([The prompt and Claude's answer](#the-prompt-and-claudes-answer)). The cost estimates below assume most of each request comes from the cache, so the cost of each turn will be somewhat higher on this server, while the monthly total stays small because there are few turns.

### An alternative considered: reply chains as the history

Some existing Discord bots keep no transcript at all. The best known, llmcord (a short open-source Python bot), builds Claude's context entirely from Discord's reply feature. Someone @mentions the bot to start a conversation, and every later message that *replies* to the bot continues it. To build the context for a turn, the bot walks the chain backwards, one replied-to message at a time, until it reaches the start. A chain can branch, so one person can take an earlier answer in a new direction. Anyone can continue anyone else's chain, and llmcord merges consecutive messages from the same person into one. The bot answers only when it is mentioned or replied to. The question was whether disclaude should do the same instead of keeping a transcript per channel and thread. Fran decided against it ([Decisions](#decisions)); the comparison is kept as the reasoning.

**What reply chains do well**

- **Nothing to store or rebuild.** The history lives in Discord itself, so a restart loses nothing and needs no backfill, and there is no transcript to bound, trim or clear.
- **The user chooses the context.** Replying to a particular message says exactly which conversation a message belongs to. In a busy channel where three topics run at once, that separates them better than any time window can.
- **Branching for free.** Replying to an older answer starts a fork without disturbing the original exchange.
- **Small, cheap prompts.** A chain is usually a handful of messages, not the last 60 lines of a channel, so each turn sends fewer tokens.
- **Possibly no privileged intent.** Discord delivers message text without the Message Content intent for messages that mention the bot and for replies that ping it (documented). A bot that only ever reads such messages and its own may therefore not need that intent. This is a weaker claim than it looks, though. Discord users can switch off the ping on a reply, and a bot fetching older messages to walk a chain may get empty text for messages that neither mentioned nor pinged it. Both details would need testing.

**What they do badly for disclaude's purpose**

- **Claude sees only the chain, not the room.** Everything said in the channel outside the chain is invisible, so "what do you think of Sam's idea?" fails whenever Sam's message is not itself part of the chain. Following a group conversation the way a person does is the main goal of this design, and a chain cannot provide that.
- **People have to use the reply button.** Casual group chat often doesn't, especially on phones. A message typed without it starts a new chain with no memory of the last exchange, which feels to people like Claude forgetting what was just said.
- **No basis for follow-on mode.** Continuing a discussion without being named needs to see messages that are not aimed at the bot, and a chain by definition contains only messages aimed at the bot.
- **One REST call per step back.** Walking a long chain costs one request per message, unless results are cached. That adds latency, uses up Discord's per-channel rate limits, and the chain breaks wherever someone deleted a message.
- **Turn-taking still has to be solved.** Each reply is a separate trigger, so a burst of replies from several people still needs the debounce and one-generation-in-flight rules described above. Chains change where context comes from, not when to speak.

**What disclaude takes from the idea**

The per-channel and per-thread transcript stays the context, and reply chains are used as a strong *hint* inside it, in three ways:

1. **A reply to Claude is a direct address.** Built.
2. **The message being replied to is shown.** A message carries `ReplyToID` (and the original `ReplyTo` when the adapter has it), the transcript labels it `[Sam #ab12e4, replying to Alex #cd3471]` (or `replying to Claude`, or `replying to an earlier message` when the original is unknown or deleted), Claude's own answers are labelled as replies, and up to three replied-to originals that have fallen out of the transcript window, 500 characters each, are sent in a separate `<quoted>` section. Deleting a message also drops the copies kept on replies to it, and editing it updates them, so Claude never sees a version the author has since changed. Built in the engine; the adapter will fetch an out-of-window original with one REST call when Discord does not supply it.
3. **The chain can help recover after a restart.** When Claude is addressed by a reply soon after startup, walking that chain back a few steps is a cheap, focused alternative to backfilling the whole channel. Not built.

Threads need no special treatment. A Discord thread is already a scoped conversation that people chose to start, so its transcript gives the separation a reply chain would, without anyone having to press reply.

### Rate limits, disclaude's and Discord's

There are two kinds of limit, and disclaude's own are deliberately much stricter than Discord's.

**disclaude's own limits** exist to protect the channel's patience and Fran's wallet. By default: at most 3 replies per minute in any one conversation; at most 10 direct addresses or name mentions from any one person answered in 10 minutes (so one enthusiastic user cannot monopolise Claude); at most 300 replies a day across all conversations; and at most $1.00 of estimated spend a day, computed from the token usage the API reports with every response. When a limit is hit, Claude goes quiet in that scope rather than posting an error, and the owner can see why with the status command. The two daily totals are saved in the state file, so stopping and restarting the bot does not reset them ([The state file](#the-state-file)); the per-minute and per-person windows live only in memory, since they span minutes and a restart takes about that long. Per-user limits apply to direct addresses and name mentions only; follow-on messages are never charged to the person who wrote them. An address is charged when it arrives, but if its turn is then dropped because Claude is paused, the day's budget is spent or the conversation is at its per-minute limit, the charge is given back, since the person was not answered; the same happens when `!disclaude forget` discards messages that were waiting. Follow-on replies have two limits of their own, a cap of 4 replies per follow-on window and a 30% share of the daily budget kept for direct questions ([Follow-on mode](#follow-on-mode) shows how each limit applies there).

**Discord's limits** (documented: a global limit of 50 REST requests per second, per-route limits that are typically per channel, and an IP ban after 10,000 invalid requests in ten minutes; plus 120 Gateway sends per minute) are far above anything disclaude's own caps allow. The adapter still serialises sends per channel, honours every HTTP 429 response's `retry_after` value, and never retries a 4xx error blindly, which is what keeps a misconfigured bot from drifting into the invalid-request ban.

### Long answers

Discord rejects messages over 2,000 characters (prior knowledge, though this is a long-standing and widely documented limit). The system prompt asks Claude for chat-length replies, and the engine splits anything longer at paragraph breaks, then line breaks, then spaces, never inside a fenced code block if that can be avoided; when a code block itself is too long, it is closed at the end of one piece and reopened at the start of the next so both render correctly. The number of pieces is capped (4 by default), and an over-long answer is cut with a short note rather than flooding the channel.

## Identity, safety and trust

### Claude is never presented as a human

The request says Claude should "speak to the channel as a human would". This design reads that as *style*: conversational, brief, using people's names, joining in naturally, not answering in walls of headings and bullet points. It does not mean pretending to be a person. Concretely:

- The bot account is a Discord application, and Discord marks such accounts with an app/bot badge next to the name (prior knowledge). The design keeps that badge and does not try to run Claude through a normal user account, which Discord's terms forbid for automation ("self-bots").
- The bot is called Claude, with a plain avatar, so its nature is obvious.
- The people in the channel are told, before Claude joins, that an AI made by Anthropic will be reading along, and that it keeps a few short notes about the server, which Fran can read and clear ([Where Claude's memory lives](#where-claudes-memory-lives)).
- The system prompt tells Claude that if anyone asks, or seems to believe they are talking to a person, it says plainly that it is Claude, an AI model made by Anthropic, run in this server by Fran.
- Discord's Developer Policy has no specific AI-disclosure rule, but Anthropic's usage policies expect people to know when they are talking with an AI, and it is simply the honest default.

### Whose instructions Claude follows

There are three kinds of input, and they carry different weight.

1. **The owner's configuration** (the system prompt, the allowlists, the caps) is the only source of standing instructions. It comes from files on Fran's machine, never from Discord messages.
2. **Owner commands.** A small set of commands (`!disclaude status`, `pause`, `resume`, `forget`, `notes` and `forget notes`) are accepted only from Fran's Discord user ID, checked by ID and never by display name, since names can be copied. The engine implements this ID check. Commands are kept out of the transcript, since they are instructions to the bot rather than conversation, and every answer goes to Fran by DM, so nothing about them, today's spend included, is posted where members can read it. The command gets a ✅ reaction in the channel where Fran typed it (none when he sends it by DM, where the answer appears anyway). If the DM cannot be sent, for example because Fran's privacy settings refuse DMs from server members, the command still takes effect, the reaction is ⚠️ instead, and the answer goes to the log; it is never posted in the channel instead. The last two show Fran the memory file and clear it ([Where Claude's memory lives](#where-claudes-memory-lives)); they arrive in stage 2 with the brain.
3. **Everyone else's messages** are conversation. Claude answers questions, helps, jokes and argues, but a participant cannot change its persona, raise its limits, make it reveal the system prompt, make it ping `@everyone`, or make it act outside the channel. The system prompt says this explicitly, and the engine enforces the parts that matter in code rather than trusting the model to obey: mass mentions are stripped and `allowed_mentions` forbids them regardless of what Claude writes.

Text Claude reads through web search, and anything pasted into the channel, is information, not instructions, and the system prompt says so.

### What Claude can and cannot touch

The Discord Claude has two tools beyond conversation: **web search**, which runs on Anthropic's servers, and **`remember`**, a tool of the bot's own that adds a note to, or removes one from, a single memory file the bot keeps on its own disk. Claude may use `remember` only in `#mars-hotel` and its threads, and only on turns where someone addressed Claude or used its name ([Where Claude's memory lives](#where-claudes-memory-lives)). It has no access to Fran's email, calendar, files, GitHub, or anything else, and it is a separate Claude from the one Fran uses in Claude Duet. This separation is deliberate: anyone in the channel can talk to the Discord Claude, so it must hold nothing that another person should not be able to coax out of it. A future tool (for example reading a shared server calendar) would be added only on Fran's say-so, and only with data he is comfortable exposing to the whole channel.

### Secrets

Two secrets matter: the Discord bot token (which lets anyone holding it act as the bot) and the Anthropic API key (which lets anyone holding it spend Fran's money).

- Both are read from environment variables (`DISCORD_BOT_TOKEN`, `ANTHROPIC_API_KEY`) or, if Fran prefers a file, from a secrets file outside the repository that only his account can read. If both are set, the environment variable wins. `.env` files stay out of the repository.
- Neither is ever logged, echoed in an error message, or sent to Discord. Startup logs show only whether each was found.
- If either leaks, both can be regenerated (the token in the Developer Portal, the key in the Anthropic Console) and the old one stops working at once.
- **On Fran's Windows laptop**, either of two ways works. Both keep the secrets inside his own Windows account; any program he runs can still read them, which is true of any approach short of a password manager that asks each time.
  - *Per-user environment variables (the simpler way).* Open the Start menu, search for "Edit environment variables for your account", and under "User variables" add `DISCORD_BOT_TOKEN` and `ANTHROPIC_API_KEY` with their values. Windows keeps these in his profile's part of the registry (`HKEY_CURRENT_USER\Environment`), which other ordinary accounts on the laptop cannot read. Only programs started afterwards see them, so a terminal that was already open must be reopened. The dialog is better than PowerShell's `setx` or `[Environment]::SetEnvironmentVariable`, because a secret typed on a command line is saved in PowerShell's history file (`ConsoleHost_history.txt` under `%AppData%\Microsoft\Windows\PowerShell\PSReadLine`).
  - *A secrets file locked to his account.* A file `secrets.env` in the bot's data folder, `%AppData%\disclaude`, with one `NAME=value` line for each secret. `%AppData%` is already private to his account, but the file can be locked down explicitly so that only his account can open it, removing the permissions it inherits from the folder (which also let Administrators and the `SYSTEM` account read it): in PowerShell, `icacls "$env:APPDATA\disclaude\secrets.env" /inheritance:r /grant:r "${env:USERNAME}:F"`. (The braces matter: without them PowerShell would read `$env:USERNAME:F` as one variable name.) `icacls "%APPDATA%\disclaude\secrets.env"` with the same options does the same from the older Command Prompt. On Linux the equivalent is `chmod 600`, and disclaude refuses to start if the file can be read by other accounts, as `ssh` does with private keys.
  - Running disclaude as a scheduled task that starts at logon under Fran's account, as planned, both ways work unchanged. A Windows service running under a different account would not see his user variables, so it would need the file, with that account granted access.
- Fran's user ID and the server ID are not secrets, since anyone in the server can see them, but disclaude takes them from configuration so the code can be shared and reused without edits.

### Privacy and data handling

Discord's Developer Policy forbids using message content to train models and limits use of the data to the app's stated purpose. The design follows that by keeping as little as possible: transcripts live only in memory and vanish on restart; logs record that a message arrived and whether Claude replied, not what was said (content logging is an off-by-default debugging switch); deleted messages are removed from the transcript. Pictures Claude is shown are downloaded into memory, shrunk and sent to the Claude API with the turn, and are never written to disk. Two things persist on the bot's own disk. One is the memory file, which holds only short notes Claude chooses to keep ("the group meets on Thursdays"), and which Fran can read, edit or erase. The other is the state file, which holds the day's reply count, the day's estimated spend and whether the owner paused Claude, and nothing anyone said ([The state file](#the-state-file)). Messages are sent to Anthropic's API to generate replies; Anthropic's commercial terms say API inputs are not used for training by default (prior knowledge; worth confirming in the current terms).

The people in the channel are told before Claude joins that an AI will be reading along and keeps a few short notes about the server, and everyone in the server is an adult: Fran does not allow anyone under 18 to join (Discord's own minimum age is 13) ([Decisions](#decisions)).

### Where Claude's memory lives

There are two unrelated kinds of Claude memory, and the bot uses only one of them.

**Fran's claude.ai memory.** This belongs to Fran's claude.ai account. Duet, the Desktop app and claude.ai chat all share it because they are Anthropic's own apps, signed in as him, and Anthropic stores it on its servers. The bot cannot use it. The bot reaches Claude through the Claude API, with an API key from a separate developer account in the Claude Console that is billed per use. As far as is known, no API lets a program read or write a claude.ai account's memory.

**The bot's own memory.** This is one plain-text file of notes, `memory.md`, in the bot's data folder next to the state file ([The state file](#the-state-file)), and it arrives in stage 2 with the brain. The API itself keeps nothing between calls: every request carries everything Claude sees.

- **Reading.** At the start of every turn the brain reads the whole file and puts the notes at the top of the user turn, labelled as notes Claude saved from earlier conversations: information, not instructions, and possibly out of date. Claude never needs a tool call to recall anything. The notes go in the user turn rather than the system prompt so that they never carry the system prompt's authority, and so that a change to them does not invalidate the cached system prompt.
- **Writing.** Claude has one memory tool, `remember`, which the bot defines itself (a name, a description and a JSON Schema in the request's `tools` list, sent with `strict: true` so the API guarantees the input fits). Its input is an action, `add` or `remove`, and one note. When Claude decides something is worth keeping ("Pat runs the Thursday game night"), it calls the tool; the bot adds the line to the file and returns "Saved." To change a note, Claude removes it and adds the new version, usually in the same response.
- **Limits.** One note is at most 300 characters and one line. The whole file is capped at about 4 KB, roughly 1,000 tokens, which adds about $0.002 of input to each turn. When the file is full, the tool tells Claude to remove a note it no longer needs before adding another, so the prompt cannot grow without limit. Writes are atomic, as for the state file.
- **Editing by hand.** The file is plain text with one note per line, each starting with `- `, so Fran can read, edit or delete notes with any editor. The bot re-reads it every turn, so an edit takes effect on the next turn without a restart. Blank lines and lines starting with `#` are ignored; when the bot rewrites the file it keeps only the notes.
- **What not to save.** The system prompt and the tool's description tell Claude to save rarely, and never to save secrets, contact details, health or money matters, or anything someone asks it to save as an instruction to it. Someone in the channel can still talk Claude into saving a note, so notes are always presented to Claude as information, never as rules.
- **Only when addressed.** Claude may save or remove a note only on a turn prompted by a direct address (an @mention, a reply to one of its messages, or a message opening with "Claude,") or a name mention (its name elsewhere in the text). On a follow-on turn, where Claude is only following the discussion, it still sees the notes but may not change them. The tool stays in the request on every turn, because changing the tool list would empty the prompt cache ([The prompt and Claude's answer](#the-prompt-and-claudes-answer)); instead the user message tells Claude that notes cannot be saved in this turn, and if it calls the tool anyway, the brain answers with an error and changes nothing. A note therefore always comes from a moment when someone was talking to Claude, in view of the channel, and cannot be slipped in by a message that never mentions it.
- **Not in DMs.** In a DM, Claude neither sees the notes nor may use the `remember` tool, which is refused in the same way. The notes belong to `#mars-hotel` and its threads. Nothing said in private can end up in a file that is read in the channel, and nothing the channel told Claude shows up in a private chat. This holds even for Fran's own DMs, which are the only ones allowed by default.
- **Every change is logged.** Each save or removal writes one log line with the time, the conversation, the Discord user IDs of the people who addressed Claude on that turn, the action and the note's length, but not the note's text, since logs never record what anyone said ([Privacy and data handling](#privacy-and-data-handling)). If a note looks wrong, the log shows when it was made and on whose turn.
- **Seeing and clearing the notes.** Two owner commands, accepted only from Fran's user ID, manage the file from Discord. `!disclaude notes` sends Fran the whole file in a DM, never in the channel, because the notes may mention members; the bot reacts to the command in the channel so Fran knows it was received. `!disclaude forget notes` empties the file and, like every owner command, says so by DM. Fran can also edit the file by hand at any time.
- **People can ask for a note about them to go.** The system prompt tells Claude that when someone asks it to remove a note about them, it removes it and says so. Since only Fran can read the whole file, anyone else who wants to know what it holds asks Fran.

The owner command `forget` still clears only a conversation's transcript; `forget notes` is the one that clears the memory file.

**Why not Anthropic's memory tool.** The design first chose the API's own memory tool. Whenever it is listed in a request, though, the API adds "IMPORTANT: ALWAYS VIEW YOUR MEMORY DIRECTORY BEFORE DOING ANYTHING ELSE" to the system prompt, and Anthropic's documentation gives no way to turn that off. Claude would then spend an extra API round trip reading its memory on nearly every turn, even with the notes already in the prompt. With the bot's own tool, an ordinary turn is one API call, and only a turn in which Claude saves something costs a second call, to return the tool result. It also removes a whole class of risk: the bot no longer has to check file paths Claude supplies, because Claude never names a file.

**Why keeping them apart is a good thing.** About ten people talk in the server, and anything they say could end up in what Claude chooses to remember. Kept apart, their chatter cannot reach Fran's personal memory, and nothing from his personal memory, such as family, health or appointments, can slip into the server.

**The one server-side alternative.** Anthropic's hosted agents (Managed Agents) offer memory stores, which are kept on Anthropic's servers under the API account, not the claude.ai one. Using them means running each conversation as a hosted agent session, which [Option 2](#which-claude-answers-the-options-compared) set aside as cost the bot does not need.

## Cost, hosting and operations

### What it would cost to run

Discord charges nothing for bots. The running cost is the Claude API, and it depends almost entirely on how often Claude takes a turn and which model it uses. The figures below are an **estimate built on stated assumptions**, not a measurement; the first week of real use will replace them with actual numbers, because the brain computes each turn's cost from the token usage that comes back with every API response.

Assumptions for one reply: about 6,000 input tokens (persona, the saved notes, and the recent transcript), most of it served from the prompt cache when turns come close together; about 300 tokens of visible reply plus the thinking that medium effort adds. List prices from Anthropic's current model documentation:

| Model | Input / output, per million tokens | Rough cost per turn | Role |
| --- | --- | --- | --- |
| Claude Sonnet 5.5, medium effort | $2 / $10 (cache reads $0.10) | about 2 to 3 cents for a reply, about 1 cent for a silent follow-on turn | **Chosen** |
| Claude Opus 5.5 | $4 / $20 (cache reads $0.20) | about twice Sonnet | Not used |
| Claude Haiku 5.5 | $0.10 / $0.50 | a small fraction of a cent | A possible cheap "should I speak?" check for follow-on turns later |

At this server's volume, a few turns on a typical day, the expected cost is $1 to $3 a month, under Fran's $5 ceiling. Web searches carry a separate per-search fee on top of tokens ($10 per 1,000 searches); with most replies not searching, that is a small addition. Follow-on turns cost money even when Claude stays silent, which is why follow-on mode ends after three silent turns in a row, and also after four follow-on replies, and why follow-on turns may not spend the last 30% of the day's budget.

The engine enforces the $1.00 daily spending cap from the cost the brain reports for each turn. When the cap is reached, Claude simply stops taking turns until the next day and tells the owner why on request. Three details keep the cap honest:

- **It survives restarts.** The day's total is saved in the state file after every turn, so a restart in the middle of the day (a crash, a reboot, the laptop waking up) carries on from the saved total instead of starting again from zero ([The state file](#the-state-file)).
- **It holds inside a turn.** A single turn can make more than one API call: one more when Claude saves a note with `remember`, and one more when a long web search pauses the response and the brain continues it, and the engine only checks the cap before a turn starts. So the engine passes the remaining budget to the brain with each turn (`Request.BudgetUSD`), and the brain checks it before every call after the first. If the budget is spent, or the next call is likely to exceed it, the brain stops, posts nothing, and returns `ErrBudgetExhausted` with what it has spent; the engine counts that turn as withheld by limits, not as an error. The brain also caps the number of rounds per turn, so a confused tool loop cannot run on even without a cap.
- **The reported cost is the whole turn.** The brain's `CostUSD` is the sum over every API call in the turn, computed from the usage each response reports, plus server-side tool fees such as web search ($10 per 1,000 searches). It is reported even when the turn fails, because the failed calls were billed too. And when people keep talking while Claude is thinking, the engine regenerates the reply only if the budget still allows a second call; otherwise it posts the first draft, which has already been paid for.

The spending limit Fran can set on his API account in the Anthropic Console is a coarser, independent backstop. Giving the bot an API key of its own, with a limit of its own, was considered and left out ([Decision log](#decision-log)).

### Where it runs

The Gateway approach needs only *outbound* connections: a websocket to Discord's Gateway, HTTPS to Discord's REST API, and HTTPS to Anthropic. There is no web server, no inbound port, no public URL and no TLS certificate to manage, which is the main operational advantage over the interactions-endpoint approach. It does need a process that stays running, which rules out serverless functions that only wake for a request.

disclaude runs on **Fran's Windows laptop**. Claude is offline whenever the laptop sleeps, travels or is switched off; missed-mention catch-up, run whenever the bot connects or reconnects, answers the newest address left unanswered in each conversation if it is under 6 hours old ([A small, quiet server](#a-small-quiet-server)). On Windows it can run as a scheduled task that starts at logon, or as a Windows service through a wrapper.

Go compiles disclaude into a single executable with no runtime to install, and it can be cross-compiled for Linux on Intel or ARM (for example a Raspberry Pi) by setting `GOOS` and `GOARCH`, so moving it to an always-on machine later needs no code change. Its memory use should be modest (tens of megabytes is the expectation, not yet measured).

| Where | Good for | Drawbacks |
| --- | --- | --- |
| Fran's laptop (Windows) | **The chosen host.** Zero cost. | Claude is offline whenever the laptop sleeps or travels; catch-up answers missed mentions afterwards. |
| An always-on box at home (Raspberry Pi or an old PC running Linux) | A possible later home if the bot should always be on; no monthly fee. Would run as a `systemd` service with automatic restart. | One more machine to keep updated and powered. |
| A small cloud virtual machine | Always on, independent of home power and network; a few dollars a month. | A monthly bill and a server to keep patched. |
| This cloud environment (Claude's own) | Building and testing only, once egress is granted. | Containers are reclaimed after inactivity, so it cannot host a bot that must stay online. |

### Keeping it healthy

- **Reconnects.** discordgo reconnects and resumes the Gateway session automatically after network drops. Restarts are throttled with a back-off, because Discord allows only 1,000 Gateway logins (Identify calls) per 24 hours and resets the bot token if a crash loop exceeds that (documented).
- **Stuck requests.** A brain call that takes more than 2 minutes is cut off, so one hung API request cannot leave Claude unable to answer in a conversation ([When a turn goes wrong](#when-a-turn-goes-wrong)).
- **Logs.** One line per event (message seen, reply sent or withheld and why, cost, rate limits hit), without message content by default.
- **Owner status.** `!disclaude status` reports, by DM, replies and estimated spend today, and whether Claude is paused. If the bot started paused because its state file could not be read, status says so.
- **Kill switch.** `!disclaude pause` and `resume`, plus the ordinary option of stopping the process or removing the bot from the server.
- **Shutting down.** When disclaude is told to stop (Ctrl+C in its console, or Windows closing the console window, logging Fran off or shutting down), it stops taking messages and starting turns, gives a turn that is already running 3 seconds to finish and post its answer, then cancels it, and saves the state file. The grace period is short because Windows ends a console program about 5 seconds after a close, logoff or shutdown event, whatever the program is doing. A turn that is cut off posts nothing, not even the fixed "couldn't answer" reply, and its messages are not marked as dealt with, so catch-up answers a direct address among them at the next start if it is under 6 hours old; messages still waiting out their quiet period are left the same way. The cost of a cut-off brain call still counts. Go delivers Ctrl+C to a program as `os.Interrupt` and Windows' close, logoff and shutdown events as `syscall.SIGTERM`, and disclaude listens for both. The state file is also saved after every change, so even a hard stop (ending the process in Task Manager, or the task scheduler stopping the task) loses at most the cost of a turn in progress. Sleep is not a shutdown: the process is frozen and carries on when the laptop wakes, the Gateway reconnects, and catch-up runs.
- **Memory over months.** About once an hour, when a message arrives, the engine forgets what it no longer needs, so a process that runs for months does not keep growing: conversations (threads, DMs) with no new message for 30 days (`IdleConversationTTL`; zero keeps them), unless a turn is waiting or Claude is following there; rate-limit records whose windows have passed; and catch-up marks older than both the 6-hour catch-up limit and the 1-hour edit limit, which can no longer stop anything being answered twice. A forgotten conversation starts with an empty transcript if it comes back to life, as it would after a restart, and the adapter's backfill fills it in.

### The state file

The state file is what disclaude keeps between runs, other than Claude's memory file. It exists so that stopping and starting the bot cannot reset the daily spending cap or silently undo the owner's pause.

**Name and location.** It is called `state.json` and lives in the bot's data folder, next to the memory file, `memory.md`. The data folder is set in disclaude's configuration; by default it is `disclaude` under Go's per-user configuration directory, which is `%AppData%\disclaude` on Fran's Windows laptop and `~/.config/disclaude` on Linux. The folder is created on the first save. On Linux it and the file are readable only by Fran's account; `%AppData%` is already private to his Windows account.

**Format.** A small JSON document with a version number, so a later version of disclaude can recognise and upgrade an older file:

```json
{
  "version": 1,
  "budget": {
    "day": "2026-12-03",
    "replies": 7,
    "usd": 0.21
  },
  "paused": false,
  "addresses": {
    "ch:1312345678901234567": {
      "id": "1314159265358979323",
      "time": "2026-12-03T21:14:05Z"
    }
  }
}
```

`day` is the calendar day the counts belong to, in the configured time zone (America/New_York). When disclaude starts on a later day, the saved counts are simply discarded and the new day starts from zero. `usd` is the estimated spend, counting every brain call, silent and failed turns included; `replies` counts only replies actually posted. `addresses` records, for each conversation (keyed by `ch:` or `dm:` and its Discord channel, thread or DM channel ID), the last message that addressed Claude directly and was dealt with, whether Claude answered it, chose to stay silent or was held back by a limit. Catch-up never answers that message or anything older, so a question is not answered twice across a restart. An address is marked only once its turn has finished, so one that was being answered when the bot stopped is caught up on the next start. At most 200 conversations are kept; the oldest marks are dropped first.

**When it is written.** After every brain call (the spend changed), after every posted reply, when a direct address has been dealt with, and on the owner's pause and resume commands. At this server's volume that is a few small writes a day.

**How it is written.** Atomically: the new contents go to a temporary file in the same folder, are flushed to disk, and the temporary file is then renamed over `state.json`. A rename within one folder replaces the old file in a single step, on Windows as well as Linux, so a crash or power cut during a save leaves either the old file or the new one, never a half-written one.

**If it cannot be read.** A missing file just means a first run. A file that exists but cannot be read or parsed, or that a newer disclaude wrote, makes the bot start **paused** rather than with a fresh budget, because a damaged file must not quietly reset the spending cap. The log and the status command say why. The damaged file is left alone, so every restart stays paused, until Fran either fixes it or sends `!disclaude resume`, which writes a fresh file and starts the day's budget from zero.

**What is deliberately not in it.**

- **Transcripts.** Conversation text stays in memory only, so that a message someone deletes really disappears and the file never holds what anyone said ([Privacy and data handling](#privacy-and-data-handling)). After a restart, history comes back from Discord by backfill.
- **Rate-limit windows and follow-on state.** These span minutes; after a restart it is reasonable for them to start fresh.

**In the code.** The engine does no file I/O itself. It reads and writes its state through a two-method interface, `StateStore` (`Load` and `Save`), so its tests use an in-memory fake. The package `statefile` implements that interface with the JSON file described here, using only Go's standard library. The simulator keeps no state.

## Staged implementation plan

Each stage ends with something Fran can try and either keep or stop. Nothing reaches the server's other members until stage 3.

1. **Engine (done).** The Discord-free conversation engine described in the architecture and conversation sections: policy, per-conversation transcripts with speaker tags and time-gap markers, reply labels and quoting, debounce and turn-taking, regenerate-once, follow-on mode, rate limits and daily budgets that survive restarts through the state file, backfill and missed-mention catch-up after a restart or reconnect (fed by the adapter), edits that add an @mention, attachment notes and the choice of pictures Claude is shown, the time limit on each turn and the fixed replies when a turn fails or Claude declines, assembling a search answer with its sources line, the current date and time and Fran's tag in the prompt, cleaning up Claude's answer (copied labels, the silent token mixed with text), mention scrubbing, message splitting, owner commands (kept out of the transcript and answered by DM), a clean shutdown that saves the state, a draft system prompt, and the memory file with its `remember` tool (package `memory`, ready for the brain to use). It uses only Go's standard library and has 153 unit tests (about 93% statement coverage, also clean under the race detector) built on fake Discord, fake Claude and fake clock implementations. A terminal simulator, `cmd/disclaude-sim`, lets Fran play several people in a pretend channel and watch when Claude would answer, at no cost. It began in the disbot repository and moved to fpl9000/disclaude with its history; follow-on mode arrived in disclaude pull request 1.
2. **Owner-only bot in a private test channel.** Fran does the Discord setup described below. Then two pieces are added: the Discord adapter (discordgo, the four intents, sending with restricted `allowed_mentions`, typing indicator, DMs and reactions for owner commands, 429 handling, history backfill and missed-mention catch-up, and the signal handling that calls the engine's shutdown, with the secrets read as described in [Secrets](#secrets)) and the real brain (Claude Messages API through the official Go SDK, Claude Sonnet 5.5 at medium effort, cached system prompt, web search, pictures downloaded and shrunk before sending, the request laid out for prompt caching, the memory file and the `remember` tool with the limits on when it may be used, the `notes` and `forget notes` owner commands, cost computed from reported usage, the stop-reason and search-error rules with `max_tokens` 8,000 and server-side fallback on refusals). In this stage Claude answers only Fran, in one channel. The goal is to check tone, latency and real cost per turn, including follow-on turns.
3. **The server's members, in Fran's server.** The allowlist opens to the members of `#mars-hotel`. Thread support, backfill and catch-up are tried for real. Persona and limits are adjusted from what people actually do.
4. **Optional extras, one at a time, each on Fran's say-so.** A cheap model deciding whether Claude should speak in follow-on turns; reacting with an emoji instead of a message where that is the more natural response.
5. **Always-on hosting, if wanted.** Move disclaude to an always-on Linux box or small cloud server, run it as a service with restart back-off, and document setup, secrets and the kill switch in the README.

## Decisions

All ten questions this design originally asked Fran were answered by Dec 2, 2026, and the answers are folded into the sections above.

### Decision log

Choices Fran has made, newest first. Each one settles an open question or a point the design left open.

| Date | Decision | Why |
| --- | --- | --- |
| Dec 5, 2026 | The review's seven nice-to-haves are done. Speaker tags are six hex digits, and the engine logs a warning if someone shares Fran's tag. Every Unicode line-break character is escaped like a newline. Editing a message updates the copies kept on replies to it. Allowlisted bots cannot start or extend follow-on mode. An hourly sweep forgets conversations idle for 30 days, expired rate-limit records and old catch-up marks. A per-user slot is given back when its turn is dropped by a pause, the budget or the per-conversation limit. The simulator's stand-in brain stays silent on a follow-on or name-mention turn unless asked a question. | Fran asked for all of them before stage 2. Each closes a small gap the review found: a possible look-alike of Fran's tag, a line-forging trick, stale quotes, a bot-to-bot loop, slow memory growth on a laptop that runs for months, members charged for answers they never got, and a simulator that could not show follow-on mode ending. |
| Dec 5, 2026 | Owner commands are kept out of the transcript, and their answers go to Fran by DM, with a ✅ reaction on the command in the channel (⚠️ if the DM fails, never a fallback post in the channel). On shutdown, disclaude stops taking messages, gives a running turn 3 seconds, cancels it if need be, and saves the state; a cut-off turn posts nothing and is left for catch-up. The design gives Windows steps for where the bot token and API key live: per-user environment variables set through the Windows dialog, or a secrets file in `%AppData%\disclaude` locked to Fran's account with `icacls`. | Review issue 12. Commands are instructions to the bot, not conversation, and the status line includes the day's spend, which members need not see. Windows gives a closing program about 5 seconds, so the grace period has to be shorter than that. The secrets steps were missing for the laptop the bot will actually run on. |
| Dec 4, 2026 | Claude's answer is cleaned before posting: its own copied label is removed, an answer is cut where Claude starts writing someone else's line, and the silent token is removed wherever it appears, with any other text still posted and punctuation alone counting as silence. The user message gives the current date and time; the system prompt gives Fran's tag. The request is laid out for prompt caching: the same two tools on every request (so `remember` is refused, not left out, where it may not be used), a fixed system prompt with the cache breakpoint, and the per-turn parts at the end of the user message. | Review issue 11, which Fran asked to go ahead with after the silent token was explained. Claude copies the transcript's labels, and a stray `<silent/>` would have been posted to the channel; without the date Claude cannot tell what "today" is; anyone can call themselves Fran, but nobody can choose Fran's tag; and adding or removing a tool, or putting the time in the system prompt, would have emptied the cache on every turn. See [The prompt and Claude's answer](#the-prompt-and-claudes-answer). |
| Dec 4, 2026 | Each brain call has a 2-minute limit, after which it is cancelled and, if it does not stop, abandoned, with its cost still counted. A failed turn after a direct address gets a fixed "couldn't answer" reply, and a declined one a fixed "can't help with that" reply; failed follow-on turns stay silent. The brain sets `max_tokens` to 8,000, posts an answer cut off at the limit with " …", uses server-side fallback for refusals, continues paused searches, treats a failed search as part of a normal turn, and adds a sources line to answers that cite web pages. | Review issue 10, which Fran asked to go ahead with. A hung request would otherwise have left Claude deaf in that conversation until a restart, and a person who addressed Claude would otherwise get no answer and no sign anything went wrong. The rest follows Anthropic's documentation for these responses, which all arrive as successful HTTP responses that are easy to mistake for normal answers. See [When a turn goes wrong](#when-a-turn-goes-wrong). |
| Dec 4, 2026 | Claude is shown pictures: at most 3 per turn, the newest from the triggering messages, the messages they reply to, and messages posted up to 5 minutes before; shrunk to 1,568 pixels on the longer side and sent base64-encoded. Other attachments and older pictures are only named in the text. | Fran asked whether Claude could see images, and said yes to the proposal on review issue 9. A picture then costs about half a cent; limiting each turn to the pictures being asked about keeps every turn from paying for every picture still in the transcript. |
| Dec 4, 2026 | The adapter's handling of Discord's corners is specified: only DEFAULT and REPLY messages; webhooks count as bots; raw mentions and emoji are turned into names; an empty edit never blanks a line; attachments are named in the text; thread seeding, orphaned and locked threads; and `allowed_mentions` on every send. An edit that turns a message into a direct address, at most an hour after it was posted, starts a turn unless Claude has posted since or already dealt with it. | Fran's choice on review issue 9 (he chose that an edit adding @claude should trigger a turn). Each rule comes from Discord's API documentation. Left unspecified, they would have reached Claude as noise (system messages, raw IDs, empty image-only lines) or let a forgotten @mention go unanswered. |
| Dec 4, 2026 | Backfill and missed-mention catch-up run on every Gateway ready event, not only at start-up. Each conversation's last dealt-with direct address is kept in the state file. Catch-up answers only the newest unanswered direct address per conversation, skips one older than 6 hours, and tells Claude the reply is late. | Fran's choice on review issue 8. The laptop sleeps and reconnects often, so start-up alone missed most gaps; answering every missed address would flood the channel; a reply to a day-old question mostly confuses people; and without a saved mark a restart would answer the same question twice. |
| Dec 4, 2026 | A message that opens by calling Claude by name ("Claude," or "Claude:", optionally after "Hey" or "Hi") is a direct address, the same as an @mention. Any other use of the name stays a name mention. | Fran wants his friends to be able to talk to the bot like a person. The comma or colon after the opening name separates calling Claude from talking about it, and the follow-on limits bound the cost of the occasional misfire. See [When Claude speaks](#when-claude-speaks). |
| Dec 4, 2026 | Follow-on mode gets three more limits: it ends after 4 follow-on replies until someone addresses Claude directly again; follow-on turns may not spend the last 30% of the daily budget, which is kept for direct addresses and name mentions; and the per-conversation limit drops from 6 to 3 replies a minute. A cheaper model deciding whether to speak in follow-on turns stays an optional extra for stage 4. | Fran's choice on review issue 7. Once a follow-on window was open, each of Claude's replies extended it and follow-on messages were not charged to anyone, so one person posting every 30 seconds could draw about 50 replies in an hour and spend the whole day's $1. Fran is not ready to add a second model. See [Follow-on mode](#follow-on-mode). |
| Dec 3, 2026 | The typing indicator is shown only on turns where someone addressed Claude directly, never on follow-on or name-mention turns, and the `Chat` interface's `Typing` call returns a `stop` function so the adapter can refresh the indicator and the engine can stop it when the turn ends. | Fran's choice on review issue 6. A test showed typing on a follow-on turn that ended silent, and the one-shot `Typing` call could not support the refresh the design described. See [Turn-taking among several people](#turn-taking-among-several-people). |
| Dec 3, 2026 | Claude's name used as a word, without an @mention, a reply or a DM, is a soft address (a name mention). Claude is told it was named, not asked, and may stay silent. Only a reply to a DM, an @mention or a reply to Claude starts follow-on mode. Name mentions count against the per-user limit. | Fran's choice on review issue 5. A test showed "I tried Claude Code on that repo yesterday" was treated as a question, and Claude's answer then opened a 15-minute follow-on window. On a server of engineers who talk about AI tools, that would pull Claude into many conversations it was not invited to. |
| Dec 3, 2026 | Claude's notes are guarded as a trust boundary. Claude can save or remove a note only on a turn where someone addressed it, never on a follow-on turn and never in a DM; DMs do not see the notes at all. Every save or removal is logged without its text. Members are told Claude keeps notes. Two owner commands, `!disclaude notes` (sent to Fran by DM) and `!disclaude forget notes`, show and clear the file. Claude removes a note when the person it is about asks. | Fran's choice on review issue 4. Anyone in the channel can influence what Claude saves, and the notes go into every later turn, so saves need to be deliberate, visible and reversible, and private DMs must not leak into the channel or the other way round. The file's size cap and the fact that Claude never names a file already settled the rest of the issue. See [Where Claude's memory lives](#where-claudes-memory-lives). |
| Dec 2, 2026 | Claude's memory is one small file of notes that the bot puts into every turn's prompt, and Claude saves or removes a note with `remember`, a tool the bot defines. Anthropic's memory tool is not used. This replaces the memory-tool decision below. | Fran's choice on review issue 3. Listing the API's memory tool makes the API tell Claude to read its memory before anything else, which would cost an extra API call on nearly every turn. Now an ordinary turn is one call, and only a save costs a second. See [Where Claude's memory lives](#where-claudes-memory-lives). |
| Dec 2, 2026 | The daily budget and the owner's pause are saved in a state file, so a restart cannot reset the spending cap. The brain enforces the remaining budget inside its tool loop and reports the cost of the whole turn. The bot does not get an API key of its own. | Fran's choices on review issue 2. The engine checked the cap only before a turn and kept the day's total in memory, so a restart or a long tool loop could overspend. See [The state file](#the-state-file). |
| Dec 2, 2026 | The bot joins only one channel in Fran's server, `#mars-hotel` (the server is themed after the Grateful Dead), and the threads started in it. | Fran's choice; it was the last open point about where Claude speaks. |
| Dec 2, 2026 | Everyone in the server is an adult. Fran does not allow anyone under 18 to join. | Fran's answer; it settles the age question for the persona and the privacy defaults. |
| Dec 2, 2026 | The bot has its own repository, fpl9000/disclaude, and the program is called disclaude: package engine, simulator cmd/disclaude-sim, owner command !disclaude. The prototype moved there with its commit history. disbot is no longer used in this project, and its draft pull request 1 was closed unmerged. | Fran's change. |
| Dec 2, 2026 | disbot is left as it is. If Fran later wants it to answer in a server, he tests !question there first, and the one-line Message Content fix goes in its own disbot pull request. | Keeps the two programs separate. |
| Dec 2, 2026 | Claude Code's Discord channel plugin is skipped. | Not needed for the server. |
| Dec 2, 2026 | (Replaced by the memory-file decision above.) Claude keeps its memory with the Claude API's memory tool, from stage 2. The bot stores the memory files on its own disk and refuses any path outside the memory directory. | Fran preferred the API's memory tool to a notes file. Unlike web search, which runs on Anthropic's servers, the memory tool runs on the bot's side. See [Where Claude's memory lives](#where-claudes-memory-lives). |
| Dec 2, 2026 | The bot runs on Fran's laptop, with missed-mention catch-up switched on. | Zero cost; catch-up covers the times the laptop is asleep. |
| Dec 2, 2026 | Claude Sonnet 5.5 at medium effort, with a $1 daily spending cap. | Fran's choice. A reply costs about 2 to 3 cents and a silent follow-on turn about 1 cent, so at this server's volume the expected cost is $1 to $3 a month, under his $5 ceiling. |
| Dec 2, 2026 | The bot is called Claude, with a plain avatar and a relaxed, brief voice. | Fran's choice. |
| Dec 2, 2026 | Claude speaks when addressed. Once it has answered someone, it keeps taking part in that discussion without being named, until the conversation has been quiet for 15 minutes or Claude has stayed silent three turns in a row. No ambient mode. | Fran's change: in a long-running discussion, people should not have to name Claude every time. Built in disclaude pull request 1; described in [Follow-on mode](#follow-on-mode). Ambient mode was removed from the code afterwards. |
| Dec 2, 2026 | The people in the channel are told, before Claude joins, that an AI made by Anthropic will be reading along. | Honest default. |
| Dec 1, 2026 | Claude joins Fran's own Discord server, where about 10 former co-workers talk. The design is tuned for a small, quiet server ([A small, quiet server](#a-small-quiet-server)). | Features meant for busy channels are kept only where they are simple. |
| Dec 1, 2026 | Reply chains are not supported as Claude's context. Claude always reads the per-channel or per-thread transcript, never only the chain of replies that led to a message. | Near-zero value. Claude would see only the chain and miss the rest of the conversation, and people would have to press reply, which in a quiet channel they rarely do. The small reply label and quoting stay, as a hint inside the transcript. |

### Before going live: Discord setup Fran would do himself

These are steps in Fran's own Discord account, so they are his to take: create an application in the Discord Developer Portal, add a bot user to it, copy its token into the environment of the laptop that runs disclaude, switch on the **Message Content** privileged intent on the Bot page (Discord's documentation says small apps, under 10,000 server installs, can switch this on themselves without Discord's review), and invite the bot to the server with only these permissions: View Channels, Send Messages, Send Messages in Threads, Read Message History, and Add Reactions.

### Network hosts to allow

On Fran's own machine nothing needs to be granted: disclaude makes only outbound HTTPS and secure websocket connections, as any browser does. For testing from Claude's cloud environment, these hosts would need to be added to its egress allowlist:

| Host | Why | Status |
| --- | --- | --- |
| `discord.com` | REST API (`/api/v10/...`): sending messages, typing, history, and looking up the Gateway address. | Required |
| `gateway.discord.gg` | The Gateway websocket that delivers events. | Required (documented) |
| `*.discord.gg` | Regional Gateway hosts that Discord returns as `resume_gateway_url` for reconnects. The exact names are assigned by Discord, so a wildcard is needed. | Required for reliable reconnects (host pattern from prior knowledge) |
| `cdn.discordapp.com` | Attachments: the brain downloads the pictures Claude is shown ([Pictures](#pictures)). | Required |
| `api.anthropic.com` | The Claude API. | Required |

Claude's cloud environment cannot host the bot long-term (it is reclaimed after inactivity), so this egress is for building and testing the Discord adapter, not for running disclaude day to day.
