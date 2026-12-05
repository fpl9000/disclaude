package engine

import (
	"strings"
	"time"
)

// ConvKey identifies one conversation: a guild text channel, a thread, or a
// DM channel. Each conversation has its own transcript and its own turn state.
//
// Discord gives every thread its own channel ID (the thread "is" a channel
// whose parent is the text channel it was started in), so keying on the
// channel ID automatically gives each thread a transcript separate from its
// parent channel.
type ConvKey string

// Message is the engine's platform-neutral view of one incoming chat message.
// The Discord adapter fills it in from a discordgo MessageCreate event; tests
// and the simulator construct it directly.
type Message struct {
	// ID is the platform's message ID. It is used to de-duplicate (the bot's
	// own messages come back over the Gateway after it sends them), to apply
	// edits and deletions, and as the target of a reply.
	ID string

	// GuildID is empty for DMs.
	GuildID string

	// ChannelID is the channel the message was posted in. For a message in a
	// thread this is the thread's ID.
	ChannelID string

	// ParentID is the parent text channel's ID when ChannelID is a thread, and
	// empty otherwise. The allowlist is checked against both, so allowing a
	// channel also allows threads started inside it.
	ParentID string

	// IsDM is true for direct messages to the bot.
	IsDM bool

	// AuthorID is the author's stable user ID. Display names can change and
	// collide; IDs cannot, so every decision about who someone is uses this.
	AuthorID string

	// AuthorName is the author's display name at the time of the message. It
	// is used only to label transcript lines for Claude's benefit.
	AuthorName string

	// AuthorIsBot is true for bot accounts and webhooks.
	AuthorIsBot bool

	// Content is the message text. Without Discord's privileged Message
	// Content intent this would be empty for most guild messages, which is
	// why the design requires that intent.
	Content string

	// MentionsBot is true when the message @mentions the bot's user.
	MentionsBot bool

	// RepliesToBot is true when the message is a Discord "reply" to one of
	// the bot's own messages.
	RepliesToBot bool

	// ReplyToID is the ID of the message this one replies to, when it is a
	// Discord "reply" to any message (Claude's or anyone else's), and empty
	// otherwise. It lets the transcript say who is answering whom, which is
	// the useful part of a reply chain without giving up the channel-wide
	// transcript.
	ReplyToID string

	// ReplyTo is the replied-to message itself, when the adapter has it.
	// Discord normally includes it with a reply event; when it does not, the
	// adapter can fetch it with one REST call. It may be nil even when
	// ReplyToID is set (for example if the original was deleted), in which
	// case the engine looks it up in its own transcript. Its own ReplyTo
	// field is ignored: only one level of reply is followed.
	ReplyTo *Message

	// Attachments are the files attached to the message. Claude does not
	// see their contents; each is mentioned in the transcript by name (see
	// Message.Text), so that an image-only message is not an empty line.
	Attachments []Attachment

	// Time is when the message was posted. For an edit, the adapter passes
	// the original posting time, not the time of the edit.
	Time time.Time
}

// Attachment is one file attached to a message.
type Attachment struct {
	Filename    string // as uploaded, for example "cat.jpg"
	ContentType string // MIME type reported by Discord, for example "image/jpeg"; may be empty
	URL         string // where the Brain can download it (Discord's CDN link, which expires after a while)
	Size        int    // in bytes, as reported by Discord; zero if unknown
}

// MaxImageBytes is the largest attachment offered to Claude as an image. The
// Brain downloads and shrinks each image before sending it, so this only
// keeps it from downloading something huge.
const MaxImageBytes = 20 << 20

// IsImage reports whether Claude can be shown the attachment: a JPEG, PNG,
// GIF or WebP file (the formats the Claude API accepts; only a GIF's first
// frame is used), with a download link, no larger than MaxImageBytes. The
// type comes from Discord's content type, or from the file name's extension
// when Discord gave none.
func (a Attachment) IsImage() bool {
	if a.URL == "" || a.Size > MaxImageBytes {
		return false
	}
	switch strings.ToLower(a.ContentType) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	case "":
		name := strings.ToLower(a.Filename)
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp"} {
			if strings.HasSuffix(name, ext) {
				return true
			}
		}
	}
	return false
}

// MaxAttachmentNameChars caps how much of an attachment's file name is shown.
const MaxAttachmentNameChars = 80

// Text returns the message as Claude reads it: the content, followed by a
// note for each attachment, such as "(sent an image: cat.jpg)". The note
// starts with "(", so even on a line of its own it cannot pass for a
// speaker's line, and file names are cleaned of line breaks and brackets.
func (m Message) Text() string {
	parts := make([]string, 0, 1+len(m.Attachments))
	if strings.TrimSpace(m.Content) != "" {
		parts = append(parts, m.Content)
	}
	for _, a := range m.Attachments {
		kind := "a file"
		if strings.HasPrefix(strings.ToLower(a.ContentType), "image/") {
			kind = "an image"
		}
		parts = append(parts, "(sent "+kind+": "+cleanFileName(a.Filename)+")")
	}
	return strings.Join(parts, " ")
}

// cleanFileName makes an attachment's file name safe to show inside a
// message: line breaks, tabs and the brackets that delimit transcript
// labels become spaces, runs of spaces collapse, and the length is capped.
func cleanFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch r {
		case '[', ']', '(', ')', '\n', '\r', '\t':
			return ' '
		}
		return r
	}, name)
	name = truncateRunes(strings.Join(strings.Fields(name), " "), MaxAttachmentNameChars)
	if name == "" {
		return "unnamed"
	}
	return name
}

// Key returns the conversation this message belongs to.
func (m Message) Key() ConvKey {
	if m.IsDM {
		return ConvKey("dm:" + m.ChannelID)
	}
	return ConvKey("ch:" + m.ChannelID)
}
