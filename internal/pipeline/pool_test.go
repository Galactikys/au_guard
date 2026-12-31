package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
)

type handlerFunc func(context.Context, events.Event) (events.Decision, error)

func (f handlerFunc) Handle(ctx context.Context, e events.Event) (events.Decision, error) {
	return f(ctx, e)
}

type sourceFunc func(context.Context) (events.Event, error)

func (f sourceFunc) Next(ctx context.Context) (events.Event, error) { return f(ctx) }

type countingSource struct {
	count atomic.Int32
	limit int
}

func (s *countingSource) Next(ctx context.Context) (events.Event, error) {
	if err := ctx.Err(); err != nil {
		return events.Event{}, err
	}
	if int(s.count.Load()) >= s.limit {
		return events.Event{}, io.EOF
	}
	return events.Event{ID: strconv.Itoa(int(s.count.Add(1)) - 1), Kind: "file"}, nil
}

func TestFast(t *testing.T) {
	checkPoolStats(t, 4, 2, 10)
}

func TestPoolStats(t *testing.T) {
	checkPoolStats(t, 8, 1, 500)
}

func checkPoolStats(t *testing.T, workers, queue, count int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var ids []string
	stats, err := pipeline.Process(ctx, &countingSource{limit: count}, pipeline.RuleHandler{}, workers, queue, func(d events.Decision) error {
		ids = append(ids, d.EventID)
		return nil
	})
	if err != nil || stats.Read != count || stats.Succeeded != count || stats.Rejected != 0 || stats.Failed != 0 || stats.MaxActive < 1 || stats.MaxActive > workers || len(ids) != count {
		t.Fatal(stats, err, len(ids))
	}
	for i, id := range ids {
		if id != strconv.Itoa(i) {
			t.Fatal(ids)
		}
	}
}

func TestPoolCancellationDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	exited := make(chan struct{})
	handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
		defer close(exited)
		<-ctx.Done()
		return events.Decision{}, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		_, err := pipeline.Process(ctx, &countingSource{limit: 10}, handler, 1, 1, func(events.Decision) error { return nil })
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pool did not stop after deadline")
	}
	select {
	case <-exited:
	default:
		t.Fatal("handler did not finish before Process returned")
	}
}

func TestPoolCanceledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	canceled, stop := context.WithCancel(ctx)
	stop()
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 100; i++ {
			src := &countingSource{limit: 3}
			stats, err := pipeline.Process(canceled, src, pipeline.RuleHandler{}, 2, 1, func(events.Decision) error { return nil })
			if !errors.Is(err, context.Canceled) || stats != (pipeline.Stats{}) || src.count.Load() != 0 {
				done <- fmt.Errorf("run %d: %+v, %v", i, stats, err)
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestPoolCancelFullQueue(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{})
	queued := make(chan struct{})
	exited := make(chan struct{})
	src := &countingSource{limit: 10}
	source := sourceFunc(func(ctx context.Context) (events.Event, error) {
		event, err := src.Next(ctx)
		if event.ID == "1" {
			close(queued)
		}
		return event, err
	})
	handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
		close(started)
		defer close(exited)
		<-ctx.Done()
		return events.Decision{}, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		_, err := pipeline.Process(run, source, handler, 1, 1, func(events.Decision) error { return nil })
		done <- err
	}()
	for _, ready := range []chan struct{}{started, queued} {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || src.count.Load() != 2 {
			t.Fatal(err, src.count.Load())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-exited:
	default:
		t.Fatal("worker still running")
	}
}

func TestBackpressure(t *testing.T) {
	for _, workers := range []int{1, 3} {
		t.Run(strconv.Itoa(workers), func(t *testing.T) {
			queue := workers - 1
			if queue == 0 {
				queue = 1
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			src := &countingSource{limit: 10}
			release := make(chan struct{})
			started := make(chan struct{})
			later := make(chan struct{}, 10)
			handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
				if e.ID == "0" {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return events.Decision{}, ctx.Err()
					}
				} else {
					later <- struct{}{}
				}
				return events.Decision{EventID: e.ID}, nil
			})
			var ids []string
			done := make(chan struct{})
			var stats pipeline.Stats
			var err error
			go func() {
				defer close(done)
				stats, err = pipeline.Process(ctx, src, handler, workers, queue, func(d events.Decision) error { ids = append(ids, d.EventID); return nil })
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if workers == 3 {
				for i := 0; i < 4; i++ {
					select {
					case <-later:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
			}
			if n := int(src.count.Load()); n > workers+queue || workers == 3 && n != 5 {
				t.Fatalf("reads while blocked: %d", n)
			}
			close(release)
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err != nil || stats.Read != 10 || stats.Succeeded != 10 || stats.MaxActive > workers || len(ids) != 10 {
				t.Fatal(stats, err, ids)
			}
			for i, id := range ids {
				if id != strconv.Itoa(i) {
					t.Fatal(ids)
				}
			}
		})
	}
}

func TestReverseCompletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	gates := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	ready := make(chan int, 3)
	finished := make(chan int, 3)
	handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
		i, _ := strconv.Atoi(e.ID)
		ready <- i
		select {
		case <-gates[i]:
		case <-ctx.Done():
			return events.Decision{}, ctx.Err()
		}
		finished <- i
		return events.Decision{EventID: e.ID}, nil
	})
	go func() {
		for range gates {
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
		}
		for i := 2; i >= 0; i-- {
			close(gates[i])
			select {
			case <-finished:
			case <-ctx.Done():
				return
			}
		}
	}()
	var ids []string
	stats, err := pipeline.Process(ctx, &countingSource{limit: 3}, handler, 3, 2, func(d events.Decision) error { ids = append(ids, d.EventID); return nil })
	if err != nil || stats.MaxActive != 3 || !slices.Equal(ids, []string{"0", "1", "2"}) {
		t.Fatal(stats, err, ids)
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	src := &countingSource{limit: 10}
	emit := func(events.Decision) error { return nil }
	stats, err := pipeline.Process(ctx, src, pipeline.RuleHandler{}, 3, 2, emit)
	if !errors.Is(err, context.Canceled) || stats != (pipeline.Stats{}) || src.count.Load() != 0 {
		t.Fatal(stats, err)
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
		if e.ID == "1" {
			cancel()
		}
		return events.Decision{}, ctx.Err()
	})
	stats, err = pipeline.Process(ctx, src, handler, 3, 2, emit)
	if !errors.Is(err, context.Canceled) || stats.Failed != 0 {
		t.Fatal(stats, err)
	}
}

func TestSinkFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sinkErr := errors.New("sink failure")
	started := make(chan struct{})
	exited := make(chan struct{})
	handler := handlerFunc(func(ctx context.Context, e events.Event) (events.Decision, error) {
		if e.ID == "1" {
			close(started)
			defer close(exited)
			<-ctx.Done()
			return events.Decision{}, ctx.Err()
		}
		select {
		case <-started:
		case <-ctx.Done():
			return events.Decision{}, ctx.Err()
		}
		return events.Decision{EventID: e.ID}, nil
	})
	calls := 0
	stats, err := pipeline.Process(ctx, &countingSource{limit: 10}, handler, 3, 2, func(d events.Decision) error { calls++; return sinkErr })
	if !errors.Is(err, sinkErr) || stats.Failed != 1 || stats.Succeeded != 0 || calls != 1 {
		t.Fatal(stats, err, calls)
	}
	select {
	case <-exited:
	default:
		t.Fatal("worker still running")
	}
}

func TestSourceErrors(t *testing.T) {
	for _, tc := range []struct {
		input            string
		cause            error
		rejected, failed int
	}{
		{record + "\n" + `{"id":"a","kind":"file","severity":11}`, pipeline.ErrRejected, 1, 0},
		{record + "\n{", pipeline.ErrInvalidJSON, 0, 1},
	} {
		src := pipeline.NewJSONLSource(strings.NewReader(tc.input), 65536, 1000)
		stats, err := pipeline.Process(context.Background(), src, pipeline.RuleHandler{}, 3, 2, func(events.Decision) error { return nil })
		if !errors.Is(err, tc.cause) || stats.Read != 1 || stats.Rejected != tc.rejected || stats.Failed != tc.failed {
			t.Fatal(stats, err)
		}
		if tc.rejected == 1 && !errors.Is(err, events.ErrInvalidEvent) {
			t.Fatal(err)
		}
	}
	src := sourceFunc(func(context.Context) (events.Event, error) { return events.Event{}, io.ErrUnexpectedEOF })
	stats, err := pipeline.Process(context.Background(), src, pipeline.RuleHandler{}, 1, 1, func(events.Decision) error { return nil })
	if !errors.Is(err, io.ErrUnexpectedEOF) || stats.Failed != 1 || stats.Read != 0 || stats.Rejected != 0 {
		t.Fatal(stats, err)
	}
}

func TestHandlerFailure(t *testing.T) {
	cause := fmt.Errorf("handler failure")
	handler := handlerFunc(func(context.Context, events.Event) (events.Decision, error) { return events.Decision{}, cause })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stats, err := pipeline.Process(ctx, &countingSource{limit: 10}, handler, 3, 2, func(events.Decision) error { return nil })
	if !errors.Is(err, cause) || stats.Failed != 1 || stats.Succeeded != 0 {
		t.Fatal(stats, err)
	}
}
