// Package bot wires noctune into Discord: it registers slash commands and
// turns each interaction into calls against the shared player.Manager, the
// same one internal/api drives from the web GUI.
package bot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	discordrest "github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"
	"github.com/thomas-vilte/dave-go/session"

	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/player"
	"github.com/krezh/noctune/internal/resolve"
	"github.com/krezh/noctune/internal/youtube"
)

var voiceStatusEndpoint = discordrest.NewEndpoint(http.MethodPut, "/channels/{channel.id}/voice-status")

type Bot struct {
	Client   *bot.Client
	players  *player.Manager
	resolver *resolve.Resolver
	cfg      *config.Config

	watchMu       sync.Mutex
	watchedGuilds map[string]struct{}
	watchCtx      context.Context
	watchCancel   context.CancelFunc
	watchWG       sync.WaitGroup
	closed        bool

	stateMu         sync.Mutex
	activeTracks    map[string]*player.Track
	presenceGuildID string
	presenceSignal  chan struct{}

	statusMu      sync.Mutex
	pendingStatus map[string]string
	statusSignal  chan struct{}
}

// NewClient creates the underlying disgo bot.Client with the intents and
// DAVE (E2EE) session backend noctune needs. It's split out from New so
// callers can build player.Manager (which itself needs the client) before
// wiring the bot.
func NewClient(cfg *config.Config) (*bot.Client, error) {
	client, err := disgo.New(cfg.DiscordBotToken,
		bot.WithGatewayConfigOpts(
			gateway.WithIntents(gateway.IntentGuilds, gateway.IntentGuildVoiceStates),
		),
		bot.WithVoiceManagerConfigOpts(
			voice.WithDaveSessionCreateFunc(session.CreateFunc()),
		),
		bot.WithCacheConfigOpts(
			cache.WithCaches(cache.FlagGuilds, cache.FlagChannels, cache.FlagVoiceStates, cache.FlagMembers),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create discord client: %w", err)
	}
	return client, nil
}

func New(cfg *config.Config, client *bot.Client, players *player.Manager, resolver *resolve.Resolver) *Bot {
	watchCtx, watchCancel := context.WithCancel(context.Background())
	b := &Bot{
		Client:         client,
		players:        players,
		resolver:       resolver,
		cfg:            cfg,
		watchedGuilds:  make(map[string]struct{}),
		watchCtx:       watchCtx,
		watchCancel:    watchCancel,
		activeTracks:   make(map[string]*player.Track),
		presenceSignal: make(chan struct{}, 1),
		pendingStatus:  make(map[string]string),
		statusSignal:   make(chan struct{}, 1),
	}
	client.EventManager.AddEventListeners(&events.ListenerAdapter{
		OnReady:                         b.onReady,
		OnGuildReady:                    b.onGuildReady,
		OnGuildJoin:                     b.onGuildJoin,
		OnGuildVoiceStateUpdate:         b.onVoiceStateUpdate,
		OnApplicationCommandInteraction: b.onInteraction,
	})
	b.watchWG.Add(2)
	go b.runPresence()
	go b.runVoiceStatuses()
	return b
}

func (b *Bot) Open() error {
	return b.OpenContext(context.Background())
}

func (b *Bot) OpenContext(ctx context.Context) error {
	return b.Client.OpenGateway(ctx)
}

func (b *Bot) Close() error {
	return b.CloseContext(context.Background())
}

func (b *Bot) CloseContext(ctx context.Context) error {
	b.watchMu.Lock()
	if !b.closed {
		b.closed = true
		b.watchCancel()
	}
	b.watchMu.Unlock()
	if b.Client != nil {
		b.Client.Close(ctx)
	}

	done := make(chan struct{})
	go func() {
		b.watchWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Bot) onReady(event *events.Ready) {
	log.Printf("noctune: logged in as %s", event.User.Username)
	commands := commandDefinitions()
	var err error
	if b.cfg.DiscordTestGuildID != "" {
		guildID, perr := snowflake.Parse(b.cfg.DiscordTestGuildID)
		if perr != nil {
			log.Printf("noctune: register slash commands: %v", perr)
			return
		}
		_, err = event.Client().Rest.SetGuildCommands(event.Client().ApplicationID, guildID, commands)
	} else {
		_, err = event.Client().Rest.SetGlobalCommands(event.Client().ApplicationID, commands)
	}
	if err != nil {
		log.Printf("noctune: register slash commands: %v", err)
	}
}

// onVoiceStateUpdate tells the player when someone moves or disconnects the
// bot itself.
func (b *Bot) onVoiceStateUpdate(event *events.GuildVoiceStateUpdate) {
	if event.VoiceState.UserID != b.Client.ID() {
		return
	}
	gp, ok := b.players.Lookup(event.VoiceState.GuildID.String())
	if !ok {
		return
	}
	if event.VoiceState.ChannelID == nil {
		gp.VoiceDisconnected()
	} else {
		gp.VoiceMoved(event.VoiceState.ChannelID.String())
	}
}

func (b *Bot) onGuildJoin(event *events.GuildJoin) {
	go b.watchGuild(event.GuildID.String())
}

// onGuildReady starts mirroring a guild's playback to Discord and picks up
// what was playing before the last restart: it rejoins the saved voice
// channel if anyone is still listening there, and continues any searches or
// playlists that were still loading.
func (b *Bot) onGuildReady(event *events.GuildReady) {
	guildID := event.GuildID.String()
	go b.watchGuild(guildID)
	gp, err := b.players.Get(guildID)
	if err != nil {
		return
	}
	channelID := gp.TakeRestoreChannel()
	loads := gp.BeginRestoredLoads(context.Background())
	if channelID == "" && len(loads) == 0 {
		return
	}
	join := channelID != "" && b.hasListeners(event.GuildID, channelID)
	go func() {
		if join {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err := gp.Join(ctx, channelID)
			cancel()
			if err != nil {
				log.Printf("noctune: rejoin voice channel in guild %s: %v", guildID, err)
			} else {
				log.Printf("noctune: resumed playback in guild %s", guildID)
			}
		}
		for _, l := range loads {
			if err := b.resolver.Run(l, nil).Err; err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("noctune: resume loading %q: %v", l.Spec().Query, err)
			}
		}
	}()
}

func (b *Bot) hasListeners(guildID snowflake.ID, channelID string) bool {
	self := b.Client.ID()
	for vs := range b.Client.Caches.VoiceStates(guildID) {
		if vs.ChannelID == nil || vs.ChannelID.String() != channelID || vs.UserID == self {
			continue
		}
		if m, ok := b.Client.Caches.Member(guildID, vs.UserID); ok && m.User.Bot {
			continue
		}
		return true
	}
	return false
}

func (b *Bot) onInteraction(event *events.ApplicationCommandInteractionCreate) {
	if event.GuildID() == nil || event.Member() == nil {
		b.reply(event, "noctune only works inside a server.")
		return
	}
	guildID := event.GuildID().String()

	data := event.SlashCommandInteractionData()
	switch data.CommandName() {
	case "play":
		b.handlePlay(event, guildID, data)
	case "playnext":
		b.handlePlayNext(event, guildID, data)
	case "skip":
		b.handleSkip(event, guildID)
	case "pause":
		b.handlePause(event, guildID)
	case "resume":
		b.handleResume(event, guildID)
	case "stop":
		b.handleStop(event, guildID)
	case "leave":
		b.handleLeave(event, guildID)
	case "queue":
		b.handleQueue(event, guildID)
	case "nowplaying":
		b.handleNowPlaying(event, guildID)
	case "volume":
		b.handleVolume(event, guildID, data)
	case "loop":
		b.handleLoop(event, guildID, data)
	}
}
func (b *Bot) interactionPlayer(event *events.ApplicationCommandInteractionCreate, guildID string) (*player.GuildPlayer, bool) {
	gp, err := b.players.Get(guildID)
	if err != nil {
		b.reply(event, "noctune is shutting down.")
		return nil, false
	}
	return gp, true
}

func (b *Bot) controlPlayer(event *events.ApplicationCommandInteractionCreate, guildID string) (*player.GuildPlayer, bool) {
	gp, ok := b.interactionPlayer(event, guildID)
	if !ok {
		return nil, false
	}
	botChannelID := gp.Snapshot().VoiceChannelID
	if botChannelID == "" {
		b.reply(event, "noctune isn't connected to a voice channel here.")
		return nil, false
	}
	vs, ok := b.Client.Caches.VoiceState(*event.GuildID(), event.User().ID)
	if !ok || vs.ChannelID == nil || vs.ChannelID.String() != botChannelID {
		b.reply(event, "Join the voice channel noctune is in to control playback.")
		return nil, false
	}
	return gp, true
}

func (b *Bot) handlePlay(event *events.ApplicationCommandInteractionCreate, guildID string, data discord.SlashCommandInteractionData) {
	query := data.String("query")
	playNext := data.Bool("next")
	started := time.Now()

	if err := event.DeferCreateMessage(false); err != nil {
		log.Printf("noctune: defer /play response: %v", err)
		return
	}

	vs, ok := b.Client.Caches.VoiceState(*event.GuildID(), event.User().ID)
	if !ok || vs.ChannelID == nil {
		b.followup(event, "Join a voice channel first.")
		return
	}

	channelID := vs.ChannelID.String()
	gp, err := b.players.Get(guildID)
	if err != nil {
		b.followup(event, "noctune is shutting down.")
		return
	}

	// Run blocking work (voice join + resolve) off the event-dispatch goroutine.
	// conn.Open waits for gateway events (voice state update, voice server
	// update) that can never arrive if we block the event loop.
	go func() {
		joinCtx, joinCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer joinCancel()
		if err := gp.Summon(joinCtx, channelID); errors.Is(err, player.ErrInOtherChannel) {
			b.followup(event, "Join the voice channel noctune is in to queue tracks.")
			return
		} else if err != nil {
			b.followup(event, fmt.Sprintf("Couldn't join your voice channel: %v", err))
			return
		}

		// AvatarURL, not EffectiveAvatarURL: a user with no custom avatar set
		// falls back to a differently-shaped Discord "default avatar" CDN
		// URL that discordAvatarURLPattern (avatarcache.go) doesn't match,
		// since only real per-user avatar URLs are ever worth caching. nil
		// here just means no avatar shown, same as the web session path.
		var avatarURL string
		if u := event.User().AvatarURL(); u != nil {
			avatarURL = *u
		}
		l, ok := gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), player.LoadSpec{
			Query:                query,
			RequestedBy:          event.User().Username,
			RequestedByAvatarURL: avatarURL,
			PlayNext:             playNext,
			Multi:                resolve.IsMultiTrack(query),
		})
		if !ok {
			b.followup(event, "Playback was stopped before the search started.")
			return
		}
		dest := "queue"
		if playNext {
			dest = "play next"
		}
		decorate := func(embed discord.Embed) discord.Embed {
			if avatarURL != "" {
				embed = embed.WithAuthorIcon(avatarURL)
			}
			if link := b.webGUILink(guildID); link != "" {
				embed = embed.AddField("Web", "[Open noctune]("+link+")", true)
			}
			return embed
		}

		// Finding every track of a long playlist can outlast the interaction
		// token, so a playlist is confirmed as soon as its first track is in
		// and that message gets the final count if there is still time.
		var progressID snowflake.ID
		var onFirst func(*player.Track)
		if l.Spec().Multi {
			onFirst = func(first *player.Track) {
				progressID = b.followupEmbed(event, decorate(playlistEmbed("Adding playlist to "+dest, first)))
			}
		}
		res := b.resolver.Run(l, onFirst)
		canceled := errors.Is(res.Err, context.Canceled)
		if res.Count == 0 {
			switch {
			case canceled:
				b.followup(event, "Search canceled.")
			case res.EnqueueErr != nil:
				b.followup(event, res.EnqueueErr.Error())
			case errors.Is(res.Err, youtube.ErrAgeRestricted):
				b.followup(event, "YouTube won't play that without an age-verified account: it's age-restricted.")
			default:
				b.followup(event, fmt.Sprintf("Couldn't find anything for %q.", query))
			}
			return
		}

		var embed discord.Embed
		if res.Count == 1 && !canceled {
			embed = trackEmbed(res.First).WithAuthorName("Added to " + dest)
		} else {
			embed = playlistEmbed(playlistLabel(res.Count, dest, res.Err), res.First)
		}
		embed = decorate(embed)
		switch {
		case time.Since(started) > interactionTokenLife:
		case progressID != 0:
			b.updateFollowupEmbed(event, progressID, embed)
		default:
			b.followupEmbed(event, embed)
		}
	}()
}

