package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	voiceapi "github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"

	"github.com/krezh/noctune/internal/config"
)

type blockingVoiceConn struct {
	openStarted chan struct{}
	openRelease chan struct{}
	closed      atomic.Int32
}

func (c *blockingVoiceConn) Open(context.Context, snowflake.ID, bool, bool) error {
	close(c.openStarted)
	<-c.openRelease
	return nil
}

func (c *blockingVoiceConn) Close(context.Context) {
	c.closed.Add(1)
}

func (c *blockingVoiceConn) SetOpusFrameProvider(voiceapi.OpusFrameProvider) {}

type unusedResolver struct{}

func (unusedResolver) OpenStream(context.Context, string) (io.ReadCloser, error) {
	panic("unexpected OpenStream call")
}

type waitingResolver struct {
	started chan struct{}
}

func (r *waitingResolver) OpenStream(ctx context.Context, _ string) (io.ReadCloser, error) {
	close(r.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

type blockingPlaybackHandle struct {
	pauseStarted chan struct{}
	pauseRelease chan struct{}
	done         chan error
}

func (h *blockingPlaybackHandle) ProvideOpusFrame() ([]byte, error) { return nil, io.EOF }
func (h *blockingPlaybackHandle) Close()                            {}
func (h *blockingPlaybackHandle) Pause() {
	close(h.pauseStarted)
	<-h.pauseRelease
}
func (h *blockingPlaybackHandle) Resume()                 {}
func (h *blockingPlaybackHandle) Stop()                   {}
func (h *blockingPlaybackHandle) SetVolume(int)           {}
func (h *blockingPlaybackHandle) Done() <-chan error      { return h.done }
func (h *blockingPlaybackHandle) Position() time.Duration { return 0 }

func TestStopCancelsTrackStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	gp := &GuildPlayer{trackCancel: cancel, loop: LoopTrack, subs: make(map[chan State]struct{})}

	if err := gp.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Stop did not cancel track startup")
	}
	if gp.loop != LoopOff {
		t.Fatalf("loop = %q, want %q", gp.loop, LoopOff)
	}
}

func TestLeaveCancelsTrackStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	gp := &GuildPlayer{trackCancel: cancel, subs: make(map[chan State]struct{})}

	if err := gp.Leave(); err != nil {
		t.Fatalf("Leave() error = %v", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Leave did not cancel track startup")
	}
}

