package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/player"
)

const testSecret = "a-fixed-32-byte-plus-test-secret!!"

// fakeVoice is a voice manager and connection that accepts every join.
type fakeVoice struct{ voice.Manager }

type fakeVoiceConn struct{ voice.Conn }

func (fakeVoice) CreateConn(snowflake.ID) voice.Conn { return fakeVoiceConn{} }

func (fakeVoiceConn) Open(context.Context, snowflake.ID, bool, bool) error { return nil }
func (fakeVoiceConn) Close(context.Context)                                {}

func newAccessTestServer(t *testing.T, cfg *config.Config) *Server {
	t.Helper()
	client := &bot.Client{Caches: cache.New(cache.WithCaches(cache.FlagsAll)), VoiceManager: fakeVoice{}}
	players, err := player.NewManager(client, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = players.Close(context.Background()) })
	return &Server{
		cfg:         cfg,
		client:      client,
		players:     players,
		tmpl:        parseTestTemplates(t),
		sessions:    newSessionStore(testSecret),
		streamsDone: make(chan struct{}),
	}
}

func TestTokenSessionEndsWhenTokenChanges(t *testing.T) {
	login := &Server{cfg: &config.Config{WebAuthToken: "old"}, sessions: newSessionStore(testSecret)}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("token=old"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	login.handleLoginSubmit(rr, req)
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login set %d cookies, want 1", len(cookies))
	}

	oauthOnly := config.Config{DiscordClientID: "id", DiscordClientSecret: "secret", DiscordOAuthRedirectURL: "https://example.com/cb"}
	for name, tc := range map[string]struct {
		cfg  config.Config
		want int
	}{
		"same token":    {config.Config{WebAuthToken: "old"}, http.StatusNoContent},
		"new token":     {config.Config{WebAuthToken: "new"}, http.StatusSeeOther},
		"token removed": {oauthOnly, http.StatusSeeOther},
	} {
		t.Run(name, func(t *testing.T) {
			srv := &Server{cfg: &tc.cfg, sessions: newSessionStore(testSecret)}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(cookies[0])
			rr := httptest.NewRecorder()
			srv.requireAuth(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d", rr.Code, tc.want)
			}
		})
	}
}

func TestOpenEventStreamDoesNotDelayShutdown(t *testing.T) {
	srv := newAccessTestServer(t, &config.Config{})
	srv.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: 123, Name: "Guild"}})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ts.Config.RegisterOnShutdown(srv.CloseStreams)

	resp, err := http.Get(ts.URL + "/g/123/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := resp.Body.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read first event: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := ts.Config.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() with an open event stream = %v", err)
	}
}

func TestJoinDoesNotPullBotFromAnotherChannel(t *testing.T) {
	srv := newAccessTestServer(t, &config.Config{})
	gp, err := srv.players.Get("123")
	if err != nil {
		t.Fatal(err)
	}
	userChannel := snowflake.ID(20)
	srv.client.Caches.AddVoiceState(discord.VoiceState{GuildID: 123, UserID: 7, ChannelID: &userChannel})

	join := func(sess *session, form string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/g/123/join", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("guildID", "123")
		srv.handleJoin(httptest.NewRecorder(), req.WithContext(contextWithSession(req.Context(), sess)))
	}
	wantChannel := func(want string) {
		t.Helper()
		if got := gp.Snapshot().VoiceChannelID; got != want {
			t.Fatalf("bot is in channel %q, want %q", got, want)
		}
	}
	user, trusted := &session{DiscordUserID: "7"}, &session{Trusted: true}

	join(user, "")
	wantChannel("20")
	join(trusted, "channel_id=10")
	wantChannel("10")
	join(user, "")
	wantChannel("10")
}