// interactionTokenLife is how long an interaction can be answered. Discord
// allows 15 minutes; the margin covers the request itself.
const interactionTokenLife = 14*time.Minute + 30*time.Second

func playlistLabel(count int, dest string, err error) string {
	noun := "tracks"
	if count == 1 {
		noun = "track"
	}
	label := fmt.Sprintf("Added %d %s to %s", count, noun, dest)
	switch {
	case errors.Is(err, context.Canceled):
		label += " (stopped early)"
	case err != nil:
		label += " (some tracks skipped)"
	}
	return label
}

// playlistEmbed shows a playlist's first track, without the album and length
// that would only describe that one track.
func playlistEmbed(label string, first *player.Track) discord.Embed {
	return trackEmbed(&player.Track{
		Title:       first.Title,
		Artist:      first.Artist,
		SourceURL:   first.SourceURL,
		ArtworkURL:  first.ArtworkURL,
		RequestedBy: first.RequestedBy,
	}).WithAuthorName(label)
}

// webGUILink returns the web GUI's URL for a guild, or "" if
// WEB_PUBLIC_URL isn't configured.
func (b *Bot) webGUILink(guildID string) string {
	if b.cfg.WebPublicURL == "" {
		return ""
	}
	return strings.TrimRight(b.cfg.WebPublicURL, "/") + "/g/" + guildID
}

