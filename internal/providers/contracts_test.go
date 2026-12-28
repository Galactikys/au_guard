package providers_test

import (
	"context"
	"errors"
	"example.org/auguard/internal/providers"
	"testing"
)

func TestReplayModel(t *testing.T) {
	want := providers.Response{Text: "fixture"}
	model := providers.ReplayModel{Answer: want}
	req := providers.Request{Prompt: "demo"}
	got, err := model.Complete(context.Background(), req)
	if err != nil || got != want {
		t.Fatalf("got %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err = model.Complete(ctx, req)
	if got != (providers.Response{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v", got, err)
	}
}
