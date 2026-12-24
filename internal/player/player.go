// Package player owns per-guild playback state and drives tracks through the
// audio pipeline. Playback history is persisted; active playback state is not.
package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/bot"
	voiceapi "github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/audio"
	"github.com/krezh/noctune/internal/config"
)

type Source string

const (
	SourceYouTube Source = "youtube"
	SourceSpotify Source = "spotify"
)

type Status string

const (
	StatusIdle    Status = "idle"
	StatusLoading Status = "loading"
	StatusPlaying Status = "playing"
	StatusPaused  Status = "paused"
)

type LoopMode string

const (
	LoopOff   LoopMode = "off"
	LoopTrack LoopMode = "track"
	LoopQueue LoopMode = "queue"
)

var trackIDCounter atomic.Uint64

// Track is a queued or playing item. WatchURL is the stable YouTube watch
// URL used to resolve a fresh, playable stream just before playback —
// direct stream URLs from yt-dlp expire, so they are never stored here.
type Track struct {
	ID                   string
	Title                string
	Artist               string
	Album                string
	ArtworkURL           string
	Duration             time.Duration
	WatchURL             string
	SourceURL            string
	Source               Source
	RequestedBy          string
	RequestedByAvatarURL string

	startAt     time.Duration
	startPaused bool
	resumed     bool
}

func NewTrack(title, artist, album, artworkURL, watchURL, sourceURL string, duration time.Duration, source Source, requestedBy, requestedByAvatarURL string) *Track {
	return &Track{
		ID:                   fmt.Sprintf("t%d", trackIDCounter.Add(1)),
		Title:                title,
		Artist:               artist,
		Album:                album,
		ArtworkURL:           artworkURL,
		Duration:             duration,
		WatchURL:             watchURL,
		SourceURL:            sourceURL,
		Source:               source,
		RequestedBy:          requestedBy,
		RequestedByAvatarURL: requestedByAvatarURL,
	}
}

// URL returns the track's public link (SourceURL, falling back to WatchURL).
func (t *Track) URL() string {
	if t == nil {
		return ""
	}
	if t.SourceURL != "" {
		return t.SourceURL
	}
	return t.WatchURL
}

// StreamResolver opens a live, readable audio stream for a track's
// stable watch URL. Implemented by internal/youtube, backed by a yt-dlp
// subprocess piping its own fetch of the audio into the returned
// ReadCloser — deliberately not a resolved URL handed to ffmpeg, since
// YouTube's CDN URLs are locked to the client that resolved them and
// ffmpeg fetching one independently gets cut off mid-stream.
type StreamResolver interface {
	OpenStream(ctx context.Context, watchURL string) (io.ReadCloser, error)
}

type voiceConnection interface {
	Open(ctx context.Context, channelID snowflake.ID, selfMute, selfDeaf bool) error
	Close(ctx context.Context)
	SetOpusFrameProvider(provider voiceapi.OpusFrameProvider)
}

type playbackHandle interface {
	voiceapi.OpusFrameProvider
	Pause()
	Resume()
	Stop()
	SetVolume(int)
	Done() <-chan error
	Position() time.Duration
}

type State struct {
	GuildID         string
	VoiceChannelID  string
	Status          Status
	Volume          int
	Loop            LoopMode
	Current         *Track
	Position        time.Duration
	Queue           []*Track
	HistoryVersion  uint64
	LoadingPlaylist bool
}

type GuildPlayer struct {
	GuildID string

	createVoiceConn func(snowflake.ID) voiceConnection
	inVoice         func() bool // whether Discord has the bot in a voice channel
	resolver        StreamResolver
	cfg             *config.Config

	voiceMu          sync.Mutex
	mu               sync.Mutex
	voiceConn        voiceConnection
	voiceChannelID   string
	queue            []*Track
	current          *Track
	pendingPos       time.Duration
	pendingPaused    bool // the loading track will start paused
	historyStore     *historyStore
	historyVersion   uint64
	status           Status
	volume           int
	loop             LoopMode
	handle           playbackHandle
	skipped          playbackHandle // the handle Skip or PlayNow stopped
	trackCancel      context.CancelFunc
	playbackGen      uint64
	resolutionGen    uint64
	resolutionSeq    uint64
	resolutionCancel map[uint64]context.CancelFunc
	idleTimer        *time.Timer
	subs             map[chan State]struct{}
	loadingCount     int
	loads            map[uint64]*LoadSpec
	loadSeq          uint64
	restoredLoads    []LoadSpec
	restoreChannelID string
	closed           bool
	loopStarted      bool

	persistMu     sync.Mutex
	persistFrozen bool
	saveCh        chan struct{}

	startOnce    sync.Once
	stopLoopOnce sync.Once
	playSignal   chan struct{}
	stopLoopCh   chan struct{}
	loopDone     chan struct{}
}

