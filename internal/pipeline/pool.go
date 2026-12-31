package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"example.org/auguard/internal/config"
	"example.org/auguard/internal/events"
)

type job struct {
	index int
	event events.Event
}

type result struct {
	index    int
	decision events.Decision
	err      error
}

type Stats struct {
	Read, Succeeded, Rejected, Failed int
	MaxActive                         int
}

type producerSummary struct {
	Read, Rejected int
}

type activity struct {
	active, peak atomic.Int32
}

func (a *activity) handle(ctx context.Context, handler EventHandler, j job) result {
	n := a.active.Add(1)
	defer a.active.Add(-1)
	for peak := a.peak.Load(); n > peak && !a.peak.CompareAndSwap(peak, n); peak = a.peak.Load() {
	}
	decision, err := handler.Handle(ctx, j.event)
	return result{j.index, decision, err}
}

func produce(ctx context.Context, src EventSource, jobs chan<- job, permits chan struct{}, fail func(error)) (summary producerSummary) {
	defer close(jobs)
	for {
		select {
		case <-ctx.Done():
			return
		case permits <- struct{}{}:
		}
		if ctx.Err() != nil {
			<-permits
			return
		}
		event, err := src.Next(ctx)
		if err != nil {
			<-permits
			if errors.Is(err, ErrRejected) {
				summary.Rejected++
			}
			if !errors.Is(err, io.EOF) {
				fail(fmt.Errorf("read event: %w", err))
			}
			return
		}
		j := job{summary.Read, event}
		summary.Read++
		select {
		case jobs <- j:
		case <-ctx.Done():
			<-permits
			return
		}
	}
}

func worker(ctx context.Context, handler EventHandler, jobs <-chan job, results chan<- result, active *activity) {
	for {
		select {
		case <-ctx.Done():
			return
		case j, ok := <-jobs:
			if !ok || ctx.Err() != nil {
				return
			}
			r := active.handle(ctx, handler, j)
			select {
			case results <- r:
			case <-ctx.Done():
				return
			}
		}
	}
}

// Process limits outstanding reads and emits decisions in source order.
func Process(parent context.Context, src EventSource, handler EventHandler, workers, queue int, emit func(events.Decision) error) (Stats, error) {
	if src == nil || handler == nil || emit == nil {
		return Stats{}, errors.New("missing pipeline dependency")
	}
	cfg := config.Default()
	cfg.Workers, cfg.Queue = workers, queue
	if err := cfg.Validate(); err != nil {
		return Stats{}, err
	}
	if err := parent.Err(); err != nil {
		return Stats{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	jobs := make(chan job, queue)
	results := make(chan result, workers)
	permits := make(chan struct{}, workers+queue)
	summaries := make(chan producerSummary, 1)
	firstErr := make(chan error, 1)
	var once sync.Once
	fail := func(err error) { once.Do(func() { firstErr <- err; cancel() }) }

	var active activity
	var group, done sync.WaitGroup
	done.Add(2)
	go func() {
		defer done.Done()
		summaries <- produce(ctx, src, jobs, permits, fail)
	}()
	group.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer group.Done()
			worker(ctx, handler, jobs, results, &active)
		}()
	}
	go func() {
		defer done.Done()
		group.Wait()
		close(results)
	}()

	var stats Stats
	var cause error
	pending := make(map[int]events.Decision)
	discard := func(err error) {
		cause = err
		for index := range pending {
			delete(pending, index)
			<-permits
		}
	}
	stop := func(err error) { fail(err); discard(<-firstErr) }
	for results != nil {
		if cause != nil {
			for range results {
				<-permits
			}
			break
		}
		select {
		case err := <-firstErr:
			discard(err)
		case <-ctx.Done():
			stop(ctx.Err())
		case r, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			if r.err != nil {
				<-permits
				stop(r.err)
				continue
			}
			pending[r.index] = r.decision
			for {
				decision, ready := pending[stats.Succeeded]
				if !ready {
					break
				}
				if err := ctx.Err(); err != nil {
					stop(err)
					break
				}
				if err := emit(decision); err != nil {
					stop(fmt.Errorf("write decision: %w", err))
					break
				}
				delete(pending, stats.Succeeded)
				stats.Succeeded++
				<-permits
			}
		}
	}
	summary := <-summaries
	done.Wait()
	stats.Read, stats.Rejected = summary.Read, summary.Rejected
	stats.MaxActive = int(active.peak.Load())
	if cause == nil {
		select {
		case cause = <-firstErr:
		default:
			cause = parent.Err()
		}
	}
	// Closing an owned stream to unblock I/O is a consequence of cancellation.
	if parent.Err() != nil && errors.Is(cause, os.ErrClosed) {
		cause = parent.Err()
	}
	if cause != nil && !errors.Is(cause, ErrRejected) && !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
		stats.Failed = 1
	}
	return stats, cause
}
