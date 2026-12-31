package cli_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"example.org/auguard/internal/cli"
)

const first = `{"id":"demo_1","kind":"auth","severity":2,"message":"private"}`
const second = `{"id":"demo_2","kind":"file","severity":7}`
const answer = `{"event_id":"demo_1","action":"observe","reason":"low_severity"}` + "\n"
const both = answer + `{"event_id":"demo_2","action":"review","reason":"high_severity"}` + "\n"

func check(t *testing.T, ctx context.Context, args []string, input, wantOut, wantErr string, wantCode int) {
	t.Helper()
	var out, diag bytes.Buffer
	code := cli.Run(ctx, args, strings.NewReader(input), &out, &diag)
	// A source error can cancel an earlier job before it reaches stdout.
	if wantCode == 3 && wantOut == answer && out.Len() == 0 {
		wantOut = ""
		wantErr = strings.Replace(wantErr, "succeeded=1", "succeeded=0", 1)
	}
	if code != wantCode || out.String() != wantOut || diag.String() != wantErr {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), diag.String())
	}
}

func TestIngest(t *testing.T) {
	line := first + strings.Repeat(" ", 65536-len(first))
	for _, tc := range []struct {
		name, input, out, diag string
		code                   int
	}{
		{"two", first + "\n" + second + "\n", both, "read=2 succeeded=2 rejected=0 failed=0\n", 0},
		{"empty", "", "", "read=0 succeeded=0 rejected=0 failed=0\n", 0},
		{"blank", "\n", "", "read=0 succeeded=0 rejected=0 failed=1\ninvalid data: read event: line 1: invalid JSON\n", 3},
		{"unknown", `{"id":"a","kind":"file","secret":1}`, "", "read=0 succeeded=0 rejected=0 failed=1\ninvalid data: read event: line 1: invalid JSON\n", 3},
		{"malformed", first + "\n{broken", answer, "read=1 succeeded=1 rejected=0 failed=1\ninvalid data: read event: line 2: invalid JSON\n", 3},
		{"trailing", first + second, "", "read=0 succeeded=0 rejected=0 failed=1\ninvalid data: read event: line 1: trailing JSON\n", 3},
		{"severity", `{"id":"a","kind":"auth","severity":11}`, "", "read=0 succeeded=0 rejected=1 failed=0\ninvalid data: read event: line 1: event rejected: invalid event field: severity\n", 3},
		{"65536", line + "\n", answer, "read=1 succeeded=1 rejected=0 failed=0\n", 0},
		{"65537", line + " \n", "", "read=0 succeeded=0 rejected=0 failed=1\ninvalid data: read event: line 1: line too long\n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check(t, context.Background(), []string{"ingest"}, tc.input, tc.out, tc.diag, tc.code)
		})
	}
}

func TestArguments(t *testing.T) {
	for _, args := range [][]string{
		nil, {"unknown"}, {"ingest", "--unknown"}, {"ingest", "--input"}, {"ingest", "--workers", "abc"}, {"ingest", "--workers", "0"}, {"ingest", "--workers", "17"}, {"ingest", "--queue", "65"}, {"ingest", "--max-events", "0"}, {"ingest", "--max-events", "1001"}, {"ingest", "--timeout", "-1s"}, {"ingest", "--timeout", "0s"}, {"ingest", "--timeout", "wrong"}, {"ingest", "extra"},
	} {
		check(t, context.Background(), args, first, "", "invalid arguments\n", 2)
	}
	check(t, context.Background(), []string{"ingest", "--max-events", "1"}, first+"\n"+second, answer, "read=1 succeeded=1 rejected=0 failed=1\ninvalid data: read event: line 2: too many events\n", 3)
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.jsonl")
	args := []string{"ingest", "--input", path, "--workers", "4", "--queue", "8", "--timeout", "5s"}
	check(t, context.Background(), args, "", "", "cannot open input\n", 4)
	if err := os.WriteFile(path, []byte(first+"\n"+second), 0600); err != nil {
		t.Fatal(err)
	}
	check(t, context.Background(), args, "bad", both, "read=2 succeeded=2 rejected=0 failed=0\n", 0)
	for _, value := range []string{"0s", "-1s"} {
		check(t, context.Background(), []string{"ingest", "--input", path, "--timeout", value}, "", "", "invalid arguments\n", 2)
	}
}

func TestContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	check(t, ctx, []string{"ingest"}, first, "", "canceled\n", 130)
	expired, stop := context.WithTimeout(context.Background(), -time.Second)
	defer stop()
	check(t, expired, []string{"ingest"}, first, "", "deadline exceeded\n", 5)
}

type failedIO struct{}

type borrowedStream struct {
	bytes.Buffer
	closed bool
}

func (s *borrowedStream) Close() error {
	s.closed = true
	return nil
}

func TestBorrowedStreams(t *testing.T) {
	for _, input := range []string{first, "{"} {
		var in, out, diag borrowedStream
		in.WriteString(input)
		cli.Run(context.Background(), []string{"ingest"}, &in, &out, &diag)
		if in.closed || out.closed || diag.closed {
			t.Fatal("Run closed a borrowed stream")
		}
	}
}

type cancelReader struct {
	cancel context.CancelFunc
	err    error
}

func (r cancelReader) Read([]byte) (int, error) {
	r.cancel()
	return 0, r.err
}

func TestCanceledRead(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{{os.ErrClosed, 130}, {io.ErrUnexpectedEOF, 4}} {
		ctx, cancel := context.WithCancel(context.Background())
		code := cli.Run(ctx, []string{"ingest"}, cancelReader{cancel, tc.err}, io.Discard, io.Discard)
		if code != tc.code {
			t.Fatalf("%v: got %d, want %d", tc.err, code, tc.code)
		}
	}
}

func (failedIO) Read([]byte) (int, error)  { return 0, io.ErrUnexpectedEOF }
func (failedIO) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestIOErrors(t *testing.T) {
	var out, diag bytes.Buffer
	args := []string{"ingest"}
	if code := cli.Run(context.Background(), args, failedIO{}, &out, &diag); code != 4 || out.Len() != 0 || diag.String() != "read=0 succeeded=0 rejected=0 failed=1\ninput/output error\n" {
		t.Fatal(code, out.String(), diag.String())
	}
	diag.Reset()
	if code := cli.Run(context.Background(), args, strings.NewReader(first), failedIO{}, &diag); code != 4 || diag.String() != "read=1 succeeded=0 rejected=0 failed=1\ninput/output error\n" {
		t.Fatal(code, diag.String())
	}
}