type Manager struct {
	mu           sync.Mutex
	players      map[string]*GuildPlayer
	client       *bot.Client
	resolver     StreamResolver
	cfg          *config.Config
	historyStore *historyStore
	saved        map[string]savedGuild
	closed       bool
}

func NewManager(client *bot.Client, resolver StreamResolver, cfg *config.Config) (*Manager, error) {
	historyStore, err := openHistoryStore(cfg.CacheDir)
	if err != nil {
		return nil, err
	}
	saved, err := historyStore.loadGuilds()
	if err != nil {
		_ = historyStore.close()
		return nil, err
	}
	return &Manager{
		players:      make(map[string]*GuildPlayer),
		client:       client,
		resolver:     resolver,
		cfg:          cfg,
		historyStore: historyStore,
		saved:        saved,
	}, nil
}

var errManagerClosed = errors.New("player manager is closed")

// Lookup returns the player for a guild if one has been created.
func (m *Manager) Lookup(guildID string) (*GuildPlayer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	gp, ok := m.players[guildID]
	return gp, ok
}

// Get returns the player for a guild, creating it unless the manager is closed.
func (m *Manager) Get(guildID string) (*GuildPlayer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if gp, ok := m.players[guildID]; ok {
		return gp, nil
	}
	if m.closed {
		return nil, errManagerClosed
	}
	gp := &GuildPlayer{
		GuildID: guildID,
		createVoiceConn: func(guildID snowflake.ID) voiceConnection {
			return m.client.VoiceManager.CreateConn(guildID)
		},
		inVoice: func() bool {
			id, err := snowflake.Parse(guildID)
			if err != nil {
				return false
			}
			_, ok := m.client.Caches.VoiceState(id, m.client.ID())
			return ok
		},
		resolver:         m.resolver,
		cfg:              m.cfg,
		volume:           m.cfg.DefaultVolume,
		loop:             LoopOff,
		status:           StatusIdle,
		historyStore:     m.historyStore,
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
		saveCh:           make(chan struct{}, 1),
	}
	if s, ok := m.saved[guildID]; ok {
		gp.restore(s)
		delete(m.saved, guildID)
	}
	go gp.persistLoop()
	m.players[guildID] = gp
	return gp, nil
}

func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	players := make([]*GuildPlayer, 0, len(m.players))
	for _, gp := range m.players {
		players = append(players, gp)
	}
	m.mu.Unlock()

	// Save every guild before disconnecting any, which can use up ctx.
	for _, gp := range players {
		gp.freeze()
	}
	errs := make([]error, 0, len(players)+1)
	for _, gp := range players {
		if err := gp.close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("close guild %s player: %w", gp.GuildID, err))
		}
	}
	if err := m.historyStore.close(); err != nil {
		errs = append(errs, fmt.Errorf("close history database: %w", err))
	}
	return errors.Join(errs...)
}

// Join connects to channelID, moving there from any other channel.
func (gp *GuildPlayer) Join(ctx context.Context, channelID string) error {
	return gp.join(ctx, channelID, func() error { return nil })
}

// ErrInOtherChannel is what Summon returns when the bot is in use elsewhere.
var ErrInOtherChannel = errors.New("already in another voice channel")

// Summon joins channelID on behalf of a user sitting in it. Unlike Join it
// never pulls the bot out of another channel.
func (gp *GuildPlayer) Summon(ctx context.Context, channelID string) error {
	return gp.join(ctx, channelID, func() error {
		if gp.voiceConn != nil && gp.voiceChannelID != channelID {
			return ErrInOtherChannel
		}
		return nil
	})
}

var errRejoinAbandoned = errors.New("voice rejoin no longer wanted")

// rejoinOnce goes ahead only while the player is still disconnected and
// waiting to get back into channelID, so a Leave or a Join elsewhere in the
// meantime wins.
func (gp *GuildPlayer) rejoinOnce(ctx context.Context, channelID string) error {
	return gp.join(ctx, channelID, func() error {
		if gp.closed || gp.voiceConn != nil || gp.restoreChannelID != channelID {
			return errRejoinAbandoned
		}
		return nil
	})
}

