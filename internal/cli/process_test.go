package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"testing"
)

type testHandler struct{}

func (testHandler) Handle(_ context.Context, e events.Event) (events.Decision, error) {
	return events.Decision{EventID: e.ID, Action: "observe", Reason: "test_rule"}, nil
}
func TestReplaceHandler(t *testing.T) {
	var out bytes.Buffer
	source := pipeline.NewSliceSource([]events.Event{{ID: "demo_2", Kind: "file", Severity: 7}})
	if _, err := pipeline.Process(context.Background(), source, testHandler{}, 2, 1, func(d events.Decision) error { return json.NewEncoder(&out).Encode(d) }); err != nil {
		t.Fatal(err)
	}
	var got events.Decision
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := events.Decision{EventID: "demo_2", Action: "observe", Reason: "test_rule"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
func TestEmptySource(t *testing.T) {
	var out bytes.Buffer
	if _, err := pipeline.Process(context.Background(), pipeline.NewSliceSource(nil), pipeline.RuleHandler{}, 2, 1, func(d events.Decision) error { return json.NewEncoder(&out).Encode(d) }); err != nil || out.Len() != 0 {
		t.Fatalf("output %q, err %v", out.String(), err)
	}
}
