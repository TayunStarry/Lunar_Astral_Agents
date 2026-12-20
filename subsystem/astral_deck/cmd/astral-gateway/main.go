package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/hostdeck"
	"LunarSubsystem/AstralDeck/internal/httpdeck"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18764", "loopback listen address")
	readonly := flag.Bool("readonly", false, "disable operate/admin actions and config writes")
	exportDir := flag.String("export-dir", backend.DefaultExportDir(), "directory for exported log bundles")
	upstream := flag.String("upstream", "", "real Selenode runtime base URL (e.g. http://127.0.0.1:18765); empty serves the demo backend")
	logDir := flag.String("log-dir", "", "directory for segmented JSONL log persistence; empty keeps logs in memory only")
	logSegmentMB := flag.Int64("log-segment-mb", 4, "rotate a new log segment after this many MiB")
	logRetentionDays := flag.Int("log-retention-days", 7, "drop log segments older than N days on startup; <=0 disables age retention")
	logMaxMB := flag.Int64("log-max-mb", 64, "cap total persisted log bytes; <0 disables the cap")
	flag.Parse()

	segBytes := *logSegmentMB << 20
	maxBytes := *logMaxMB << 20
	if *logMaxMB < 0 {
		maxBytes = -1
	}
	var be backend.Backend
	source := "demo"
	if u := strings.TrimSpace(*upstream); u != "" {
		be = hostdeck.New(hostdeck.Options{
			BaseURL: u, ExportDir: *exportDir, ReadOnly: *readonly,
			LogDir: *logDir, LogSegmentBytes: segBytes, LogRetentionDays: *logRetentionDays, LogMaxBytes: maxBytes,
		})
		source = "host " + u
	} else {
		be = backend.NewDemo(backend.DemoOptions{
			ExportDir: *exportDir, ReadOnly: *readonly,
			LogDir: *logDir, LogSegmentBytes: segBytes, LogRetentionDays: *logRetentionDays, LogMaxBytes: maxBytes,
		})
	}
	defer be.Close()
	srv := &http.Server{
		Addr:              *addr,
		Handler:           httpdeck.NewServer(be),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	fmt.Fprintf(os.Stderr, "Astral Deck gateway (deck/v1) listening on http://%s\n", *addr)
	logDest := "memory"
	if strings.TrimSpace(*logDir) != "" {
		logDest = *logDir
	}
	fmt.Fprintf(os.Stderr, "source: %s  exports: %s  logs: %s  readonly=%v\n", source, *exportDir, logDest, *readonly)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
