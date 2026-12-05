package engine

import (
	"context"
	"fmt"
	"sync"
)

// Chat is everything the engine needs from the chat platform. The production
// implementation will be a thin wrapper around discordgo that:
//
//   - sends with allowed_mentions restricted so a reply can never ping
//     @everyone, @here or a role, whatever text Claude produced;
//   - serialises sends per channel and honours HTTP 429 retry_after values;
//   - refreshes the typing indicator while a generation is running.
//
// Keeping this interface tiny is what lets the whole engine be tested without
// Discord.
type Chat interface {
	// Send posts text to a channel. If replyTo is non-empty, the message is
	// sent as a Discord reply to that message ID. It returns the new
	// message's ID.
	Send(ctx context.Context, channelID, text, replyTo string) (string, error)

	// Typing starts showing the "Claude is typing" indicator in a channel
	// and keeps it showing until stop is called or ctx is done. Discord's
	// indicator lasts only about ten seconds, so the adapter refreshes it
	// (every eight seconds or so) for as long as the turn runs. Typing must
	// return at once; failures are the adapter's to log, since a missing
	// indicator is cosmetic. stop may be called more than once.
	Typing(ctx context.Context, channelID string) (stop func())

	// SendDM sends text as a direct message to a user, opening the DM
	// channel first if need be (discordgo's UserChannelCreate). The engine
	// uses it only to answer the owner's commands, so that status figures
	// and command chatter never appear in a shared channel. It returns the
	// new message's ID.
	SendDM(ctx context.Context, userID, text string) (string, error)

	// React adds an emoji reaction (a Unicode emoji such as "✅") to a
	// message. The engine uses it to acknowledge an owner command in the
	// channel where it was typed, since the answer goes by DM. A reaction
	// does not show up as a new message, so it never reaches the
	// transcript.
	React(ctx context.Context, channelID, messageID, emoji string) error
}

// SentMessage records one call to FakeChat.Send.
type SentMessage struct {
	ID        string
	ChannelID string
	Text      string
	ReplyTo   string
}

// SentDM records one call to FakeChat.SendDM.
type SentDM struct {
	ID     string
	UserID string
	Text   string
}

// Reaction records one call to FakeChat.React.
type Reaction struct {
	ChannelID string
	MessageID string
	Emoji     string
}

// FakeChat is an in-memory Chat for tests and the simulator. It records what
// would have been sent instead of sending it.
type FakeChat struct {
	mu     sync.Mutex
	sent   []SentMessage
	typing map[string]int // Typing calls per channel
	active map[string]int // indicators started and not yet stopped
	dms    []SentDM
	reacts []Reaction
	nextID int

	// OnSend, if set, is called after each message is recorded. The
	// simulator uses it to print replies as they are "sent".
	OnSend func(SentMessage)

	// OnDM and OnReact, if set, are called after each DM or reaction is
	// recorded (the simulator prints them).
	OnDM    func(SentDM)
	OnReact func(Reaction)

	// DMErr, if set, is returned by SendDM instead of recording the DM, to
	// simulate a user who does not accept DMs from the bot.
	DMErr error
}

// Send records the message and returns a synthetic ID ("sent-1", "sent-2", ...).
func (f *FakeChat) Send(_ context.Context, channelID, text, replyTo string) (string, error) {
	f.mu.Lock()
	f.nextID++
	msg := SentMessage{ID: fmt.Sprintf("sent-%d", f.nextID), ChannelID: channelID, Text: text, ReplyTo: replyTo}
	f.sent = append(f.sent, msg)
	hook := f.OnSend
	f.mu.Unlock()
	if hook != nil {
		hook(msg)
	}
	return msg.ID, nil
}

// SendDM records the DM and returns a synthetic ID ("dm-1", "dm-2", ...),
// or returns DMErr if that is set.
func (f *FakeChat) SendDM(_ context.Context, userID, text string) (string, error) {
	f.mu.Lock()
	if f.DMErr != nil {
		err := f.DMErr
		f.mu.Unlock()
		return "", err
	}
	f.nextID++
	dm := SentDM{ID: fmt.Sprintf("dm-%d", f.nextID), UserID: userID, Text: text}
	f.dms = append(f.dms, dm)
	hook := f.OnDM
	f.mu.Unlock()
	if hook != nil {
		hook(dm)
	}
	return dm.ID, nil
}

// React records the reaction.
func (f *FakeChat) React(_ context.Context, channelID, messageID, emoji string) error {
	f.mu.Lock()
	r := Reaction{ChannelID: channelID, MessageID: messageID, Emoji: emoji}
	f.reacts = append(f.reacts, r)
	hook := f.OnReact
	f.mu.Unlock()
	if hook != nil {
		hook(r)
	}
	return nil
}

// DMs returns a copy of every DM sent so far, in order.
func (f *FakeChat) DMs() []SentDM {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SentDM(nil), f.dms...)
}

// Reactions returns a copy of every reaction added so far, in order.
func (f *FakeChat) Reactions() []Reaction {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Reaction(nil), f.reacts...)
}

// Typing counts typing indications per channel and tracks whether each one
// has been stopped. The returned stop function only counts once, however
// often it is called.
func (f *FakeChat) Typing(_ context.Context, channelID string) (stop func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.typing == nil {
		f.typing = make(map[string]int)
		f.active = make(map[string]int)
	}
	f.typing[channelID]++
	f.active[channelID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			f.active[channelID]--
			f.mu.Unlock()
		})
	}
}

// Sent returns a copy of everything sent so far, in order.
func (f *FakeChat) Sent() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SentMessage(nil), f.sent...)
}

// TypingActive reports whether a channel has a typing indicator that was
// started and not yet stopped.
func (f *FakeChat) TypingActive(channelID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[channelID] > 0
}

// TypingCount returns how many typing indications a channel has received.
func (f *FakeChat) TypingCount(channelID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.typing[channelID]
}
