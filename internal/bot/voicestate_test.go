package bot

import (
	"context"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/player"
)

// fakeVoice is a voice manager and connection that accepts every join.
type fakeVoice struct{ voice.Manager }

type fakeVoiceConn struct{ voice.Conn }

func (fakeVoice) CreateConn(snowflake.ID) voice.Conn { return fakeVoiceConn{} }

func (fakeVoiceConn) Open(context.Context, snowflake.ID, bool, bool) error { return nil }
func (fakeVoiceConn) Close(context.Context)                                {}

func TestBotVoiceStateUpdatesReachPlayer(t *testing.T) {
	const self = snowflake.ID(99)
	client := &bot.Client{Caches: cache.New(cache.WithCaches(cache.FlagsAll)), VoiceManager: fakeVoice{}}
	client.Caches.SetSelfUser(discord.OAuth2User{User: discord.User{ID: self}})
	players, err := player.NewManager(client, nil, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = players.Close(context.Background()) })
	b := &Bot{Client: client, players: players}
	gp, err := players.Get("123")
	if err != nil {
		t.Fatal(err)
	}
	if err := gp.Join(context.Background(), "10"); err != nil {
		t.Fatal(err)
	}
	update := func(userID snowflake.ID, channelID *snowflake.ID) {
		b.onVoiceStateUpdate(&events.GuildVoiceStateUpdate{GenericGuildVoiceState: &events.GenericGuildVoiceState{
			VoiceState: discord.VoiceState{GuildID: 123, UserID: userID, ChannelID: channelID},
		}})
	}

	moved, elsewhere := snowflake.ID(20), snowflake.ID(30)
	update(self, &moved)
	update(7, &elsewhere)
	if got := gp.Snapshot().VoiceChannelID; got != "20" {
		t.Fatalf("channel after being moved = %q, want 20", got)
	}
	update(self, nil)
	for deadline := time.Now().Add(3 * time.Second); gp.Snapshot().VoiceChannelID != ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("player still thinks it is connected after being disconnected")
		}
	}
}
