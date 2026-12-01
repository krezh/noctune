package api

import (
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/player"
)

func TestRequireSameOrigin(t *testing.T) {
	srv := &Server{}
	next := srv.requireSameOrigin(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	for _, tc := range []struct {
		name         string
		origin       string
		secFetchSite string
		want         int
	}{
		{name: "same origin", origin: "https://music.example.com", want: http.StatusNoContent},
		{name: "different origin", origin: "https://evil.example", want: http.StatusForbidden},
		{name: "sibling subdomain", origin: "https://admin.example.com", want: http.StatusForbidden},
		{name: "cross-site without origin", secFetchSite: "cross-site", want: http.StatusForbidden},
		{name: "same-site without origin", secFetchSite: "same-site", want: http.StatusForbidden},
		{name: "non-browser client", want: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://music.example.com/action", nil)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			rr := httptest.NewRecorder()

			next(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d", rr.Code, tc.want)
			}
		})
	}
}

func TestServerCloseWaitsForSearchWorkers(t *testing.T) {
	searchCtx, searchCancel := context.WithCancel(context.Background())
	srv := &Server{searchCtx: searchCtx, searchCancel: searchCancel}
	srv.searchWG.Add(1)
	go func() {
		defer srv.searchWG.Done()
		<-searchCtx.Done()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if !srv.closed {
		t.Fatal("server was not marked closed")
	}
}

func TestQueueSearchAfterCloseReturns(t *testing.T) {
	searchCtx, searchCancel := context.WithCancel(context.Background())
	defer searchCancel()
	srv := &Server{searchCtx: searchCtx, searchCancel: searchCancel, closed: true}
	if err := srv.queueSearch("123", "query", "user", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("queueSearch() error = %v, want context canceled", err)
	}
}

func TestQueueSearchRejectsFullQueue(t *testing.T) {
	searchCtx, searchCancel := context.WithCancel(context.Background())
	defer searchCancel()
	manager, err := player.NewManager(nil, nil, &config.Config{})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	ch := make(chan searchJob, 64)
	for range cap(ch) {
		ch <- searchJob{}
	}
	srv := &Server{
		players:      manager,
		searchCtx:    searchCtx,
		searchCancel: searchCancel,
		searchCh:     map[string]chan searchJob{"123": ch},
	}
	if err := srv.queueSearch("123", "query", "user", ""); !errors.Is(err, errSearchQueueFull) {
		t.Fatalf("queueSearch() error = %v, want queue full", err)
	}
}

func TestGuildInitials(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"Lo-Fi Lounge", "LL"},
		{"noctune", "NO"},
		{"a", "A"},
		{"", ""},
		{"  Extra   Space  Server", "ES"},
		{"日本語 Server", "日S"},
	}
	for _, tc := range cases {
		if got := guildInitials(tc.name); got != tc.want {
			t.Errorf("guildInitials(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNewBotView(t *testing.T) {
	name := "Night Radio"
	avatar := "abc123"
	view := newBotView(discord.User{
		ID:         snowflake.ID(123456789012345678),
		Username:   "nightbot",
		GlobalName: &name,
		Avatar:     &avatar,
	})

	if view.Name != name {
		t.Errorf("Name = %q, want %q", view.Name, name)
	}
	const wantIcon = "https://cdn.discordapp.com/avatars/123456789012345678/abc123.png?size=64"
	if view.Icon != wantIcon {
		t.Errorf("Icon = %q, want %q", view.Icon, wantIcon)
	}
}

func TestDefaultGuild(t *testing.T) {
	guilds := []GuildView{
		{ID: "first"},
		{ID: "live", Live: true},
		{ID: "user"},
	}
	for _, tc := range []struct {
		name        string
		userGuildID string
		want        string
	}{
		{name: "user voice guild takes precedence", userGuildID: "user", want: "user"},
		{name: "live bot guild is fallback", want: "live"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultGuild(guilds, tc.userGuildID).ID; got != tc.want {
				t.Fatalf("defaultGuild() = %q, want %q", got, tc.want)
			}
		})
	}

	if got := defaultGuild([]GuildView{{ID: "first"}, {ID: "second"}}, "").ID; got != "first" {
		t.Fatalf("defaultGuild() without preferred or live guild = %q, want first", got)
	}
}

func TestPlayerSectionChanged(t *testing.T) {
	trackA := &player.Track{ID: "a"}
	trackB := &player.Track{ID: "b"}
	base := player.State{VoiceChannelID: "c1", Status: player.StatusPlaying, Volume: 100, Loop: player.LoopOff, Current: trackA}

	cases := []struct {
		name string
		prev *player.State
		cur  player.State
		want bool
	}{
		{"first push, no prev", nil, base, true},
		{"nothing changed", &base, base, false},
		{"queue-only change is not a player change", &base, func() player.State { s := base; s.Queue = []*player.Track{trackA}; return s }(), false},
		{"position ticking is not a player change", &base, func() player.State { s := base; s.Position = 30 * time.Second; return s }(), false},
		{"voice channel changed", &base, func() player.State { s := base; s.VoiceChannelID = "c2"; return s }(), true},
		{"status changed", &base, func() player.State { s := base; s.Status = player.StatusPaused; return s }(), true},
		{"volume changed", &base, func() player.State { s := base; s.Volume = 50; return s }(), true},
		{"loop changed", &base, func() player.State { s := base; s.Loop = player.LoopTrack; return s }(), true},
		{"current track changed", &base, func() player.State { s := base; s.Current = trackB; return s }(), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := playerSectionChanged(tc.prev, tc.cur); got != tc.want {
				t.Errorf("playerSectionChanged() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHistorySectionChanged(t *testing.T) {
	base := player.State{HistoryVersion: 4}
	if historySectionChanged(&base, base) {
		t.Fatal("unchanged history triggered a render")
	}
	changed := base
	changed.HistoryVersion++
	if !historySectionChanged(&base, changed) {
		t.Fatal("new history did not trigger a render")
	}
}

func parseTestTemplates(t *testing.T) *template.Template {
	t.Helper()
	tmpl, err := parseTemplates()
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	return tmpl
}

// go build can't catch a broken html/template — templates are parsed at
// runtime, not compiled. This exercises every named template with
// representative data so a bad {{}} fails `go test` instead of a live
// request.
func TestTemplatesParseAndExecute(t *testing.T) {
	tmpl := parseTestTemplates(t)

	track := &player.Track{
		ID:         "t1",
		Title:      "Track Title",
		Artist:     "Some Artist",
		Album:      "Some Album",
		ArtworkURL: "https://example.com/art.png",
		Duration:   3 * time.Minute,
		SourceURL:  "https://example.com/track",
		Source:     player.SourceSpotify,
	}

	panel := PanelData{
		GuildID:           "123",
		GuildName:         "Test Guild",
		Channels:          []ChannelView{{ID: "c1", Name: "General"}},
		VoiceChannelName:  "General",
		Listeners:         []ListenerView{{Name: "ada", Initial: "A"}, {Name: "bo", AvatarURL: "https://cdn.discordapp.com/avatars/1/abc.png", Initial: "B"}},
		ShowChannelPicker: true,
		State: player.State{
			GuildID:        "123",
			VoiceChannelID: "c1",
			Status:         player.StatusPlaying,
			Volume:         100,
			Loop:           player.LoopQueue,
			Current:        track,
			Queue:          []*player.Track{track},
		},
		History: HistoryView{
			Total:      1,
			Order:      "asc",
			Day:        "2026-11-30",
			Strip:      []HistoryStripDay{{Key: "2026-11-30", Initial: "M", Date: 30, Count: 1, Height: 22, Active: true, Week: true}},
			StripStart: "17 Nov",
			Items: []HistoryItem{{
				Head:  &HistoryDay{Key: "2026-11-30", Label: "Yesterday · Mon 30 Nov", Count: 1},
				Entry: player.HistoryEntry{Sequence: 1, Track: &player.Track{ID: "h1", Title: "Past Track", Artist: "Old Artist"}},
				Time:  "21:42",
			}},
			NextCursor: 1,
			LastDay:    "2026-11-30",
		},
	}
	loggedInSession := &SessionView{Username: "someone", AvatarURL: "https://example.com/a.png"}
	bot := BotView{Name: "Night Radio", Icon: "https://example.com/bot.png"}

	cases := []struct {
		name string
		data any
	}{
		{"page:login", loginPageData{Bot: bot, Error: "bad token"}},
		{"page:login", loginPageData{Bot: bot, DiscordEnabled: true, TokenEnabled: true}},
		{"page:login", loginPageData{Bot: bot}},
		{"page:index", struct {
			Bot     BotView
			Guilds  []GuildView
			Session *SessionView
		}{Bot: bot, Guilds: []GuildView{{ID: "1", Name: "Test Guild", Icon: "https://example.com/i.png"}}, Session: loggedInSession}},
		{"page:index", struct {
			Bot     BotView
			Guilds  []GuildView
			Session *SessionView
		}{Bot: bot}},
		{"page:guild", struct {
			Bot     BotView
			Guild   GuildView
			Guilds  []GuildView
			Panel   PanelData
			Session *SessionView
		}{Bot: bot, Guild: GuildView{ID: "123", Name: "Test Guild"}, Guilds: []GuildView{{ID: "123", Name: "Test Guild"}}, Panel: panel, Session: loggedInSession}},
		{"panel-shell", panel},
		{"panel-shell", PanelData{GuildID: "123", State: player.State{Status: player.StatusIdle, Loop: player.LoopOff}}}, // empty queue, no current track
		{"panel-shell", PanelData{GuildID: "123", State: player.State{
			VoiceChannelID: "c1", Status: player.StatusLoading, Volume: 100, Loop: player.LoopOff, Current: track,
		}}}, // track dequeued but not yet playing
		{"panel-shell", PanelData{
			GuildID: "123",
			State: player.State{
				VoiceChannelID: "c1", Status: player.StatusPaused, Volume: 100, Loop: player.LoopOff,
				Current: track, Position: 90 * time.Second,
			},
			Progress: computeProgress(player.State{Status: player.StatusPaused, Current: track, Position: 90 * time.Second}),
		}}, // paused mid-track, with a populated progress bar
		{"panel-header", panel},   // rendered on its own by handleEvents when the voice channel or its listeners change
		{"panel-media", panel},    // rendered on its own by handleEvents when mediaSectionChanged
		{"panel-controls", panel}, // rendered on its own by handleEvents when playerSectionChanged
		{"panel-queue", panel},    // rendered on its own by handleEvents on every notify, queue-only or not
		{"panel-header", func() PanelData { p := panel; p.State.VoiceChannelID = ""; return p }()},                              // not connected, channel picker
		{"panel-header", func() PanelData { p := panel; p.State.VoiceChannelID = ""; p.ShowChannelPicker = false; return p }()}, // not connected, Discord OAuth session: "join my channel" button
	}

	for _, tc := range cases {
		if err := tmpl.ExecuteTemplate(io.Discard, tc.name, tc.data); err != nil {
			t.Errorf("execute %s: %v", tc.name, err)
		}
	}

	var pageBuf strings.Builder
	if err := tmpl.ExecuteTemplate(&pageBuf, "page:guild", struct {
		Bot     BotView
		Guild   GuildView
		Guilds  []GuildView
		Panel   PanelData
		Session *SessionView
	}{Bot: bot, Guild: GuildView{ID: "123", Name: "Test Guild"}, Panel: panel}); err != nil {
		t.Fatalf("render page:guild: %v", err)
	}
	pageHTML := pageBuf.String()
	if !strings.Contains(pageHTML, "<title>Night Radio — Test Guild</title>") {
		t.Errorf("page title does not use bot name: %s", pageHTML)
	}
	if !strings.Contains(pageHTML, `<link rel="icon" type="image/png" href="https://example.com/bot.png">`) {
		t.Errorf("favicon does not use bot icon: %s", pageHTML)
	}

	var queueBuf strings.Builder
	if err := tmpl.ExecuteTemplate(&queueBuf, "panel-queue", panel); err != nil {
		t.Fatalf("render panel-queue: %v", err)
	}
	if !strings.Contains(queueBuf.String(), `href="https://example.com/track"`) {
		t.Errorf("panel-queue output missing song link, got: %s", queueBuf.String())
	}

	var historyBuf strings.Builder
	if err := tmpl.ExecuteTemplate(&historyBuf, "panel-history", panel); err != nil {
		t.Fatalf("render panel-history: %v", err)
	}
	historyHTML := historyBuf.String()
	for _, want := range []string{
		"History<span>1</span>",
		"/g/123/history?cursor=1&day=2026-11-30&order=asc&last=2026-11-30",
		"Yesterday · Mon 30 Nov",
		`<time class="t played-at"`,
		">21:42</time>",
		`class="day active wk" data-key="d2026-11-30"`,
		`<i style="height:22px"></i>`,
		`<span class="lab" aria-hidden="true">17 Nov</span>`,
		`aria-checked="true" hx-get="/g/123/history/view?day=2026-11-30&order=asc"`,
	} {
		if !strings.Contains(historyHTML, want) {
			t.Errorf("panel-history output missing %q, got: %s", want, historyHTML)
		}
	}
}

func TestPanelHeaderShowsVoiceChannel(t *testing.T) {
	tmpl := parseTestTemplates(t)
	panel := PanelData{
		GuildID:          "123",
		GuildName:        "Test Guild",
		VoiceChannelName: "lounge",
		Listeners:        []ListenerView{{Name: "ada", Initial: "A"}, {Name: "bo", Initial: "B"}, {Name: "cy", Initial: "C"}},
		State:            player.State{VoiceChannelID: "c1"},
	}
	var buf strings.Builder
	if err := tmpl.ExecuteTemplate(&buf, "panel-header", panel); err != nil {
		t.Fatalf("render panel-header: %v", err)
	}
	for _, want := range []string{"in #lounge", "3 listening", `hx-post="/g/123/leave"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("panel-header missing %q, got: %s", want, buf.String())
		}
	}

	panel.State.VoiceChannelID = ""
	buf.Reset()
	if err := tmpl.ExecuteTemplate(&buf, "panel-header", panel); err != nil {
		t.Fatalf("render panel-header: %v", err)
	}
	if !strings.Contains(buf.String(), "Join my channel") || strings.Contains(buf.String(), "listening") {
		t.Errorf("disconnected panel-header should offer Join and no listeners, got: %s", buf.String())
	}
}

func TestQueueTotal(t *testing.T) {
	cases := []struct {
		lengths []time.Duration
		want    string
	}{
		{nil, ""},
		{[]time.Duration{20 * time.Second}, "<1m"},
		{[]time.Duration{3*time.Minute + 40*time.Second, 4 * time.Minute}, "8m"},
		{[]time.Duration{48 * time.Minute, 55*time.Minute + 40*time.Second, 3 * time.Minute, 3*time.Minute + 22*time.Second, -time.Second}, "1h 50m"},
	}
	for _, tc := range cases {
		var queue []*player.Track
		for _, d := range tc.lengths {
			queue = append(queue, &player.Track{Duration: d})
		}
		if got := (PanelData{State: player.State{Queue: queue}}).QueueTotal(); got != tc.want {
			t.Errorf("QueueTotal(%v) = %q, want %q", tc.lengths, got, tc.want)
		}
	}
}

func TestHeaderKeyTracksListeners(t *testing.T) {
	base := PanelData{State: player.State{VoiceChannelID: "c1"}, VoiceChannelName: "lounge", Listeners: []ListenerView{{Name: "ada"}}}
	joined := base
	joined.Listeners = append([]ListenerView{{Name: "bo"}}, base.Listeners...)
	if headerKey(base) == headerKey(joined) {
		t.Error("headerKey did not change when someone joined the channel")
	}
	moved := base
	moved.State.VoiceChannelID = "c2"
	if headerKey(base) == headerKey(moved) {
		t.Error("headerKey did not change when the bot moved channel")
	}
	same := base
	same.Listeners = []ListenerView{{Name: "ada"}}
	if headerKey(base) != headerKey(same) {
		t.Error("headerKey changed although nothing shown did")
	}
}

func TestListenerAvatarURLPassesAvatarProxy(t *testing.T) {
	url := discordAvatarURL("115912935561363457", "a_0123abcd")
	if !discordAvatarURLPattern.MatchString(url) {
		t.Fatalf("listener avatar URL %q would be rejected by /avatar", url)
	}
}

func TestInitial(t *testing.T) {
	for in, want := range map[string]string{"alfred": "A", "Öland": "Ö", "": "?"} {
		if got := initial(in); got != want {
			t.Errorf("initial(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDayLabel(t *testing.T) {
	loc := time.FixedZone("test", 3600)
	today := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	cases := []struct {
		day  time.Time
		want string
	}{
		{today, "Today · Tue 1 Dec"},
		{today.AddDate(0, 0, -1), "Yesterday · Mon 30 Nov"},
		{today.AddDate(0, 0, -3), "Sat 28 Nov"},
		{time.Date(2025, 12, 31, 0, 0, 0, 0, loc), "Wed 31 Dec 2025"},
	}
	for _, tc := range cases {
		if got := dayLabel(tc.day, today); got != tc.want {
			t.Errorf("dayLabel(%s) = %q, want %q", tc.day.Format("2006-01-02"), got, tc.want)
		}
	}
}
