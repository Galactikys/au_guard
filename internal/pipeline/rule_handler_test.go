package pipeline_test

import (
	"context"
	"errors"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"strings"
	"testing"
)

func TestRuleHandler(t *testing.T) {
	handler := pipeline.RuleHandler{}
	for _, tc := range []struct {
		severity       int
		action, reason string
	}{
		{2, "observe", "low_severity"}, {6, "observe", "low_severity"}, {7, "review", "high_severity"}, {9, "review", "high_severity"},
	} {
		e := events.Event{ID: "demo_1", Kind: "auth", Severity: tc.severity}
		got, err := handler.Handle(context.Background(), e)
		want := events.Decision{EventID: e.ID, Action: tc.action, Reason: tc.reason}
		if err != nil || got != want {
			t.Fatalf("severity %d: got %v, %v", tc.severity, got, err)
		}
	}
}
func TestInvalidSeverity(t *testing.T) {
	e := events.Event{ID: "demo_2", Kind: "file", Severity: 99, Message: "PRIVATE_TEST_MARKER"}
	got, err := pipeline.RuleHandler{}.Handle(context.Background(), e)
	if got != (events.Decision{}) || !errors.Is(err, events.ErrInvalidEvent) {
		t.Fatalf("lost cause: %v, %v", got, err)
	}
	var field *events.ValidationError
	if !errors.As(err, &field) || field.Field != "severity" || strings.Contains(err.Error(), e.Message) {
		t.Fatal(err)
	}
}
func TestHandlerCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := pipeline.RuleHandler{}.Handle(ctx, events.Event{})
	if got != (events.Decision{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v", got, err)
	}
}