func (b *Bot) handlePlayNext(event *events.ApplicationCommandInteractionCreate, guildID string, data discord.SlashCommandInteractionData) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	pos := data.Int("position")
	queue := gp.Snapshot().Queue
	if pos < 1 || pos > len(queue) {
		b.reply(event, fmt.Sprintf("There's no track #%d in the queue.", pos))
		return
	}
	t := queue[pos-1]
	if err := gp.PlayNext(t.ID); err != nil {
		b.reply(event, err.Error())
		return
	}
	b.replyEmbed(event, trackEmbed(t).WithAuthorName("Playing next"))
}

func (b *Bot) handleSkip(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	msg := "Skipped."
	if err := gp.Skip(); err != nil {
		msg = err.Error()
	}
	b.reply(event, msg)
}

func (b *Bot) handlePause(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	msg := "Paused."
	if err := gp.Pause(); err != nil {
		msg = err.Error()
	}
	b.reply(event, msg)
}

func (b *Bot) handleResume(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	msg := "Resumed."
	if err := gp.Resume(); err != nil {
		msg = err.Error()
	}
	b.reply(event, msg)
}

func (b *Bot) handleStop(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	_ = gp.Stop()
	b.reply(event, "Stopped and cleared the queue.")
}

func (b *Bot) handleLeave(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	_ = gp.Leave()
	b.reply(event, "Left the voice channel.")
}

