// Command fluxtorrent is the single-binary torrent→HTTP streaming bridge
// (SPEC §10 entrypoint, wiring, graceful shutdown).
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	fluxtorrent "github.com/zhangshengsheng/FluxTorrent"
	"github.com/zhangshengsheng/FluxTorrent/internal/api"
	"github.com/zhangshengsheng/FluxTorrent/internal/config"
	"github.com/zhangshengsheng/FluxTorrent/internal/engine"
)

func main() {
	configDir := getenv("FT_CONFIG_DIR", defaultConfigDir())
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		fatal("config dir: %v", err)
	}
	// A windowed build has no console, so keep a log file from the very start:
	// even a failure to bind the port should leave a trace.
	if desktopMode() {
		redirectLogs(configDir)
	}

	store, err := config.Open(filepath.Join(configDir, "fluxtorrent.db"))
	if err != nil {
		fatal("open store: %v", err)
	}

	// Bound the heap before the engine allocates anything: the RAM cache is the
	// dominant consumer and must not grow into a container OOM kill (memlimit.go).
	applyMemoryLimit(store.Get())

	eng, err := engine.New(store)
	if err != nil {
		fatal("engine: %v", err)
	}

	srv := api.New(eng, store, fluxtorrent.DistFS())
	restart := make(chan struct{}, 1)
	srv.EnableRestart(func() {
		select {
		case restart <- struct{}{}:
		default: // one already pending
		}
	})

	// Resume keepSeed torrents so sharing survives restarts (SPEC §6.4).
	go eng.ResumeKeepSeed(context.Background())
	// Resume network tasks that were still running when we stopped, so a restart
	// never loses work a client submitted (tasks.go).
	go eng.ResumeTasks(context.Background())

	cfg := store.Get()
	addr := net.JoinHostPort(cfg.Net.ListenHost, strconv.Itoa(cfg.Net.ListenPort))
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("FluxTorrent %s listening on http://%s (cache=%s)", api.Version, addr, cfg.Cache.Mode)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal("http: %v", err)
		}
	}()

	// Graceful shutdown (SPEC §9): SIGTERM drops torrents cleanly, flushes bbolt.
	// A restart from the UI runs the same shutdown, then replaces the process.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	restarting := false

	// Desktop build: show the UI in its own window. Closing the window is a
	// shutdown request; if no window can be created we keep serving HTTP and the
	// user can open the URL in a browser.
	if desktopMode() {
		host := cfg.Net.ListenHost
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		uiAddr := net.JoinHostPort(host, strconv.Itoa(cfg.Net.ListenPort))
		go func() {
			// Do not race the listener: navigating before it accepts would render
			// a connection error instead of the UI.
			waitListening(uiAddr)
			if err := serveWindow("http://" + uiAddr); err != nil {
				log.Printf("window: %v — open http://%s in a browser", err, uiAddr)
				return
			}
			stop <- syscall.SIGTERM
		}()
	}

	select {
	case <-stop:
		fmt.Println()
		log.Println("shutting down…")
	case <-restart:
		restarting = true
		log.Println("restarting…")
	}

	shutdown(httpSrv, eng, store)
	if restarting {
		if err := reExec(); err != nil {
			fatal("restart: %v", err) // exit non-zero: a supervisor restarts us
		}
	}
	log.Println("bye")
}

// shutdown releases everything a new process would need: open streams get a
// short drain, then the listener, the BitTorrent client (and its port) and the
// bbolt file lock are closed.
func shutdown(httpSrv *http.Server, eng *engine.Engine, store *config.Store) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		_ = httpSrv.Close() // long-lived streams: cut them so the port is free
	}
	eng.Close()
	if err := store.Close(); err != nil {
		log.Printf("close store: %v", err)
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// fatal reports a startup failure and exits. A windowed build has no console, so
// the message also goes to a native dialog — otherwise a port conflict just
// looks like the exe refusing to start.
func fatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	notifyFatal(msg)
	os.Exit(1)
}

// defaultConfigDir keeps the container path on Linux and gives Windows a
// per-user location, so running the exe needs no administrator rights.
func defaultConfigDir() string {
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil {
			return filepath.Join(dir, "FluxTorrent")
		}
	}
	return "/config"
}

// waitListening waits (briefly) until addr accepts connections, so a window
// opened at startup does not race the listener and show a connection error.
func waitListening(addr string) {
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
