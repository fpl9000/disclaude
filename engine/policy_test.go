package engine

import "testing"

// testPolicy is a small, fully specified policy used across the tests.
func testPolicy() *Policy {
	return &Policy{
		BotUserID:       "bot",
		BotName:         "Claude",
		OwnerID:         "fran",
		AllowedGuilds:   map[string]bool{"g1": true},
		AllowedChannels: map[string]bool{"general": true, "lounge": true},
		AllowedBots:     map[string]bool{"friendlybot": true},
		CommandPrefix:   "!disclaude",
	}
}

func TestClassify(t *testing.T) {
	p := testPolicy()
	base := Message{GuildID: "g1", ChannelID: "general", AuthorID: "sam", AuthorName: "Sam"}
	with := func(f func(*Message)) Message { m := base; f(&m); return m }

	cases := []struct {
		name string
		m    Message
		want Decision
	}{
		{"plain chatter", with(func(m *Message) { m.Content = "lunch?" }), RecordOnly},
		{"mention", with(func(m *Message) { m.MentionsBot = true }), Direct},
		{"reply to bot", with(func(m *Message) { m.RepliesToBot = true }), Direct},
		{"name as a word", with(func(m *Message) { m.Content = "what do you think, claude?" }), NameMention},
		{"name in talk about a product", with(func(m *Message) { m.Content = "I tried Claude Code on that repo yesterday" }), NameMention},
		{"mention and name", with(func(m *Message) { m.MentionsBot = true; m.Content = "Claude, you there?" }), Direct},
		{"owner DM naming Claude", Message{IsDM: true, ChannelID: "dm1", AuthorID: "fran", Content: "Claude, hi"}, Direct},
		{"name inside a word", with(func(m *Message) { m.Content = "Claudette says hi" }), RecordOnly},
		{"opens with name and comma", with(func(m *Message) { m.Content = "Claude, what's a good name for a cat?" }), Direct},
		{"opens with name and colon", with(func(m *Message) { m.Content = "claude: ping" }), Direct},
		{"opens with hey name", with(func(m *Message) { m.Content = "  Hey Claude, quick question" }), Direct},
		{"opens with hi name", with(func(m *Message) { m.Content = "hi claude: you around?" }), Direct},
		{"opens with name, no comma", with(func(m *Message) { m.Content = "Claude is down again" }), NameMention},
		{"opens with product name", with(func(m *Message) { m.Content = "Claude Code, though, is great" }), NameMention},
		{"opens with other greeting", with(func(m *Message) { m.Content = "yo Claude, sup" }), NameMention},
		{"opens with name inside a word", with(func(m *Message) { m.Content = "Claudette, hi" }), RecordOnly},
		{"own message", with(func(m *Message) { m.AuthorID = "bot"; m.MentionsBot = true }), RecordOnly},
		{"other bot", with(func(m *Message) { m.AuthorID = "spam"; m.AuthorIsBot = true; m.MentionsBot = true }), Ignore},
		{"allowed bot", with(func(m *Message) { m.AuthorID = "friendlybot"; m.AuthorIsBot = true; m.MentionsBot = true }), Direct},
		{"wrong guild", with(func(m *Message) { m.GuildID = "g2"; m.MentionsBot = true }), Ignore},
		{"wrong channel", with(func(m *Message) { m.ChannelID = "secret"; m.MentionsBot = true }), Ignore},
		{"thread in allowed channel", with(func(m *Message) { m.ChannelID = "t1"; m.ParentID = "general"; m.MentionsBot = true }), Direct},
		{"chatter in another allowed channel", with(func(m *Message) { m.ChannelID = "lounge"; m.Content = "anyone up?" }), RecordOnly},
		{"chatter in a thread", with(func(m *Message) { m.ChannelID = "t2"; m.ParentID = "lounge"; m.Content = "hm" }), RecordOnly},
		{"owner command", with(func(m *Message) { m.AuthorID = "fran"; m.Content = "!disclaude status" }), OwnerCommand},
		{"command from someone else", with(func(m *Message) { m.Content = "!disclaude pause" }), RecordOnly},
		{"prefix not a word", with(func(m *Message) { m.AuthorID = "fran"; m.Content = "!disclaudex" }), RecordOnly},
		{"owner DM", Message{IsDM: true, ChannelID: "dm1", AuthorID: "fran", Content: "hi"}, Direct},
		{"stranger DM", Message{IsDM: true, ChannelID: "dm2", AuthorID: "sam", Content: "hi"}, Ignore},
	}
	for _, tc := range cases {
		if got := p.Classify(tc.m); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The owner is identified by ID, so copying the owner's display name grants
// nothing.
func TestOwnerIsCheckedByID(t *testing.T) {
	p := testPolicy()
	m := Message{GuildID: "g1", ChannelID: "general", AuthorID: "impostor", AuthorName: "fran", Content: "!disclaude pause"}
	if got := p.Classify(m); got == OwnerCommand {
		t.Fatal("display name granted owner rights")
	}
}
