package pipeline_test

import (
	"context"
	"encoding/json"
	"errors"
	"example.org/auguard/internal/events"
	"example.org/auguard/internal/pipeline"
	"io"
	"strings"
	"testing"
)

const record = `{"id":"demo","kind":"file","severity":6}`

func TestJSONLSource(t *testing.T) {
	s := pipeline.NewJSONLSource(strings.NewReader(record+"\r\n"+record), 65536, 2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		got, err := s.Next(context.Background())
		if err != nil || got.ID != "demo" {
			t.Fatalf("got %v, %v", got, err)
		}
	}
	if _, err := s.Next(context.Background()); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestRecordLimits(t *testing.T) {
	for _, end := range []string{"", "\n", "\r\n"} {
		line := record + strings.Repeat(" ", 65536-len(record))
		s := pipeline.NewJSONLSource(strings.NewReader(line+end), 65536, 1000)
		if _, err := s.Next(context.Background()); err != nil {
			t.Fatal(err)
		}
		s = pipeline.NewJSONLSource(strings.NewReader(line+" "+end), 65536, 1000)
		if _, err := s.Next(context.Background()); !errors.Is(err, pipeline.ErrLineTooLong) {
			t.Fatalf("want line limit, got %v", err)
		}
	}
	s := pipeline.NewJSONLSource(strings.NewReader(strings.Repeat(record+"\n", 1001)), 65536, 1000)
	for i := 0; i < 1000; i++ {
		if _, err := s.Next(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Next(context.Background()); !errors.Is(err, pipeline.ErrTooManyEvents) {
		t.Fatal(err)
	}
}

func TestDecisionJSON(t *testing.T) {
	for _, tc := range []struct {
		severity int
		want     string
	}{
		{6, `{"event_id":"demo","action":"observe","reason":"low_severity"}`},
		{7, `{"event_id":"demo","action":"review","reason":"high_severity"}`},
	} {
		e := events.Event{ID: "demo", Kind: "file", Severity: tc.severity, Message: "private"}
		decision, err := pipeline.RuleHandler{}.Handle(context.Background(), e)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(decision)
		if err != nil || string(got) != tc.want {
			t.Fatalf("got %s, %v", got, err)
		}
	}
}