// join connects to channelID unless check, called with gp.mu held once any
// other voice transition has finished, returns an error.
func (gp *GuildPlayer) join(ctx context.Context, channelID string, check func() error) error {
	if err := gp.lockVoiceTransition(ctx); err != nil {
		return err
	}
	defer gp.voiceMu.Unlock()

	gp.mu.Lock()
	if err := check(); err != nil {
		gp.mu.Unlock()
		return err
	}
	if gp.closed {
		gp.mu.Unlock()
		return fmt.Errorf("player is closed")
	}
	if gp.voiceConn != nil && gp.voiceChannelID == channelID {
		gp.mu.Unlock()
		return nil
	}
	gp.mu.Unlock()

	chID, err := snowflake.Parse(channelID)
	if err != nil {
		return fmt.Errorf("parse channel id: %w", err)
	}
	guildID, err := snowflake.Parse(gp.GuildID)
	if err != nil {
		return fmt.Errorf("parse guild id: %w", err)
	}

	conn := gp.createVoiceConn(guildID)
	if err := conn.Open(ctx, chID, false, true); err != nil {
		closeVoiceConnection(conn)
		return fmt.Errorf("join voice channel: %w", err)
	}

	gp.mu.Lock()
	if gp.closed {
		gp.mu.Unlock()
		closeVoiceConnection(conn)
		return fmt.Errorf("player is closed")
	}
	oldConn := gp.voiceConn
	gp.voiceConn = conn
	gp.voiceChannelID = channelID
	gp.restoreChannelID = ""
	gp.startOnce.Do(func() {
		gp.loopStarted = true
		go gp.playbackLoop()
	})
	gp.mu.Unlock()
	if oldConn != nil && oldConn != conn {
		closeVoiceConnection(oldConn)
	}
	gp.notify()
	select {
	case gp.playSignal <- struct{}{}:
	default:
	}
	return nil
}

const leaveTimeout = 10 * time.Second

func (gp *GuildPlayer) Leave() error {
	ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
	defer cancel()
	return gp.leave(ctx)
}

func (gp *GuildPlayer) leave(ctx context.Context) error {
	return gp.leaveIf(ctx, func() bool { return true })
}

// VoiceMoved records that someone moved the bot to another voice channel.
func (gp *GuildPlayer) VoiceMoved(channelID string) {
	gp.mu.Lock()
	moved := gp.voiceConn != nil && gp.voiceChannelID != channelID
	if moved {
		gp.voiceChannelID = channelID
	}
	gp.mu.Unlock()
	if moved {
		gp.notify()
	}
}

// VoiceDisconnected handles Discord reporting that the bot is no longer in
// a voice channel. It does nothing if the player left by itself. Leaving
// happens in the background because the caller is the event loop, which a
// Join in progress may be waiting on.
func (gp *GuildPlayer) VoiceDisconnected() {
	gp.mu.Lock()
	conn := gp.voiceConn
	gp.mu.Unlock()
	if conn != nil {
		go gp.leaveConn(conn)
	}
}

// leaveConn leaves unless conn has been replaced or dropped already.
func (gp *GuildPlayer) leaveConn(conn voiceConnection) {
	ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
	defer cancel()
	if err := gp.leaveIf(ctx, func() bool { return gp.voiceConn == conn }); err != nil {
		log.Printf("noctune: guild %s: leave after being disconnected: %v", gp.GuildID, err)
	}
}

// leaveIf leaves if cond, called with gp.mu held, still agrees by the time
// any other voice transition has finished.
func (gp *GuildPlayer) leaveIf(ctx context.Context, cond func() bool) error {
	if err := gp.lockVoiceTransition(ctx); err != nil {
		return err
	}
	defer gp.voiceMu.Unlock()

	gp.mu.Lock()
	if !cond() {
		gp.mu.Unlock()
		return nil
	}
	handle := gp.handle
	gp.handle = nil
	trackCancel := gp.trackCancel
	gp.trackCancel = nil
	gp.playbackGen++
	gp.cancelLoadsLocked()
	conn := gp.voiceConn
	gp.voiceConn = nil
	gp.voiceChannelID = ""
	gp.restoreChannelID = ""
	gp.queue = nil
	gp.current = nil
	gp.status = StatusIdle
	gp.mu.Unlock()

	if trackCancel != nil {
		trackCancel()
	}
	if handle != nil {
		handle.Stop()
	}
	if conn != nil {
		conn.Close(ctx)
	}
	gp.notify()
	return nil
}

