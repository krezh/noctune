// Command noctune runs the Discord bot and its web control panel in one
// process. Playback history and downloaded audio are cached on disk.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/krezh/noctune/internal/api"
	"github.com/krezh/noctune/internal/bot"
	"github.com/krezh/noctune/internal/config"
	"github.com/krezh/noctune/internal/player"
	"github.com/krezh/noctune/internal/resolve"
	"github.com/krezh/noctune/internal/spotify"
	"github.com/krezh/noctune/internal/youtube"
)

const (
	// The web steps get their own short limits so that they can't use up the
	// time the players and Discord need. All of it together stays under the
	// 10 seconds Docker waits before killing the container.
	webShutdownTimeout = 2 * time.Second
	shutdownTimeout    = 5 * time.Second

	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	idleTimeout       = 60 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatalf("noctune: %v", err)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	configureLogging(cfg.LogLevel)

	client, err := bot.NewClient(cfg)
	if err != nil {
		return fmt.Errorf("create discord client: %w", err)
	}

	ytClient := youtube.New(youtube.Options{
		YtDlpPath:     cfg.YtDlpPath,
		CacheDir:      cfg.CacheDir,
		CacheMaxBytes: cfg.CacheMaxBytes,
		MaxProcesses:  cfg.MaxYtDlpProcesses,
		CookiesFile:   cfg.YtDlpCookiesFile,
	})
	spClient := spotify.New(ctx, cfg.SpotifyClientID, cfg.SpotifyClientSecret)
	resolver := resolve.New(spClient, ytClient)
	players, err := player.NewManager(client, ytClient, cfg)
	if err != nil {
		return fmt.Errorf("open player history: %w", err)
	}
	discordBot := bot.New(cfg, client, players, resolver)

	if err := discordBot.OpenContext(ctx); err != nil {
		return fmt.Errorf("connect to discord: %w", err)
	}

	webServer, err := api.New(cfg, client, players, resolver)
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = discordBot.CloseContext(closeCtx)
		return fmt.Errorf("create web server: %w", err)
	}

	httpServer := newHTTPServer(cfg.WebListenAddr, webServer.Handler())
	httpServer.RegisterOnShutdown(webServer.CloseStreams)
	serverErr := make(chan error, 1)
	go func() {
		log.Printf("noctune: web GUI listening on %s", cfg.WebListenAddr)
		err := httpServer.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErr <- err
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-serverErr:
	}
	log.Println("noctune: shutting down")
	webCtx, cancelWeb := context.WithTimeout(context.Background(), webShutdownTimeout)
	defer cancelWeb()

	var shutdownErrs []error
	if err := httpServer.Shutdown(webCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("shut down web server: %w", err))
		_ = httpServer.Close()
	}
	workersCtx, cancelWorkers := context.WithTimeout(context.Background(), webShutdownTimeout)
	defer cancelWorkers()
	if err := webServer.Close(workersCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("close web workers: %w", err))
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := players.Close(shutdownCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("close players: %w", err))
	}
	if err := discordBot.CloseContext(shutdownCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("close discord: %w", err))
	}
	if serveErr != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("web server: %w", serveErr))
	}
	return errors.Join(shutdownErrs...)
}
func configureLogging(levelName string) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(levelName)); err != nil {
		level = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
}