func (b *Bot) handleQueue(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.interactionPlayer(event, guildID)
	if !ok {
		return
	}
	st := gp.Snapshot()
	e := discord.NewEmbed().WithColor(embedColor).WithTitle("Queue")
	var sb strings.Builder
	if st.Current != nil {
		if link := st.Current.URL(); link != "" {
			fmt.Fprintf(&sb, "**Now playing:** [%s](%s) — %s\n\n", st.Current.Title, link, st.Current.Artist)
		} else {
			fmt.Fprintf(&sb, "**Now playing:** %s — %s\n\n", st.Current.Title, st.Current.Artist)
		}
		if st.Current.ArtworkURL != "" {
			e = e.WithThumbnail(st.Current.ArtworkURL)
		}
	} else {
		sb.WriteString("Nothing is playing.\n\n")
	}
	if len(st.Queue) == 0 {
		sb.WriteString("Queue is empty.")
	} else {
		sb.WriteString("**Up next:**\n")
		n := min(len(st.Queue), 10)
		for idx, t := range st.Queue[:n] {
			if link := t.URL(); link != "" {
				fmt.Fprintf(&sb, "%d. [%s](%s) — %s\n", idx+1, t.Title, link, t.Artist)
			} else {
				fmt.Fprintf(&sb, "%d. %s — %s\n", idx+1, t.Title, t.Artist)
			}
		}
		if len(st.Queue) > n {
			fmt.Fprintf(&sb, "…and %d more", len(st.Queue)-n)
		}
	}
	b.replyEmbed(event, e.WithDescription(sb.String()))
}

