package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"example.org/auguard/internal/authn"
	"example.org/auguard/internal/config"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"example.org/auguard/internal/store"
)

// Run dispatches a command. Only ingest decisions are written to out.
func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) > 0 && args[0] == "migrate" {
		flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		path := flags.String("db", "./var/state.db", "SQLite database path")
		dry := flags.Bool("dry-run", false, "show pending migrations")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || !*dry || *path == "" {
			return 2
		}
		versions, err := store.Plan(ctx, *path)
		if err != nil {
			fmt.Fprintln(errOut, "cannot inspect database")
			return 4
		}
		fmt.Fprintf(out, "pending=%v changes=%d\n", versions, len(versions))
		return 0
	}
	if len(args) > 1 && args[0] == "token" && args[1] == "init" {
		flags := flag.NewFlagSet("token init", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		dir := flags.String("out-dir", "", "private token directory")
		if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *dir == "" {
			fmt.Fprintln(errOut, "invalid arguments")
			return 2
		}
		if err := authn.Init(*dir, out); err != nil {
			fmt.Fprintln(errOut, "cannot initialize tokens")
			return 4
		}
		return 0
	}
	if len(args) > 0 && args[0] == "serve" {
		return serve(ctx, args[1:], errOut)
	}
	cfg := config.Default()
	flags := flag.NewFlagSet("ingest", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	input := flags.String("input", "-", "JSONL file or - for stdin")
	flags.IntVar(&cfg.Workers, "workers", cfg.Workers, "worker count")
	flags.IntVar(&cfg.Queue, "queue", cfg.Queue, "queue capacity")
	flags.IntVar(&cfg.MaxEvents, "max-events", cfg.MaxEvents, "maximum event count")
	flags.DurationVar(&cfg.Timeout, "timeout", cfg.Timeout, "command timeout")
	if len(args) == 0 || args[0] != "ingest" || flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *input == "" || cfg.Validate() != nil {
		fmt.Fprintln(errOut, "invalid arguments")
		return 2
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return failure(errOut, err)
	}
	if *input != "-" {
		file, err := os.Open(*input)
		if err != nil {
			fmt.Fprintln(errOut, "cannot open input")
			return 4
		}
		defer file.Close()
		in = file
	}
	source := pipeline.NewJSONLSource(in, cfg.MaxLineBytes, cfg.MaxEvents)
	enc := json.NewEncoder(out)
	stats, err := pipeline.Process(ctx, source, pipeline.RuleHandler{}, cfg.Workers, cfg.Queue, func(d events.Decision) error { return enc.Encode(d) })
	fmt.Fprintf(errOut, "read=%d succeeded=%d rejected=%d failed=%d\n", stats.Read, stats.Succeeded, stats.Rejected, stats.Failed)
	if err != nil {
		if ctx.Err() != nil && (errors.Is(err, os.ErrClosed) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return failure(errOut, ctx.Err())
		}
		return failure(errOut, err)
	}
	return 0
}

func failure(errOut io.Writer, err error) int {
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(errOut, "canceled")
		return 130
	case errors.Is(err, context.DeadlineExceeded):
		fmt.Fprintln(errOut, "deadline exceeded")
		return 5
	case errors.Is(err, events.ErrInvalidEvent), errors.Is(err, pipeline.ErrInvalidJSON), errors.Is(err, pipeline.ErrTrailingJSON), errors.Is(err, pipeline.ErrLineTooLong), errors.Is(err, pipeline.ErrTooManyEvents):
		fmt.Fprintln(errOut, "invalid data:", err)
		return 3
	default:
		fmt.Fprintln(errOut, "input/output error")
		return 4
	}
}
