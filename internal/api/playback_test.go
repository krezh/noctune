package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/resolve"
	"github.com/krezh/noctune/internal/youtube"
)

func TestHistoryLocationFromEncodedCookie(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Cookie", tzCookie+"=Europe%2FStockholm")
	if got := historyLocation(req).String(); got != "Europe/Stockholm" {
		t.Fatalf("location = %q, want Europe/Stockholm", got)
	}
}

func TestPlaylistDoesNotBlockOtherSearches(t *testing.T) {
	ytDlp := filepath.Join(t.TempDir(), "yt-dlp")
	script := `#!/bin/sh
case "$*" in
*--flat-playlist*) exec sleep 30 ;;
*) echo '{"id":"x","title":"song"}' ;;
esac
`
	if err := os.WriteFile(ytDlp, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newAccessTestServer(t, &config.Config{MaxQueueSize: 10})
	srv.resolver = resolve.New(nil, youtube.New(youtube.Options{YtDlpPath: ytDlp}))
	srv.searchCh = make(map[string]chan searchJob)
	srv.searchCtx, srv.searchCancel = context.WithCancel(context.Background())

	for _, query := range []string{"https://www.youtube.com/playlist?list=long", "song"} {
		if err := srv.queueSearch("123", query, "user", ""); err != nil {
			t.Fatal(err)
		}
	}
	gp, err := srv.players.Get("123")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); len(gp.Snapshot().Queue) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the search waited for the playlist")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Close(ctx); err != nil {
		t.Fatalf("Close() = %v", err)
	}
}

func TestBotVoiceStateUpdatesReachPlayer(t *testing.T) {
	const self = snowflake.ID(99)
	srv := newAccessTestServer(t, &config.Config{})
	srv.client.Caches.SetSelfUser(discord.OAuth2User{User: discord.User{ID: self}})
	gp, err := srv.players.Get("123")
	if err != nil {
		t.Fatal(err)
	}
	if err := gp.Join(context.Background(), "10"); err != nil {
		t.Fatal(err)
	}
	update := func(channelID *snowflake.ID) {
		srv.onVoiceStateUpdate(&events.GuildVoiceStateUpdate{GenericGuildVoiceState: &events.GenericGuildVoiceState{
			VoiceState: discord.VoiceState{GuildID: 123, UserID: self, ChannelID: channelID},
		}})
	}

	moved := snowflake.ID(20)
	update(&moved)
	if got := gp.Snapshot().VoiceChannelID; got != "20" {
		t.Fatalf("channel after being moved = %q, want 20", got)
	}
	update(nil)
	for deadline := time.Now().Add(3 * time.Second); gp.Snapshot().VoiceChannelID != ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("player still thinks it is connected after being disconnected")
		}
	}
}