func (b *Bot) handleNowPlaying(event *events.ApplicationCommandInteractionCreate, guildID string) {
	gp, ok := b.interactionPlayer(event, guildID)
	if !ok {
		return
	}
	st := gp.Snapshot()
	if st.Current == nil {
		b.reply(event, "Nothing is playing.")
		return
	}
	t := st.Current
	e := trackEmbed(t).WithAuthorName("Now Playing")
	if t.Duration > 0 && st.Position > 0 {
		pos := fmtDuration(st.Position.Round(time.Second)) + " / " + fmtDuration(t.Duration)
		e = e.WithField(0, "Duration", pos, true)
	}
	e = e.AddField("Status", string(st.Status), true).
		AddField("Volume", fmt.Sprintf("%d%%", st.Volume), true)
	b.replyEmbed(event, e)
}

func (b *Bot) handleVolume(event *events.ApplicationCommandInteractionCreate, guildID string, data discord.SlashCommandInteractionData) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	level := data.Int("level")
	if err := gp.SetVolume(level); err != nil {
		b.reply(event, err.Error())
		return
	}
	b.reply(event, fmt.Sprintf("Volume set to %d%%.", level))
}

func (b *Bot) handleLoop(event *events.ApplicationCommandInteractionCreate, guildID string, data discord.SlashCommandInteractionData) {
	gp, ok := b.controlPlayer(event, guildID)
	if !ok {
		return
	}
	mode := player.LoopMode(data.String("mode"))
	gp.SetLoop(mode)
	b.reply(event, fmt.Sprintf("Loop mode: %s", mode))
}

// watchGuild feeds guild state into the shared Discord status coordinators.
func (b *Bot) watchGuild(guildID string) {
	b.watchMu.Lock()
	if b.closed {
		b.watchMu.Unlock()
		return
	}
	if _, ok := b.watchedGuilds[guildID]; ok {
		b.watchMu.Unlock()
		return
	}
	b.watchedGuilds[guildID] = struct{}{}
	b.watchWG.Add(1)
	b.watchMu.Unlock()
	defer b.watchWG.Done()

	gp, err := b.players.Get(guildID)
	if err != nil {
		return
	}
	ch, cancel := gp.Subscribe()
	defer cancel()

	var lastChannelID, lastStatus string
	apply := func(state player.State) {
		channelID := state.VoiceChannelID
		status := ""
		if state.Status == player.StatusPlaying {
			status = "Jammin"
		}
		if lastChannelID != "" && lastChannelID != channelID {
			b.queueVoiceStatus(lastChannelID, "")
		}
		if channelID != "" && (channelID != lastChannelID || status != lastStatus) {
			b.queueVoiceStatus(channelID, status)
		}
		lastChannelID, lastStatus = channelID, status
		b.queuePresence(guildID, state)
	}

	apply(gp.Snapshot())
	for {
		select {
		case state, ok := <-ch:
			if !ok {
				return
			}
			apply(state)
		case <-b.watchCtx.Done():
			return
		}
	}
}

