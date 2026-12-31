package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"example.org/auguard/internal/config"
	"example.org/auguard/internal/events"
)

const alphaDigest = "a5063a52898ce0d67a3ebed2dc17398783a76f42143c68a0466c22ef1c3c258b"

func hashFixture(t *testing.T) (*HashArtifact, string) {
	t.Helper()
	r, dir := fixture(t)
	h, err := NewHashArtifact(r, config.Default())
	if err != nil {
		t.Fatal(err)
	}
	return h, dir
}

func TestHashArtifact(t *testing.T) {
	h, _ := hashFixture(t)
	got, err := h.Run(context.Background(), "alpha.txt")
	want := HashResult{Path: "alpha.txt", SHA256: alphaDigest, Bytes: int64(len(alpha))}
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	t.Logf("%s bytes=%d sha256=%s", got.Path, got.Bytes, got.SHA256)
}

func TestHashParallel(t *testing.T) {
	h, _ := hashFixture(t)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			got, err := h.Run(context.Background(), "alpha.txt")
			if err == nil && (got.SHA256 != alphaDigest || got.Bytes != int64(len(alpha))) {
				err = errors.New("unexpected parallel result")
			}
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestHashBoundaries(t *testing.T) {
	h, dir := hashFixture(t)
	if err := os.Symlink("../outside.txt", filepath.Join(dir, "escape-link.txt")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside.txt", filepath.Join(filepath.Dir(dir), "outside.txt"), "nested", "escape-link.txt", "missing"} {
		_, err := h.run(context.Background(), path, func(context.Context, *exec.Cmd) error {
			t.Fatal("invalid artifact reached runner")
			return nil
		})
		if err == nil {
			t.Fatal(path)
		}
	}
}

func TestHashInjection(t *testing.T) {
	h, _ := hashFixture(t)
	marker := filepath.Join(t.TempDir(), "should-not-exist")
	for _, path := range []string{"alpha.txt; touch " + marker, "$(touch " + marker + ")"} {
		if _, err := h.Run(context.Background(), path); err == nil {
			t.Fatal("accepted injection string")
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected marker", err)
		}
		t.Logf("rejected %q; marker absent", path)
	}
}

func TestCappedBuffer(t *testing.T) {
	for _, sizes := range [][]int{{4096}, {4097}, {1024, 3072}, {2000, 2097, 1}} {
		w := newCappedBuffer(4096)
		var total int
		for i, size := range sizes {
			n, err := w.Write(bytes.Repeat([]byte{byte(i)}, size))
			if n != size || err != nil {
				t.Fatal(n, err)
			}
			total += size
		}
		if w.buf.Len() != min(total, 4096) || w.overflow != (total > 4096) {
			t.Fatal(w.buf.Len(), w.overflow)
		}
		t.Logf("written=%d retained=%d overflow=%t", total, w.buf.Len(), w.overflow)
	}
}

func TestHashCommand(t *testing.T) {
	h, _ := hashFixture(t)
	got, err := h.run(context.Background(), "alpha.txt", func(ctx context.Context, cmd *exec.Cmd) error {
		if cmd.Path != "/usr/bin/sha256sum" || !slices.Equal(cmd.Args, []string{cmd.Path, "-"}) ||
			!slices.Equal(cmd.Env, []string{"LC_ALL=C", "LANG=C"}) || cmd.Dir != "" || cmd.Stdout == cmd.Stderr {
			t.Fatal("unexpected command configuration")
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("missing deadline")
		}
		input, err := io.ReadAll(cmd.Stdin)
		if err != nil || string(input) != alpha {
			t.Fatal("wrong stdin", err)
		}
		t.Logf("argv=%q env=%q stdin=%d stdout=%d stderr=%d", cmd.Args, cmd.Env, len(input), cmd.Stdout.(*cappedBuffer).limit, cmd.Stderr.(*cappedBuffer).limit)
		_, err = fmt.Fprintln(cmd.Stdout, alphaDigest+"  -")
		return err
	})
	if err != nil || got.SHA256 != alphaDigest {
		t.Fatal(got, err)
	}
}

func TestHashTimeout(t *testing.T) {
	h, _ := hashFixture(t)
	cfg := config.Default()
	cfg.HashTimeout = 2*time.Second + time.Nanosecond
	if _, err := NewHashArtifact(h.reader, cfg); !errors.Is(err, config.ErrInvalidConfig) {
		t.Fatal(err)
	}
	cfg.HashTimeout = 20 * time.Millisecond
	h, err := NewHashArtifact(h.reader, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.run(context.Background(), "alpha.txt", func(ctx context.Context, cmd *exec.Cmd) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	t.Logf("configured timeout=%s: %v", cfg.HashTimeout, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.Run(ctx, "alpha.txt"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestHashErrors(t *testing.T) {
	h, _ := hashFixture(t)
	for _, tc := range []struct {
		err, want error
	}{
		{&exec.ExitError{}, ErrHashExit},
		{errors.New("internal detail"), ErrHashStart},
	} {
		_, err := h.run(context.Background(), "alpha.txt", func(_ context.Context, cmd *exec.Cmd) error {
			fmt.Fprint(cmd.Stderr, "internal detail")
			return tc.err
		})
		if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "internal detail") {
			t.Fatal(err)
		}
	}
	for _, output := range []string{alphaDigest, strings.ToUpper(alphaDigest) + "  -\n", alphaDigest + "  file\n", alphaDigest + "  -\n\n", strings.Repeat("x", 64) + "  -\n", alphaDigest + "  -\nextra"} {
		if _, err := parseDigest(output); !errors.Is(err, ErrHashOutput) {
			t.Fatal(output)
		}
	}
	for _, stream := range []string{"stdout", "stderr"} {
		_, err := h.run(context.Background(), "alpha.txt", func(_ context.Context, cmd *exec.Cmd) error {
			io.Copy(io.Discard, cmd.Stdin)
			fmt.Fprintln(cmd.Stdout, alphaDigest+"  -")
			w := cmd.Stdout
			if stream == "stderr" {
				w = cmd.Stderr
			}
			_, err := w.Write(make([]byte, 4097))
			return err
		})
		if !errors.Is(err, ErrHashOverflow) {
			t.Fatal(stream, err)
		}
	}
}

func TestHashGrowth(t *testing.T) {
	h, dir := hashFixture(t)
	path := filepath.Join(dir, "alpha.txt")
	for _, size := range []int{ArtifactLimit, ArtifactLimit + 1} {
		if err := os.WriteFile(path, make([]byte, ArtifactLimit), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := h.run(context.Background(), "alpha.txt", func(_ context.Context, cmd *exec.Cmd) error {
			if err := os.Truncate(path, int64(size)); err != nil {
				return err
			}
			return cmd.Run()
		})
		if size == ArtifactLimit && (err != nil || got.Bytes != ArtifactLimit) {
			t.Fatal(got, err)
		}
		if size > ArtifactLimit && (!errors.Is(err, ErrArtifactTooLarge) || got != (HashResult{})) {
			t.Fatal(got, err)
		}
		t.Logf("actual size=%d: %v", size, err)
	}
}

func TestHashReport(t *testing.T) {
	h, dir := hashFixture(t)
	ctx := context.Background()
	event := events.Event{ID: "demo_1", Kind: "file", Artifact: "alpha.txt", Message: "; rm -rf ..."}
	if err := h.reader.WriteReport(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := h.HashReport(ctx, event); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "report.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report ArtifactReport
	if err := json.Unmarshal(before, &report); err != nil || report.Hash == nil || report.Hash.SHA256 != alphaDigest || report.ResultCode == nil || *report.ResultCode != 0 || bytes.Contains(before, []byte(event.Message)) {
		t.Fatal(report, err)
	}
	t.Logf("hash_artifact: path=%s bytes=%d result_code=%d", report.Hash.Path, report.Hash.Bytes, *report.ResultCode)
	event.Artifact = "missing.txt"
	if err := h.HashReport(ctx, event); err == nil {
		t.Fatal("expected missing file error")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("report changed after failed hash")
	}
	t.Log("failed hash: report unchanged")
}

func ExampleHashArtifact() {
	r, err := NewArtifactReader("../../testdata/artifacts", ArtifactLimit)
	if err != nil {
		panic(err)
	}
	defer r.Close()
	h, err := NewHashArtifact(r, config.Default())
	if err != nil {
		panic(err)
	}
	result, err := h.Run(context.Background(), "alpha.txt")
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Path, result.Bytes, result.SHA256)
	// Output: alpha.txt 20 a5063a52898ce0d67a3ebed2dc17398783a76f42143c68a0466c22ef1c3c258b
}