func TestStopInvalidatesResolutions(t *testing.T) {
	gp := &GuildPlayer{
		loop:             LoopOff,
		subs:             make(map[chan State]struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	generation := gp.ResolutionGeneration()
	ctx, finish, ok := gp.BeginResolution(context.Background(), generation)
	if !ok {
		t.Fatal("BeginResolution rejected current generation")
	}
	defer finish()

	if err := gp.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Stop did not cancel active resolution")
	}
	if _, _, ok := gp.BeginResolution(context.Background(), generation); ok {
		t.Fatal("BeginResolution accepted stale generation")
	}
}

func TestPlaybackWaitsForVoiceConnection(t *testing.T) {
	conn := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	close(conn.openRelease)
	resolver := &waitingResolver{started: make(chan struct{})}
	gp := &GuildPlayer{
		GuildID:          "123",
		createVoiceConn:  func(snowflake.ID) voiceConnection { return conn },
		resolver:         resolver,
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		status:           StatusIdle,
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	gp.startOnce.Do(func() { gp.loopStarted = true })
	gp.queue = []*Track{{ID: "queued", Title: "Queued", WatchURL: "watch"}}
	stateCh, unsubscribe := gp.Subscribe()
	defer unsubscribe()
	go gp.playbackLoop()
	defer func() {
		_ = gp.Leave()
		close(gp.stopLoopCh)
		<-gp.loopDone
	}()

	select {
	case state := <-stateCh:
		if len(state.Queue) != 1 || state.Current != nil {
			t.Fatalf("disconnected playback consumed queued track: %#v", state)
		}
	case <-time.After(time.Second):
		t.Fatal("playback loop did not observe disconnected queue")
	}

	if err := gp.Join(context.Background(), "456"); err != nil {
		t.Fatalf("Join() error = %v", err)
	}
	select {
	case <-resolver.started:
	case <-time.After(time.Second):
		t.Fatal("queued track did not start after joining")
	}
}

func TestLeaveWaitsForPendingJoin(t *testing.T) {
	conn := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	gp := &GuildPlayer{
		GuildID:          "123",
		createVoiceConn:  func(snowflake.ID) voiceConnection { return conn },
		resolver:         unusedResolver{},
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	t.Cleanup(func() { close(gp.stopLoopCh) })

	joinDone := make(chan error, 1)
	go func() { joinDone <- gp.Join(context.Background(), "456") }()
	<-conn.openStarted

	leaveDone := make(chan error, 1)
	go func() { leaveDone <- gp.Leave() }()
	select {
	case err := <-leaveDone:
		t.Fatalf("Leave returned while Join was still opening: %v", err)
	case <-time.After(10 * time.Millisecond):
	}

	close(conn.openRelease)
	if err := <-joinDone; err != nil {
		t.Fatalf("Join() error = %v", err)
	}
	if err := <-leaveDone; err != nil {
		t.Fatalf("Leave() error = %v", err)
	}
	if got := conn.closed.Load(); got != 1 {
		t.Fatalf("connection closed %d times, want 1", got)
	}
	if got := gp.Snapshot().VoiceChannelID; got != "" {
		t.Fatalf("VoiceChannelID = %q after Leave", got)
	}
}

func TestManagerCloseStopsPlayers(t *testing.T) {
	conn := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	close(conn.openRelease)
	gp := &GuildPlayer{
		GuildID:          "123",
		voiceConn:        conn,
		voiceChannelID:   "456",
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	manager := &Manager{players: map[string]*GuildPlayer{"123": gp}}
	resolutionCtx, finish, ok := gp.BeginResolution(context.Background(), gp.ResolutionGeneration())
	if !ok {
		t.Fatal("BeginResolution rejected current generation")
	}
	defer finish()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := conn.closed.Load(); got != 1 {
		t.Fatalf("connection closed %d times, want 1", got)
	}
	if !gp.closed {
		t.Fatal("player was not marked closed")
	}
	select {
	case <-resolutionCtx.Done():
	default:
		t.Fatal("manager shutdown did not cancel active resolution")
	}
	if err := gp.Join(context.Background(), "789"); err == nil {
		t.Fatal("Join succeeded after manager shutdown")
	}
	if err := gp.Enqueue(&Track{ID: "late"}); err == nil {
		t.Fatal("Enqueue succeeded after manager shutdown")
	}
	if _, err := manager.Get("new-guild"); err == nil {
		t.Fatal("manager created a player after shutdown")
	}
}

func TestPauseDoesNotOverwriteNewPlaybackState(t *testing.T) {
	oldHandle := &blockingPlaybackHandle{
		pauseStarted: make(chan struct{}),
		pauseRelease: make(chan struct{}),
		done:         make(chan error, 1),
	}
	newHandle := &blockingPlaybackHandle{done: make(chan error, 1)}
	gp := &GuildPlayer{handle: oldHandle, status: StatusPlaying, subs: make(map[chan State]struct{})}

	pauseDone := make(chan error, 1)
	go func() { pauseDone <- gp.Pause() }()
	<-oldHandle.pauseStarted
	gp.mu.Lock()
	gp.handle = newHandle
	gp.status = StatusLoading
	gp.mu.Unlock()
	close(oldHandle.pauseRelease)

	if err := <-pauseDone; err == nil {
		t.Fatal("Pause succeeded after the playback handle changed")
	}
	if got := gp.Snapshot().Status; got != StatusLoading {
		t.Fatalf("status = %q, want %q", got, StatusLoading)
	}
}

func TestStalePlaybackCompletionDoesNotRequeue(t *testing.T) {
	oldHandle := &blockingPlaybackHandle{done: make(chan error, 1)}
	newHandle := &blockingPlaybackHandle{done: make(chan error, 1)}
	track := &Track{ID: "old"}
	gp := &GuildPlayer{
		handle:      newHandle,
		playbackGen: 2,
		loop:        LoopTrack,
		subs:        make(map[chan State]struct{}),
	}

	if gp.finishPlayback(oldHandle, track, 1, nil) {
		t.Fatal("stale completion was accepted")
	}
	if len(gp.Snapshot().Queue) != 0 {
		t.Fatal("stale completion requeued its track")
	}
	if gp.handle != newHandle {
		t.Fatal("stale completion cleared the current handle")
	}
}

func TestPlaybackCompletionAppliesLoopMode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		loop    LoopMode
		playErr error
		wantIDs []string
	}{
		{name: "off", loop: LoopOff, wantIDs: []string{"next"}},
		{name: "track", loop: LoopTrack, wantIDs: []string{"current", "next"}},
		{name: "queue", loop: LoopQueue, wantIDs: []string{"next", "current"}},
		{name: "playback error", loop: LoopTrack, playErr: io.ErrUnexpectedEOF, wantIDs: []string{"next"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handle := &blockingPlaybackHandle{done: make(chan error, 1)}
			gp := &GuildPlayer{
				handle: handle,
				loop:   tc.loop,
				queue:  []*Track{{ID: "next"}},
				subs:   make(map[chan State]struct{}),
			}
			if !gp.finishPlayback(handle, &Track{ID: "current"}, 0, tc.playErr) {
				t.Fatal("current completion was rejected")
			}
			state := gp.Snapshot()
			if len(state.Queue) != len(tc.wantIDs) {
				t.Fatalf("queue length = %d, want %d", len(state.Queue), len(tc.wantIDs))
			}
			for i, want := range tc.wantIDs {
				if got := state.Queue[i].ID; got != want {
					t.Fatalf("queue[%d] = %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestSkippingMovesOnWhileLoopingTrack(t *testing.T) {
	for name, skip := range map[string]func(*GuildPlayer) error{
		"skip":     (*GuildPlayer).Skip,
		"play now": func(gp *GuildPlayer) error { return gp.PlayNow("next") },
	} {
		t.Run(name, func(t *testing.T) {
			handle := &blockingPlaybackHandle{done: make(chan error, 1)}
			current := &Track{ID: "current", Title: "current"}
			gp := newQueueTestPlayer(current, &Track{ID: "next", Title: "next"})
			gp.handle = handle
			gp.loop = LoopTrack
			if err := skip(gp); err != nil {
				t.Fatal(err)
			}
			gp.finishPlayback(handle, current, 0, nil)
			if got := queueTitles(gp.queue); !slices.Equal(got, []string{"next"}) {
				t.Fatalf("queue = %v, want [next]", got)
			}
		})
	}
}

func TestJoinClosesSupersededConnection(t *testing.T) {
	first := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	second := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	close(first.openRelease)
	close(second.openRelease)
	connections := []voiceConnection{first, second}
	gp := &GuildPlayer{
		GuildID: "123",
		createVoiceConn: func(snowflake.ID) voiceConnection {
			conn := connections[0]
			connections = connections[1:]
			return conn
		},
		resolver:         unusedResolver{},
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}

	if err := gp.Join(context.Background(), "456"); err != nil {
		t.Fatalf("first Join() error = %v", err)
	}
	if err := gp.Join(context.Background(), "789"); err != nil {
		t.Fatalf("second Join() error = %v", err)
	}
	if got := first.closed.Load(); got != 1 {
		t.Fatalf("superseded connection closed %d times, want 1", got)
	}
	if got := gp.Snapshot().VoiceChannelID; got != "789" {
		t.Fatalf("VoiceChannelID = %q, want 789", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	manager := &Manager{players: map[string]*GuildPlayer{"123": gp}}
	if err := manager.Close(ctx); err != nil {
		t.Fatalf("manager Close() error = %v", err)
	}
}

func TestManagerCloseRejectsPendingJoin(t *testing.T) {
	conn := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	gp := &GuildPlayer{
		GuildID:          "123",
		createVoiceConn:  func(snowflake.ID) voiceConnection { return conn },
		resolver:         unusedResolver{},
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	manager := &Manager{players: map[string]*GuildPlayer{"123": gp}}

	joinDone := make(chan error, 1)
	go func() { joinDone <- gp.Join(context.Background(), "456") }()
	<-conn.openStarted
	closeDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		closeDone <- manager.Close(ctx)
	}()

	for {
		gp.mu.Lock()
		closed := gp.closed
		gp.mu.Unlock()
		if closed {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(conn.openRelease)
	if err := <-joinDone; err == nil {
		t.Fatal("pending Join succeeded during manager shutdown")
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("manager Close() error = %v", err)
	}
	if got := conn.closed.Load(); got != 1 {
		t.Fatalf("rejected connection closed %d times, want 1", got)
	}
}

func TestManagerCloseContinuesAfterPlayerError(t *testing.T) {
	newPlayer := func(id string) *GuildPlayer {
		return &GuildPlayer{
			GuildID:          id,
			cfg:              &config.Config{},
			subs:             make(map[chan State]struct{}),
			playSignal:       make(chan struct{}, 1),
			stopLoopCh:       make(chan struct{}),
			loopDone:         make(chan struct{}),
			resolutionCancel: make(map[uint64]context.CancelFunc),
		}
	}
	blocked := newPlayer("blocked")
	available := newPlayer("available")
	blocked.voiceMu.Lock()
	defer blocked.voiceMu.Unlock()
	manager := &Manager{players: map[string]*GuildPlayer{
		blocked.GuildID:   blocked,
		available.GuildID: available,
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := manager.Close(ctx); err == nil {
		t.Fatal("Manager.Close() succeeded despite a blocked player")
	}
	if !blocked.closed || !available.closed {
		t.Fatalf("players closed = blocked:%t available:%t, want both true", blocked.closed, available.closed)
	}
}

func TestTrackURL(t *testing.T) {
	var nilTrack *Track
	if got := nilTrack.URL(); got != "" {
		t.Errorf("nilTrack.URL() = %q, want empty", got)
	}

	sourceOnly := &Track{SourceURL: "https://spotify.com/track/1"}
	if got := sourceOnly.URL(); got != "https://spotify.com/track/1" {
		t.Errorf("sourceOnly.URL() = %q, want source url", got)
	}

	watchOnly := &Track{WatchURL: "https://youtube.com/watch?v=1"}
	if got := watchOnly.URL(); got != "https://youtube.com/watch?v=1" {
		t.Errorf("watchOnly.URL() = %q, want watch url", got)
	}

	both := &Track{SourceURL: "https://spotify.com/track/1", WatchURL: "https://youtube.com/watch?v=1"}
	if got := both.URL(); got != "https://spotify.com/track/1" {
		t.Errorf("both.URL() = %q, want SourceURL precedence", got)
	}
}

func queueTitles(q []*Track) []string {
	out := make([]string, len(q))
	for i, t := range q {
		out[i] = t.Title
	}
	return out
}

func newQueueTestPlayer(current *Track, queue ...*Track) *GuildPlayer {
	return &GuildPlayer{
		cfg:        &config.Config{MaxQueueSize: 100},
		current:    current,
		queue:      queue,
		subs:       make(map[chan State]struct{}),
		playSignal: make(chan struct{}, 1),
	}
}

func TestEnqueueTakesTurnsBetweenRequesters(t *testing.T) {
	gp := newQueueTestPlayer(&Track{Title: "A0", RequestedBy: "a"})
	for _, tr := range []struct{ title, who string }{
		{"A1", "a"}, {"A2", "a"}, {"A3", "a"}, {"B0", "b"}, {"B1", "b"}, {"C0", "c"}, {"A4", "a"},
	} {
		if err := gp.Enqueue(&Track{ID: tr.title, Title: tr.title, RequestedBy: tr.who}); err != nil {
			t.Fatalf("Enqueue(%s): %v", tr.title, err)
		}
	}
	want := []string{"B0", "C0", "A1", "B1", "A2", "A3", "A4"}
	if got := queueTitles(gp.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
}

func TestEnqueueAfterOwnTrackStartedPlaying(t *testing.T) {
	gp := newQueueTestPlayer(&Track{Title: "B0", RequestedBy: "b"},
		&Track{Title: "A1", RequestedBy: "a"}, &Track{Title: "A2", RequestedBy: "a"})
	if err := gp.Enqueue(&Track{Title: "B1", RequestedBy: "b"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"A1", "B1", "A2"}
	if got := queueTitles(gp.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
}

func TestEnqueueSingleRequesterAppends(t *testing.T) {
	gp := newQueueTestPlayer(&Track{Title: "A0", RequestedBy: "a"}, &Track{Title: "A1", RequestedBy: "a"})
	if err := gp.Enqueue(&Track{Title: "A2", RequestedBy: "a"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"A1", "A2"}
	if got := queueTitles(gp.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
}

func TestPlayNextLoadKeepsOrder(t *testing.T) {
	gp := newQueueTestPlayer(nil, &Track{ID: "x", Title: "X"})
	l, ok := gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), LoadSpec{Query: "list", PlayNext: true, Multi: true})
	if !ok {
		t.Fatal("BeginLoad rejected current generation")
	}
	for i, title := range []string{"N1", "N2", "N3"} {
		if err := l.Add(&Track{ID: title, Title: title}, i); err != nil {
			t.Fatal(err)
		}
	}
	if !gp.Snapshot().LoadingPlaylist {
		t.Fatal("LoadingPlaylist = false during a playlist load")
	}
	l.Finish(nil)
	want := []string{"N1", "N2", "N3", "X"}
	if got := queueTitles(gp.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	if gp.Snapshot().LoadingPlaylist || len(gp.loads) != 0 || len(gp.restoredLoads) != 0 {
		t.Fatal("finished load is still tracked")
	}
}

func TestCanceledLoadIsKeptUnlessStopped(t *testing.T) {
	gp := newQueueTestPlayer(nil)
	gp.resolutionCancel = make(map[uint64]context.CancelFunc)
	l, _ := gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), LoadSpec{Query: "list", Multi: true})
	if err := l.Add(&Track{ID: "a", Title: "a"}, 0); err != nil {
		t.Fatal(err)
	}
	l.Finish(context.Canceled)
	if len(gp.restoredLoads) != 1 || gp.restoredLoads[0].Progress != 1 {
		t.Fatalf("restoredLoads = %+v, want one load with progress 1", gp.restoredLoads)
	}

	l, _ = gp.BeginLoad(context.Background(), gp.ResolutionGeneration(), LoadSpec{Query: "other"})
	_ = gp.Stop()
	l.Finish(context.Canceled)
	if len(gp.restoredLoads) != 0 || len(gp.loads) != 0 {
		t.Fatal("Stop did not discard loads")
	}
}

type positionHandle struct {
	blockingPlaybackHandle
	pos time.Duration
}

func (h *positionHandle) Position() time.Duration { return h.pos }

func TestShutdownStateIsRestored(t *testing.T) {
	store, err := openHistoryStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.close() }()

	gp := newQueueTestPlayer(&Track{ID: "t900", Title: "cur", Duration: 3 * time.Minute},
		&Track{ID: "t901", Title: "q1"}, &Track{ID: "t902", Title: "q2"})
	gp.GuildID = "g"
	gp.historyStore = store
	gp.handle = &positionHandle{pos: 42 * time.Second}
	gp.voiceChannelID = "chan"
	gp.volume = 35
	gp.loop = LoopQueue
	gp.restoredLoads = []LoadSpec{{Query: "list", Progress: 7}}

	gp.freeze()
	gp.queue = nil
	gp.persist()

	saved, err := store.loadGuilds()
	if err != nil {
		t.Fatal(err)
	}
	restored := newQueueTestPlayer(nil)
	restored.restore(saved["g"])

	want := []string{"cur", "q1", "q2"}
	if got := queueTitles(restored.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	if restored.queue[0].startAt != 42*time.Second {
		t.Fatalf("startAt = %v, want 42s", restored.queue[0].startAt)
	}
	if restored.volume != 35 || restored.loop != LoopQueue {
		t.Fatalf("volume/loop = %d/%s, want 35/queue", restored.volume, restored.loop)
	}
	if ch := restored.TakeRestoreChannel(); ch != "chan" {
		t.Fatalf("TakeRestoreChannel() = %q, want chan", ch)
	}
	if len(restored.restoredLoads) != 1 || restored.restoredLoads[0].Progress != 7 {
		t.Fatalf("restoredLoads = %+v", restored.restoredLoads)
	}
	if n := trackIDCounter.Load(); n < 902 {
		t.Fatalf("track ID counter = %d, want >= 902", n)
	}
}

func TestRestoreDropsNearlyFinishedTrack(t *testing.T) {
	gp := newQueueTestPlayer(nil)
	gp.restore(savedGuild{
		Current:  &Track{Title: "cur", Duration: time.Minute},
		Position: 59 * time.Second,
		Queue:    []savedTrack{{Track: &Track{Title: "q1"}}},
	})
	if got := queueTitles(gp.queue); !slices.Equal(got, []string{"q1"}) {
		t.Fatalf("queue = %v, want [q1]", got)
	}
}

func TestPlayNextMovesToFront(t *testing.T) {
	gp := newQueueTestPlayer(nil, &Track{ID: "1", Title: "1"}, &Track{ID: "2", Title: "2"}, &Track{ID: "3", Title: "3"})
	if err := gp.PlayNext("3"); err != nil {
		t.Fatal(err)
	}
	want := []string{"3", "1", "2"}
	if got := queueTitles(gp.queue); !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	if err := gp.PlayNext("missing"); err == nil {
		t.Fatal("PlayNext(missing) succeeded, want error")
	}
}

type stopRecordingHandle struct {
	blockingPlaybackHandle
	stopped bool
}

func (h *stopRecordingHandle) Stop() { h.stopped = true }

func TestSeekRestartsCurrentTrackAtPosition(t *testing.T) {
	handle := &stopRecordingHandle{blockingPlaybackHandle: blockingPlaybackHandle{done: make(chan error, 1)}}
	current := &Track{ID: "current", Duration: 3 * time.Minute}
	gp := newQueueTestPlayer(current, &Track{ID: "next"})
	gp.handle = handle
	gp.status = StatusPlaying
	gp.loop = LoopTrack

	if err := gp.Seek(90 * time.Second); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if !handle.stopped {
		t.Fatal("Seek did not stop the running playback")
	}
	st := gp.Snapshot()
	if st.Status != StatusLoading {
		t.Fatalf("status = %q, want %q", st.Status, StatusLoading)
	}
	if st.Position != 90*time.Second {
		t.Fatalf("position while reloading = %v, want 1m30s", st.Position)
	}
	if got := []string{st.Queue[0].ID, st.Queue[1].ID}; got[0] != "current" || got[1] != "next" || len(st.Queue) != 2 {
		t.Fatalf("queue = %v, want [current next]", got)
	}
	if current.startAt != 90*time.Second || current.startPaused || !current.resumed {
		t.Fatalf("track restart = (%v, paused %v, resumed %v), want (1m30s, false, true)", current.startAt, current.startPaused, current.resumed)
	}
	if gp.finishPlayback(handle, current, 0, nil) {
		t.Fatal("the stopped playback's completion was accepted and would apply loop mode again")
	}
	if len(gp.Snapshot().Queue) != 2 {
		t.Fatal("the stopped playback's completion requeued the track")
	}
}

func TestSeekKeepsPausedTrackPaused(t *testing.T) {
	handle := &stopRecordingHandle{blockingPlaybackHandle: blockingPlaybackHandle{done: make(chan error, 1)}}
	current := &Track{ID: "current", Duration: time.Minute}
	gp := newQueueTestPlayer(current)
	gp.handle = handle
	gp.status = StatusPaused

	if err := gp.Seek(5 * time.Minute); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if !current.startPaused {
		t.Fatal("seeking a paused track would resume it")
	}
	if current.startAt != 59*time.Second {
		t.Fatalf("startAt = %v, want the position clamped to 59s", current.startAt)
	}
}

func TestSeekNeedsPlayingTrackWithLength(t *testing.T) {
	gp := newQueueTestPlayer(&Track{ID: "current", Duration: time.Minute})
	if err := gp.Seek(time.Second); err == nil {
		t.Fatal("Seek succeeded with nothing playing")
	}
	gp = newQueueTestPlayer(&Track{ID: "live"})
	gp.handle = &stopRecordingHandle{blockingPlaybackHandle: blockingPlaybackHandle{done: make(chan error, 1)}}
	if err := gp.Seek(time.Second); err == nil {
		t.Fatal("Seek succeeded on a track with no known length")
	}
}

func TestShuffleKeepsEveryTrack(t *testing.T) {
	var queue []*Track
	for i := range 20 {
		queue = append(queue, &Track{ID: fmt.Sprintf("t%d", i)})
	}
	gp := newQueueTestPlayer(nil, slices.Clone(queue)...)
	gp.Shuffle()
	got := gp.Snapshot().Queue
	if len(got) != len(queue) {
		t.Fatalf("queue length = %d, want %d", len(got), len(queue))
	}
	for _, want := range queue {
		if !slices.Contains(got, want) {
			t.Fatalf("track %s missing after shuffle", want.ID)
		}
	}
}

func TestVoiceLossRequeuesTrackAndRejoins(t *testing.T) {
	lost := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	fresh := &blockingVoiceConn{openStarted: make(chan struct{}), openRelease: make(chan struct{})}
	close(fresh.openRelease)
	handle := &positionHandle{blockingPlaybackHandle: blockingPlaybackHandle{done: make(chan error, 1)}, pos: 42 * time.Second}
	current := &Track{ID: "current", Title: "Current"}
	gp := &GuildPlayer{
		GuildID:          "123",
		createVoiceConn:  func(snowflake.ID) voiceConnection { return fresh },
		inVoice:          func() bool { return true },
		cfg:              &config.Config{IdleDisconnectSeconds: 0},
		voiceConn:        lost,
		voiceChannelID:   "456",
		handle:           handle,
		current:          current,
		status:           StatusPlaying,
		playbackGen:      3,
		queue:            []*Track{{ID: "next"}},
		subs:             make(map[chan State]struct{}),
		playSignal:       make(chan struct{}, 1),
		stopLoopCh:       make(chan struct{}),
		loopDone:         make(chan struct{}),
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	gp.startOnce.Do(func() { gp.loopStarted = true })
	t.Cleanup(func() { close(gp.stopLoopCh) })

	gp.handleVoiceLost(handle, current, 3, lost)

	gp.mu.Lock()
	queueOK := len(gp.queue) == 2 && gp.queue[0] == current && gp.queue[1].ID == "next"
	dropped := gp.voiceConn == nil && gp.voiceChannelID == "" && gp.handle == nil
	gp.mu.Unlock()
	if !queueOK {
		t.Fatal("interrupted track was not put back at the front of the queue")
	}
	if current.startAt != 42*time.Second || !current.resumed {
		t.Fatalf("requeued track startAt/resumed = %v/%v, want 42s/true", current.startAt, current.resumed)
	}
	if !dropped {
		t.Fatal("dead voice connection was kept")
	}
	if got := lost.closed.Load(); got != 1 {
		t.Fatalf("lost connection closed %d times, want 1", got)
	}

	select {
	case <-fresh.openStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("player did not rejoin after losing its voice connection")
	}
	deadline := time.Now().Add(time.Second)
	for gp.Snapshot().VoiceChannelID != "456" {
		if time.Now().After(deadline) {
			t.Fatalf("VoiceChannelID = %q after rejoin, want 456", gp.Snapshot().VoiceChannelID)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestVoiceLossRejoinYieldsToLeave(t *testing.T) {
	gp := &GuildPlayer{
		GuildID:          "123",
		createVoiceConn:  func(snowflake.ID) voiceConnection { panic("rejoined after Leave") },
		subs:             make(map[chan State]struct{}),
		restoreChannelID: "456",
		resolutionCancel: make(map[uint64]context.CancelFunc),
	}
	if err := gp.Leave(); err != nil {
		t.Fatal(err)
	}
	if err := gp.rejoinOnce(context.Background(), "456"); !errors.Is(err, errRejoinAbandoned) {
		t.Fatalf("rejoinOnce() after Leave = %v, want errRejoinAbandoned", err)
	}
}