func (gp *GuildPlayer) close(ctx context.Context) error {
	gp.freeze()
	gp.mu.Lock()
	gp.closed = true
	if gp.idleTimer != nil {
		gp.idleTimer.Stop()
		gp.idleTimer = nil
	}
	gp.mu.Unlock()
	gp.stopLoopOnce.Do(func() { close(gp.stopLoopCh) })

	if err := gp.leave(ctx); err != nil {
		return err
	}
	gp.mu.Lock()
	loopStarted := gp.loopStarted
	gp.mu.Unlock()
	if !loopStarted {
		return nil
	}
	select {
	case <-gp.loopDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (gp *GuildPlayer) lockVoiceTransition(ctx context.Context) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if gp.voiceMu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func closeVoiceConnection(conn voiceConnection) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn.Close(ctx)
}

func (gp *GuildPlayer) Enqueue(track *Track) error {
	gp.mu.Lock()
	err := gp.enqueueLocked(track)
	gp.mu.Unlock()
	if err != nil {
		return err
	}
	gp.notify()

	select {
	case gp.playSignal <- struct{}{}:
	default:
	}
	return nil
}

func (gp *GuildPlayer) checkCapacityLocked() error {
	if gp.closed {
		return fmt.Errorf("player is closed")
	}
	if len(gp.queue) >= gp.cfg.MaxQueueSize {
		return fmt.Errorf("queue is full (max %d)", gp.cfg.MaxQueueSize)
	}
	return nil
}

func (gp *GuildPlayer) enqueueLocked(track *Track) error {
	if err := gp.checkCapacityLocked(); err != nil {
		return err
	}
	gp.queue = slices.Insert(gp.queue, fairInsertIndex(gp.current, gp.queue, track.RequestedBy), track)
	return nil
}

// fairInsertIndex returns where a new track from requester belongs so that
// requesters take turns: it goes after requester's last queued track, ahead
// of the first track whose requester already had a turn since then.
func fairInsertIndex(current *Track, queue []*Track, requester string) int {
	start := 0
	for i, t := range slices.Backward(queue) {
		if t.RequestedBy == requester {
			start = i + 1
			break
		}
	}
	seen := make(map[string]struct{})
	if start == 0 && current != nil && current.RequestedBy != requester {
		seen[current.RequestedBy] = struct{}{}
	}
	for i := start; i < len(queue); i++ {
		who := queue[i].RequestedBy
		if _, ok := seen[who]; ok {
			return i
		}
		seen[who] = struct{}{}
	}
	return len(queue)
}

func (gp *GuildPlayer) addHistory(track *Track) {
	if err := gp.historyStore.append(gp.GuildID, track); err != nil {
		log.Printf("noctune: persist history for guild %s: %v", gp.GuildID, err)
		return
	}
	gp.mu.Lock()
	gp.historyVersion++
	gp.mu.Unlock()
}

// History returns one page of this guild's persisted playback history.
func (gp *GuildPlayer) History(q HistoryQuery) (HistoryPage, error) {
	return gp.historyStore.page(gp.GuildID, q)
}

// HistoryCount returns how many tracks started playing in [from, to).
func (gp *GuildPlayer) HistoryCount(from, to time.Time) (int64, error) {
	return gp.historyStore.count(gp.GuildID, from, to)
}

// Requeue enqueues a fresh copy of a persisted track for the new requester.
func (gp *GuildPlayer) Requeue(historyID, requestedBy, requestedByAvatarURL string) error {
	src, err := gp.historyStore.find(gp.GuildID, historyID)
	if err != nil {
		return err
	}
	track := NewTrack(src.Title, src.Artist, src.Album, src.ArtworkURL, src.WatchURL, src.SourceURL, src.Duration, src.Source, requestedBy, requestedByAvatarURL)
	return gp.Enqueue(track)
}

func (gp *GuildPlayer) Skip() error {
	gp.mu.Lock()
	handle := gp.handle
	gp.skipped = handle
	gp.mu.Unlock()
	if handle == nil {
		return fmt.Errorf("nothing is playing")
	}
	handle.Stop()
	return nil
}

func (gp *GuildPlayer) moveToFrontLocked(id string) error {
	for i, t := range gp.queue {
		if t.ID == id {
			copy(gp.queue[1:i+1], gp.queue[:i])
			gp.queue[0] = t
			return nil
		}
	}
	return fmt.Errorf("track not found in queue")
}

// PlayNext moves a queued track to the front of the queue without
// interrupting the current one.
func (gp *GuildPlayer) PlayNext(id string) error {
	gp.mu.Lock()
	err := gp.moveToFrontLocked(id)
	gp.mu.Unlock()
	if err != nil {
		return err
	}
	gp.notify()
	return nil
}

// PlayNow moves a queued track to the front of the queue and skips the
// current one so playbackLoop picks it up next. Anything it jumped ahead
// of stays queued, just pushed back rather than dropped.
func (gp *GuildPlayer) PlayNow(id string) error {
	gp.mu.Lock()
	if err := gp.moveToFrontLocked(id); err != nil {
		gp.mu.Unlock()
		return err
	}
	handle := gp.handle
	gp.skipped = handle
	gp.mu.Unlock()
	gp.notify()

	if handle != nil {
		handle.Stop()
		return nil
	}
	select {
	case gp.playSignal <- struct{}{}:
	default:
	}
	return nil
}

func (gp *GuildPlayer) Pause() error {
	gp.mu.Lock()
	handle := gp.handle
	playbackGen := gp.playbackGen
	gp.mu.Unlock()
	if handle == nil {
		return fmt.Errorf("nothing is playing")
	}
	handle.Pause()
	gp.mu.Lock()
	if gp.handle != handle || gp.playbackGen != playbackGen {
		gp.mu.Unlock()
		return fmt.Errorf("track changed while pausing")
	}
	gp.status = StatusPaused
	gp.mu.Unlock()
	gp.notify()
	return nil
}

func (gp *GuildPlayer) Resume() error {
	gp.mu.Lock()
	handle := gp.handle
	playbackGen := gp.playbackGen
	gp.mu.Unlock()
	if handle == nil {
		return fmt.Errorf("nothing is playing")
	}
	handle.Resume()
	gp.mu.Lock()
	if gp.handle != handle || gp.playbackGen != playbackGen {
		gp.mu.Unlock()
		return fmt.Errorf("track changed while resuming")
	}
	gp.status = StatusPlaying
	gp.mu.Unlock()
	gp.notify()
	return nil
}

// Seek restarts the current track at pos. A paused track stays paused.
func (gp *GuildPlayer) Seek(pos time.Duration) error {
	gp.mu.Lock()
	handle := gp.handle
	track := gp.current
	if handle == nil || track == nil {
		gp.mu.Unlock()
		return fmt.Errorf("nothing is playing")
	}
	if track.Duration <= 0 {
		gp.mu.Unlock()
		return fmt.Errorf("this track has no known length to seek in")
	}
	pos = max(0, min(pos, track.Duration-time.Second))
	trackCancel := gp.trackCancel
	gp.handle = nil
	gp.trackCancel = nil
	gp.playbackGen++
	track.startAt = pos
	track.startPaused = gp.status == StatusPaused
	track.resumed = true
	gp.queue = append([]*Track{track}, gp.queue...)
	gp.status = StatusLoading
	gp.pendingPos = pos
	gp.mu.Unlock()
	if trackCancel != nil {
		trackCancel()
	}
	handle.Stop()
	gp.notify()
	return nil
}

// Stop clears the queue and stops the current track. It does not leave
// the voice channel; use Leave for that.
func (gp *GuildPlayer) Stop() error {
	gp.mu.Lock()
	handle := gp.handle
	gp.handle = nil
	trackCancel := gp.trackCancel
	gp.trackCancel = nil
	gp.playbackGen++
	gp.cancelLoadsLocked()
	gp.queue = nil
	gp.loop = LoopOff
	gp.mu.Unlock()
	if trackCancel != nil {
		trackCancel()
	}
	if handle != nil {
		handle.Stop()
	}
	gp.notify()
	return nil
}

// ResolutionGeneration identifies searches submitted since the most recent
// Stop, Clear or Leave. Workers discard a job when its generation is no longer current.
func (gp *GuildPlayer) ResolutionGeneration() uint64 {
	gp.mu.Lock()
	defer gp.mu.Unlock()
	return gp.resolutionGen
}

// BeginResolution registers cancellable work for generation. The returned
// finish function must be called when resolution ends.
func (gp *GuildPlayer) BeginResolution(parent context.Context, generation uint64) (context.Context, func(), bool) {
	gp.mu.Lock()
	if gp.closed || generation != gp.resolutionGen {
		gp.mu.Unlock()
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	gp.resolutionSeq++
	id := gp.resolutionSeq
	if gp.resolutionCancel == nil {
		gp.resolutionCancel = make(map[uint64]context.CancelFunc)
	}
	gp.resolutionCancel[id] = cancel
	gp.mu.Unlock()

	var once sync.Once
	finish := func() {
		once.Do(func() {
			cancel()
			gp.mu.Lock()
			delete(gp.resolutionCancel, id)
			gp.mu.Unlock()
		})
	}
	return ctx, finish, true
}

// cancelLoadsLocked cancels and forgets every search and playlist still
// loading, including those left over from before a restart.
func (gp *GuildPlayer) cancelLoadsLocked() {
	gp.resolutionGen++
	for _, cancel := range gp.resolutionCancel {
		cancel()
	}
	gp.resolutionCancel = make(map[uint64]context.CancelFunc)
	gp.loads = nil
	gp.restoredLoads = nil
	gp.loadingCount = 0
}

// SetVolume changes playback volume. A currently playing track's encoder
// is adjusted live over its azmq control socket — see audio.Handle.SetVolume.
func (gp *GuildPlayer) SetVolume(volume int) error {
	if volume < 0 || volume > 100 {
		return fmt.Errorf("volume must be between 0 and 100")
	}
	gp.mu.Lock()
	gp.volume = volume
	if gp.handle != nil {
		gp.handle.SetVolume(volume)
	}
	gp.mu.Unlock()
	gp.notify()
	return nil
}

func (gp *GuildPlayer) SetLoop(mode LoopMode) {
	gp.mu.Lock()
	gp.loop = mode
	gp.mu.Unlock()
	gp.notify()
}

func (gp *GuildPlayer) Remove(id string) error {
	gp.mu.Lock()
	idx := -1
	for i, t := range gp.queue {
		if t.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		gp.mu.Unlock()
		return fmt.Errorf("track not found in queue")
	}
	gp.queue = append(gp.queue[:idx], gp.queue[idx+1:]...)
	gp.mu.Unlock()
	gp.notify()
	return nil
}

// Shuffle randomises the order of the queued tracks.
func (gp *GuildPlayer) Shuffle() {
	gp.mu.Lock()
	rand.Shuffle(len(gp.queue), func(i, j int) { gp.queue[i], gp.queue[j] = gp.queue[j], gp.queue[i] })
	gp.mu.Unlock()
	gp.notify()
}

// Clear empties the queue and cancels the searches and playlists still
// loading into it. The current track keeps playing.
func (gp *GuildPlayer) Clear() {
	gp.mu.Lock()
	gp.queue = nil
	gp.cancelLoadsLocked()
	gp.mu.Unlock()
	gp.notify()
}

// Reorder replaces the queue order. ids must contain exactly the IDs
// currently in the queue, in the desired new order.
func (gp *GuildPlayer) Reorder(ids []string) error {
	gp.mu.Lock()
	if len(ids) != len(gp.queue) {
		gp.mu.Unlock()
		return fmt.Errorf("reorder must include all %d queued tracks, got %d", len(gp.queue), len(ids))
	}
	byID := make(map[string]*Track, len(gp.queue))
	for _, t := range gp.queue {
		byID[t.ID] = t
	}
	seen := make(map[string]struct{}, len(ids))
	newQueue := make([]*Track, 0, len(ids))
	for _, id := range ids {
		t, ok := byID[id]
		if !ok {
			gp.mu.Unlock()
			return fmt.Errorf("unknown track id %q", id)
		}
		if _, dup := seen[id]; dup {
			gp.mu.Unlock()
			return fmt.Errorf("duplicate track id %q", id)
		}
		seen[id] = struct{}{}
		newQueue = append(newQueue, t)
	}
	gp.queue = newQueue
	gp.mu.Unlock()
	gp.notify()
	return nil
}

func (gp *GuildPlayer) Snapshot() State {
	gp.mu.Lock()
	defer gp.mu.Unlock()
	return gp.snapshotLocked()
}

func (gp *GuildPlayer) snapshotLocked() State {
	q := make([]*Track, len(gp.queue))
	copy(q, gp.queue)

	pos := gp.pendingPos
	if gp.handle != nil {
		pos = gp.handle.Position()
	}
	return State{
		GuildID:         gp.GuildID,
		VoiceChannelID:  gp.voiceChannelID,
		Status:          gp.status,
		Volume:          gp.volume,
		Loop:            gp.loop,
		Current:         gp.current,
		Position:        pos,
		Queue:           q,
		HistoryVersion:  gp.historyVersion,
		LoadingPlaylist: gp.loadingCount > 0,
	}
}

// Subscribe returns a channel that receives the latest state snapshot
// whenever it changes, and a cancel func to unsubscribe. The channel is
// single-slot: a slow consumer only ever sees the most recent state.
func (gp *GuildPlayer) Subscribe() (<-chan State, func()) {
	ch := make(chan State, 1)
	gp.mu.Lock()
	gp.subs[ch] = struct{}{}
	gp.mu.Unlock()
	cancel := func() {
		gp.mu.Lock()
		if _, ok := gp.subs[ch]; ok {
			delete(gp.subs, ch)
			close(ch)
		}
		gp.mu.Unlock()
	}
	return ch, cancel
}

// Touch pushes the current state to subscribers without persisting it, for
// changes outside the player that the web GUI shows, such as who is in the
// voice channel.
func (gp *GuildPlayer) Touch() {
	gp.broadcast()
}

func (gp *GuildPlayer) notify() {
	gp.broadcast()
	select {
	case gp.saveCh <- struct{}{}:
	default:
	}
}

// broadcast takes and sends the snapshot under one lock, so that concurrent
// calls can't replace a newer state with an older one.
func (gp *GuildPlayer) broadcast() {
	gp.mu.Lock()
	defer gp.mu.Unlock()
	snap := gp.snapshotLocked()
	for ch := range gp.subs {
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- snap
		}
	}
}

func (gp *GuildPlayer) armIdleTimer() {
	if gp.cfg.IdleDisconnectSeconds <= 0 {
		return
	}
	gp.mu.Lock()
	defer gp.mu.Unlock()
	if gp.closed {
		return
	}
	if gp.idleTimer != nil {
		gp.idleTimer.Stop()
	}
	gp.idleTimer = time.AfterFunc(time.Duration(gp.cfg.IdleDisconnectSeconds)*time.Second, gp.idleTimeout)
}

// idleTimeout leaves the voice channel unless something is playing or on
// its way. While a search is still running it waits another period.
func (gp *GuildPlayer) idleTimeout() {
	gp.mu.Lock()
	loading := len(gp.loads) > 0
	gp.mu.Unlock()
	if loading {
		gp.armIdleTimer()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
	defer cancel()
	_ = gp.leaveIf(ctx, func() bool {
		return gp.current == nil && len(gp.queue) == 0 && len(gp.loads) == 0
	})
}

func (gp *GuildPlayer) cancelIdleTimer() {
	gp.mu.Lock()
	defer gp.mu.Unlock()
	if gp.idleTimer != nil {
		gp.idleTimer.Stop()
		gp.idleTimer = nil
	}
}

// playbackLoop is the single goroutine that drives playback for a guild,
// started the first time the bot joins a voice channel there.
func (gp *GuildPlayer) playbackLoop() {
	defer close(gp.loopDone)
	for {
		gp.mu.Lock()
		voiceConn := gp.voiceConn
		if len(gp.queue) == 0 || voiceConn == nil {
			gp.status = StatusIdle
			gp.current = nil
			gp.pendingPos = 0
			gp.mu.Unlock()
			gp.notify()
			if voiceConn != nil {
				gp.armIdleTimer()
			}
			select {
			case <-gp.playSignal:
				continue
			case <-gp.stopLoopCh:
				return
			}
		}
		track := gp.queue[0]
		gp.queue = gp.queue[1:]
		startAt := track.startAt
		startPaused := track.startPaused
		resumed := track.resumed
		track.startAt = 0
		track.startPaused = false
		track.resumed = false
		gp.current = track
		gp.pendingPos = startAt
		gp.pendingPaused = startPaused
		gp.status = StatusLoading
		trackCtx, trackCancel := context.WithCancel(context.Background())
		gp.trackCancel = trackCancel
		playbackGen := gp.playbackGen
		gp.mu.Unlock()
		gp.cancelIdleTimer()
		gp.notify()

		log.Printf("noctune: opening stream for %q (%s)", track.Title, track.WatchURL)
		stream, err := gp.resolver.OpenStream(trackCtx, track.WatchURL)
		if err != nil {
			trackCancel()
			log.Printf("noctune: open stream for %q: %v", track.Title, err)
			continue
		}
		log.Printf("noctune: stream opened for %q, starting encode", track.Title)
		gp.mu.Lock()
		volume := gp.volume
		gp.mu.Unlock()

		handle, err := audio.Play(stream, audio.Options{
			Volume:         volume,
			FFmpegPath:     gp.cfg.FFmpegPath,
			Normalize:      gp.cfg.NormalizeLoudness,
			LoudnessTarget: gp.cfg.LoudnessTargetLUFS,
			StartAt:        startAt,
		})
		if err != nil {
			trackCancel()
			log.Printf("noctune: play %q: %v", track.Title, err)
			continue
		}

		gp.mu.Lock()
		if gp.playbackGen != playbackGen || gp.voiceConn != voiceConn {
			gp.mu.Unlock()
			handle.Stop()
			trackCancel()
			continue
		}
		gp.handle = handle
		gp.pendingPos = 0
		if gp.volume != volume {
			handle.SetVolume(gp.volume)
		}
		if startPaused {
			handle.Pause()
			gp.status = StatusPaused
		} else {
			gp.status = StatusPlaying
		}
		gp.mu.Unlock()
		if startAt == 0 && !resumed {
			gp.addHistory(track)
		}
		voiceConn.SetOpusFrameProvider(handle)
		gp.notify()

		playErr := <-handle.Done()
		trackCancel()
		if errors.Is(playErr, audio.ErrProviderClosed) {
			gp.handleVoiceLost(handle, track, playbackGen, voiceConn)
			continue
		}
		if playErr != nil {
			log.Printf("noctune: playback error for %q: %v", track.Title, playErr)
		}

		gp.finishPlayback(handle, track, playbackGen, playErr)
	}
}

const (
	voiceRejoinAttempts     = 5
	voiceRejoinInitialDelay = time.Second
	voiceRejoinTimeout      = 20 * time.Second
)

// handleVoiceLost recovers from the voice connection dropping a track out
// from under it (its gateway or UDP socket died, or disgo gave up
// reconnecting). Treating that as the track finishing would burn through
// the whole queue in silence, so instead the track goes back to the front
// of the queue where it stopped, the dead connection is discarded, and the
// player rejoins the same channel. Someone disconnecting the bot looks the
// same from here, except that Discord has already reported it gone; the bot
// stays out then.
func (gp *GuildPlayer) handleVoiceLost(handle playbackHandle, track *Track, playbackGen uint64, conn voiceConnection) {
	if !gp.inVoice() {
		gp.leaveConn(conn)
		return
	}
	gp.voiceMu.Lock()
	gp.mu.Lock()
	if gp.playbackGen != playbackGen || gp.handle != handle {
		gp.mu.Unlock()
		gp.voiceMu.Unlock()
		return
	}
	track.startAt = handle.Position()
	track.startPaused = gp.status == StatusPaused
	track.resumed = true
	gp.queue = append([]*Track{track}, gp.queue...)
	gp.handle = nil
	gp.trackCancel = nil
	gp.playbackGen++
	if gp.voiceConn != conn {
		gp.mu.Unlock()
		gp.voiceMu.Unlock()
		gp.notify()
		return
	}
	channelID := gp.voiceChannelID
	gp.voiceConn = nil
	gp.voiceChannelID = ""
	gp.restoreChannelID = channelID
	gp.current = nil
	gp.status = StatusIdle
	gp.mu.Unlock()
	gp.voiceMu.Unlock()

	log.Printf("noctune: guild %s: voice connection lost during %q, rejoining channel %s", gp.GuildID, track.Title, channelID)
	closeVoiceConnection(conn)
	gp.notify()
	go gp.rejoin(channelID)
}

func (gp *GuildPlayer) rejoin(channelID string) {
	delay := voiceRejoinInitialDelay
	for attempt := 1; attempt <= voiceRejoinAttempts; attempt++ {
		select {
		case <-time.After(delay):
		case <-gp.stopLoopCh:
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), voiceRejoinTimeout)
		err := gp.rejoinOnce(ctx, channelID)
		cancel()
		switch {
		case err == nil:
			log.Printf("noctune: guild %s: rejoined voice channel %s", gp.GuildID, channelID)
			return
		case errors.Is(err, errRejoinAbandoned):
			return
		}
		log.Printf("noctune: guild %s: rejoin voice channel %s (attempt %d/%d): %v", gp.GuildID, channelID, attempt, voiceRejoinAttempts, err)
		delay *= 2
	}

	gp.mu.Lock()
	if gp.voiceConn == nil && gp.restoreChannelID == channelID {
		gp.restoreChannelID = ""
	}
	gp.mu.Unlock()
	log.Printf("noctune: guild %s: giving up rejoining voice channel %s; the queue is kept for the next join", gp.GuildID, channelID)
}

func (gp *GuildPlayer) finishPlayback(handle playbackHandle, track *Track, playbackGen uint64, playErr error) bool {
	gp.mu.Lock()
	if gp.playbackGen != playbackGen || gp.handle != handle {
		gp.mu.Unlock()
		return false
	}
	skipped := gp.skipped == handle
	gp.skipped = nil
	gp.handle = nil
	gp.trackCancel = nil
	switch {
	case playErr != nil:
	case gp.loop == LoopTrack:
		if !skipped {
			gp.queue = append([]*Track{track}, gp.queue...)
		}
	case gp.loop == LoopQueue:
		gp.queue = append(gp.queue, track)
	}
	gp.mu.Unlock()
	gp.notify()
	return true
}