func (b *Bot) queuePresence(guildID string, state player.State) {
	b.stateMu.Lock()
	if state.Status == player.StatusPlaying && state.Current != nil {
		b.activeTracks[guildID] = state.Current
	} else {
		delete(b.activeTracks, guildID)
	}
	if _, ok := b.activeTracks[b.presenceGuildID]; !ok {
		b.presenceGuildID = ""
		for candidate := range b.activeTracks {
			if b.presenceGuildID == "" || candidate < b.presenceGuildID {
				b.presenceGuildID = candidate
			}
		}
	}
	b.stateMu.Unlock()
	select {
	case b.presenceSignal <- struct{}{}:
	default:
	}
}

func (b *Bot) desiredPresence() (*player.Track, string) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	track := b.activeTracks[b.presenceGuildID]
	if track == nil {
		return nil, ""
	}
	return track, b.presenceGuildID + ":" + track.ID
}

func (b *Bot) runPresence() {
	defer b.watchWG.Done()
	var lastKey string
	var initialized bool
	for {
		select {
		case <-b.presenceSignal:
			track, key := b.desiredPresence()
			if initialized && key == lastKey {
				continue
			}
			if track == nil {
				b.clearPresence()
			} else {
				b.setPresence(track)
			}
			lastKey, initialized = key, true
		case <-b.watchCtx.Done():
			return
		}
	}
}

func (b *Bot) queueVoiceStatus(channelID, status string) {
	b.statusMu.Lock()
	b.pendingStatus[channelID] = status
	b.statusMu.Unlock()
	select {
	case b.statusSignal <- struct{}{}:
	default:
	}
}

func (b *Bot) runVoiceStatuses() {
	defer b.watchWG.Done()
	for {
		select {
		case <-b.statusSignal:
		case <-b.watchCtx.Done():
			return
		}
		for {
			var channelID, status string
			b.statusMu.Lock()
			for channelID, status = range b.pendingStatus {
				delete(b.pendingStatus, channelID)
				break
			}
			b.statusMu.Unlock()
			if channelID == "" {
				break
			}
			b.setVoiceChannelStatus(channelID, status)
		}
	}
}

func (b *Bot) setVoiceChannelStatus(channelID, status string) {
	chID, err := snowflake.Parse(channelID)
	if err != nil {
		return
	}
	body := struct {
		Status string `json:"status"`
	}{Status: status}
	if err := b.Client.Rest.Do(voiceStatusEndpoint.Compile(nil, chID), body, nil); err != nil {
		log.Printf("noctune: set voice channel status: %v", err)
	}
}

func (b *Bot) setPresence(t *player.Track) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := t.Title
	if t.Artist != "" {
		name = t.Artist + " — " + t.Title
	}
	if err := b.Client.SetPresence(ctx, gateway.WithListeningActivity(name)); err != nil {
		log.Printf("noctune: set presence: %v", err)
	}
}

func (b *Bot) clearPresence() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Client.SetPresence(ctx); err != nil {
		log.Printf("noctune: clear presence: %v", err)
	}
}

const embedColor = 0x5865F2

func fmtDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func trackEmbed(t *player.Track) discord.Embed {
	desc := t.Artist
	if t.Album != "" && t.Album != t.Artist && t.Album != t.Title {
		desc += " — " + t.Album
	}
	e := discord.NewEmbed().
		WithColor(embedColor).
		WithTitle(t.Title).
		WithDescription(desc)
	if t.SourceURL != "" {
		e = e.WithURL(t.SourceURL)
	}
	if t.ArtworkURL != "" {
		e = e.WithThumbnail(t.ArtworkURL)
	}
	if t.Duration > 0 {
		e = e.AddField("Duration", fmtDuration(t.Duration), true)
	}
	if t.RequestedBy != "" {
		e = e.AddField("Requested by", t.RequestedBy, true)
	}
	return e
}

