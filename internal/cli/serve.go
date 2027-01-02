package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/config"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/httpapi"
	"example.org/auguard/internal/pipeline"
	"example.org/auguard/internal/store"
	"example.org/auguard/internal/tools"
)

type ruleService struct {
	handler pipeline.RuleHandler
}

func (s *ruleService) Ingest(ctx context.Context, event events.Event) (events.Decision, error) {
	return s.handler.Handle(ctx, event)
}

func newHTTPServer(ctx context.Context, addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
}

func serve(ctx context.Context, args []string, errOut io.Writer) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(errOut)
	tokens := flags.String("tokens-file", "", "absolute path to the private token configuration")
	dbPath := flags.String("db", "./var/state.db", "SQLite database path")
	root := flags.String("artifact-root", "./var/artifacts", "trusted artifact directory")
	addr := flags.String("addr", "127.0.0.1:8080", "local address")
	limit := flags.Int("events-per-second", 0, "local POST limit, 0 disables it")
	parseErr := flags.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		return 0
	}
	if parseErr != nil || flags.NArg() != 0 || *limit < 0 {
		fmt.Fprintln(errOut, "invalid arguments")
		return 2
	}
	endpoint, err := netip.ParseAddrPort(*addr)
	if err != nil || endpoint.Addr() != netip.MustParseAddr("127.0.0.1") {
		fmt.Fprintln(errOut, "expected 127.0.0.1:port")
		return 2
	}
	records, err := authn.Load(*tokens)
	if err != nil {
		fmt.Fprintln(errOut, "invalid token configuration")
		return 4
	}
	reader, err := tools.NewArtifactReader(*root, tools.ArtifactLimit)
	if err != nil {
		fmt.Fprintln(errOut, "cannot open artifact root")
		return 4
	}
	defer reader.Close()
	hash, err := tools.NewHashArtifact(reader, config.Default())
	if err != nil {
		fmt.Fprintln(errOut, "cannot initialize hash tool")
		return 4
	}
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, err := store.Open(startup, *dbPath)
	if err != nil {
		fmt.Fprintln(errOut, "cannot initialize database")
		return 4
	}
	defer db.Close()
	core := &ruleService{}
	api := &httpapi.Server{
		Tokens: records, Store: db, Artifacts: reader, Hash: hash,
		Ingestor: core, Readiness: db, EventsPerSecond: *limit,
		Logger: slog.New(slog.NewJSONHandler(errOut, nil)),
	}
	srv := newHTTPServer(ctx, *addr, api.Handler())
	listener, err := net.Listen("tcp4", srv.Addr)
	if err != nil {
		fmt.Fprintln(errOut, "cannot bind HTTP listener")
		return 4
	}
	if err := serveHTTP(ctx, srv, listener); err != nil {
		fmt.Fprintln(errOut, "HTTP server failed")
		return 4
	}
	return 0
}

func serveHTTP(ctx context.Context, srv *http.Server, listener net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := srv.Shutdown(shutdown)
		if err != nil {
			_ = srv.Close()
		}
		serveErr := <-done
		if err != nil {
			return err
		}
		if !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	}
}
