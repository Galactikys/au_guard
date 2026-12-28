package events_test

import (
	"errors"
	"example.org/auguard/internal/events"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	cases := []struct {
		name   string
		change func(*events.Event)
		field  string
	}{
		{"ID_1", func(e *events.Event) { e.ID = "" }, "id"},
		{"ID_2", func(e *events.Event) { e.ID = strings.Repeat("a", 64) }, ""},
		{"ID_3", func(e *events.Event) { e.ID = strings.Repeat("a", 65) }, "id"},
		{"ID_4", func(e *events.Event) { e.ID = "a b" }, "id"},
		{"ID_5", func(e *events.Event) { e.ID = "я" }, "id"},
		{"ID_6", func(e *events.Event) { e.ID = "A-z_09" }, ""},
		{"Kind_1", func(e *events.Event) { e.Kind = "auth" }, ""},
		{"Kind_2", func(e *events.Event) { e.Kind = "file" }, ""},
		{"Kind_3", func(e *events.Event) { e.Kind = "process" }, ""},
		{"Kind_4", func(e *events.Event) { e.Kind = "unknown" }, "kind"},
		{"Severity_1", func(e *events.Event) { e.Severity = 0 }, ""},
		{"Severity_2", func(e *events.Event) { e.Severity = 10 }, ""},
		{"Severity_3", func(e *events.Event) { e.Severity = -1 }, "severity"},
		{"Severity_4", func(e *events.Event) { e.Severity = 11 }, "severity"},
		{"Message_1", func(e *events.Event) { e.Message = strings.Repeat("a", 4096) }, ""},
		{"Message_2", func(e *events.Event) { e.Message = strings.Repeat("a", 4097) }, "message"},
		{"Message_3", func(e *events.Event) { e.Message = strings.Repeat("я", 2048) }, ""},
		{"Message_4", func(e *events.Event) { e.Message = strings.Repeat("я", 2049) }, "message"},
		{"Message_5", func(e *events.Event) { e.Message = string([]byte{0xff}) }, "message"},
		{"Artifact_1", func(e *events.Event) { e.Artifact = "" }, ""},
		{"Artifact_2", func(e *events.Event) { e.Artifact = "reports/a.json" }, ""},
		{"Artifact_3", func(e *events.Event) { e.Artifact = strings.Repeat("a", 256) }, ""},
		{"Artifact_4", func(e *events.Event) { e.Artifact = strings.Repeat("a", 257) }, "artifact"},
		{"Artifact_5", func(e *events.Event) { e.Artifact = "/tmp/a" }, "artifact"},
		{"Artifact_6", func(e *events.Event) { e.Artifact = ".." }, "artifact"},
		{"Artifact_7", func(e *events.Event) { e.Artifact = "../a" }, "artifact"},
		{"Artifact_8", func(e *events.Event) { e.Artifact = "a/../b" }, "artifact"},
		{"Artifact_9", func(e *events.Event) { e.Artifact = "a\\b" }, "artifact"},
		{"Artifact_10", func(e *events.Event) { e.Artifact = "a\x00b" }, "artifact"},
		{"Artifact_11", func(e *events.Event) { e.Artifact = "a..b" }, ""},
		{"first_error", func(e *events.Event) { e.ID = ""; e.Kind = "invalid" }, "id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := events.Event{ID: "demo_1", Kind: "auth", Severity: 2}
			tc.change(&e)
			err := e.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var fieldErr *events.ValidationError
			if !errors.Is(err, events.ErrInvalidEvent) || !errors.As(err, &fieldErr) || fieldErr.Field != tc.field {
				t.Fatalf("want field %q, got %v", tc.field, err)
			}
		})
	}
}
func TestPrivateMessage(t *testing.T) {
	e := events.Event{ID: "demo_1", Kind: "auth", Severity: 99, Message: "PRIVATE_TEST_MARKER"}
	err := e.Validate()
	if !errors.Is(err, events.ErrInvalidEvent) || strings.Contains(err.Error(), e.Message) {
		t.Fatalf("unsafe validation result: %v", err)
	}
}