func (b *Bot) reply(event *events.ApplicationCommandInteractionCreate, content string) {
	if err := event.CreateMessage(discord.NewMessageCreate().WithContent(content)); err != nil {
		log.Printf("noctune: respond to interaction: %v", err)
	}
}

func (b *Bot) replyEmbed(event *events.ApplicationCommandInteractionCreate, embed discord.Embed) {
	if err := event.CreateMessage(discord.NewMessageCreate().AddEmbeds(embed)); err != nil {
		log.Printf("noctune: respond to interaction: %v", err)
	}
}

func (b *Bot) followup(event *events.ApplicationCommandInteractionCreate, content string) {
	if _, err := event.Client().Rest.CreateFollowupMessage(event.ApplicationID(), event.Token(), discord.NewMessageCreate().WithContent(content)); err != nil {
		log.Printf("noctune: followup message: %v", err)
	}
}

// followupEmbed returns the new message's ID, or 0 if sending failed.
func (b *Bot) followupEmbed(event *events.ApplicationCommandInteractionCreate, embed discord.Embed) snowflake.ID {
	message, err := event.Client().Rest.CreateFollowupMessage(event.ApplicationID(), event.Token(), discord.NewMessageCreate().AddEmbeds(embed))
	if err != nil {
		log.Printf("noctune: followup message: %v", err)
		return 0
	}
	return message.ID
}

func (b *Bot) updateFollowupEmbed(event *events.ApplicationCommandInteractionCreate, messageID snowflake.ID, embed discord.Embed) {
	if _, err := event.Client().Rest.UpdateFollowupMessage(event.ApplicationID(), event.Token(), messageID, discord.NewMessageUpdate().WithEmbeds(embed)); err != nil {
		log.Printf("noctune: update followup message: %v", err)
	}
}

func commandDefinitions() []discord.ApplicationCommandCreate {
	return []discord.ApplicationCommandCreate{
		discord.SlashCommandCreate{
			Name:        "play",
			Description: "Queue a search, a YouTube link, or a Spotify track/album/playlist link",
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionString{
					Name:        "query",
					Description: "Search text, YouTube URL, or Spotify link",
					Required:    true,
				},
				discord.ApplicationCommandOptionBool{
					Name:        "next",
					Description: "Play right after the current track instead of waiting your turn",
				},
			},
		},
		discord.SlashCommandCreate{
			Name:        "playnext",
			Description: "Move a queued track to play next",
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionInt{
					Name:        "position",
					Description: "Track number as shown in /queue",
					Required:    true,
					MinValue:    &positionMin,
				},
			},
		},
		discord.SlashCommandCreate{Name: "skip", Description: "Skip the current track"},
		discord.SlashCommandCreate{Name: "pause", Description: "Pause playback"},
		discord.SlashCommandCreate{Name: "resume", Description: "Resume playback"},
		discord.SlashCommandCreate{Name: "stop", Description: "Stop playback and clear the queue"},
		discord.SlashCommandCreate{Name: "leave", Description: "Leave the voice channel"},
		discord.SlashCommandCreate{Name: "queue", Description: "Show the current queue"},
		discord.SlashCommandCreate{Name: "nowplaying", Description: "Show the currently playing track"},
		discord.SlashCommandCreate{
			Name:        "volume",
			Description: "Set playback volume",
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionInt{
					Name:        "level",
					Description: "0-100, 100 is normal",
					Required:    true,
					MinValue:    &volumeMin,
					MaxValue:    &volumeMax,
				},
			},
		},
		discord.SlashCommandCreate{
			Name:        "loop",
			Description: "Set loop mode",
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionString{
					Name:        "mode",
					Description: "off, track, or queue",
					Required:    true,
					Choices: []discord.ApplicationCommandOptionChoiceString{
						{Name: "off", Value: string(player.LoopOff)},
						{Name: "track", Value: string(player.LoopTrack)},
						{Name: "queue", Value: string(player.LoopQueue)},
					},
				},
			},
		},
	}
}

var volumeMin, volumeMax = 0, 100

var positionMin = 1
