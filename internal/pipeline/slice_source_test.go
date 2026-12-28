package pipeline_test

import (
	"context"
	"errors"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"io"
	"testing"
	"time"
)

func TestSliceSource(t *testing.T) {
	items := []events.Event{{ID: "demo_1"}, {ID: "demo_2"}}
	source := pipeline.NewSliceSource(items)
	items[0].ID = "changed"
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := source.Next(canceled); got != (events.Event{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v, %v", got, err)
	}
	expired, stop := context.WithTimeout(ctx, -time.Second)
	defer stop()
	if _, err := source.Next(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for _, id := range []string{"demo_1", "demo_2"} {
		got, err := source.Next(ctx)
		if err != nil || got.ID != id {
			t.Fatalf("want %s, got %v, %v", id, got, err)
		}
	}
	for i := 0; i < 2; i++ {
		got, err := source.Next(ctx)
		if got != (events.Event{}) || !errors.Is(err, io.EOF) {
			t.Fatalf("want EOF, got %v, %v", got, err)
		}
	}
}
