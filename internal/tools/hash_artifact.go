package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"example.org/auguard/internal/config"
)

const (
	hashBinary      = "/usr/bin/sha256sum"
	hashOutputLimit = 4096
)

var (
	ErrHashOutput      = errors.New("invalid sha256sum output")
	ErrHashOverflow    = errors.New("sha256sum output limit exceeded")
	ErrHashExit        = errors.New("sha256sum exited unsuccessfully")
	ErrHashStart       = errors.New("sha256sum execution failed")
	ErrArtifactChanged = errors.New("artifact size changed while hashing")
)

type HashResult struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type HashArtifact struct {
	reader  *ArtifactReader
	timeout time.Duration
}

func NewHashArtifact(reader *ArtifactReader, cfg config.Config) (*HashArtifact, error) {
	if reader == nil {
		return nil, errors.New("missing artifact reader")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &HashArtifact{reader: reader, timeout: cfg.HashTimeout}, nil
}

type cappedBuffer struct {
	limit    int
	buf      bytes.Buffer
	overflow bool
}

func newCappedBuffer(limit int) *cappedBuffer {
	return &cappedBuffer{limit: max(0, limit)}
}

func (w *cappedBuffer) Write(p []byte) (int, error) {
	room := min(len(p), w.limit-w.buf.Len())
	if room > 0 {
		_, _ = w.buf.Write(p[:room])
	}
	if room < len(p) {
		w.overflow = true
	}
	return len(p), nil
}

type boundedReader struct {
	r   io.Reader
	max int64
	n   int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	left := b.max + 1 - b.n
	if left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > left {
		p = p[:left]
	}
	n, err := b.r.Read(p)
	b.n += int64(n)
	return n, err
}

func (h *HashArtifact) Run(ctx context.Context, path string) (HashResult, error) {
	return h.run(ctx, path, func(_ context.Context, cmd *exec.Cmd) error {
		return cmd.Run()
	})
}

// The runner is internal so callers cannot replace the executable or arguments.
func (h *HashArtifact) run(ctx context.Context, path string, runner func(context.Context, *exec.Cmd) error) (HashResult, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	file, size, err := h.reader.OpenRegular(ctx, path)
	if err != nil {
		return HashResult{}, err
	}
	defer file.Close()
	input := &boundedReader{r: file, max: h.reader.maxBytes}
	stdout, stderr := newCappedBuffer(hashOutputLimit), newCappedBuffer(hashOutputLimit)
	cmd := exec.CommandContext(ctx, hashBinary, "-")
	cmd.Stdin = input
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = []string{"LC_ALL=C", "LANG=C"}
	err = runner(ctx, cmd)
	if ctx.Err() != nil {
		return HashResult{}, fmt.Errorf("hash artifact: %w", ctx.Err())
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return HashResult{}, fmt.Errorf("hash artifact: %w", err)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return HashResult{}, ErrHashExit
		}
		return HashResult{}, ErrHashStart
	}
	if input.n > input.max {
		return HashResult{}, ErrArtifactTooLarge
	}
	if input.n != size {
		return HashResult{}, ErrArtifactChanged
	}
	if stdout.overflow || stderr.overflow {
		return HashResult{}, ErrHashOverflow
	}
	digest, err := parseDigest(stdout.buf.String())
	if err != nil {
		return HashResult{}, err
	}
	return HashResult{Path: path, SHA256: digest, Bytes: input.n}, nil
}

func parseDigest(output string) (string, error) {
	if len(output) != 68 || output[64:] != "  -\n" {
		return "", ErrHashOutput
	}
	for _, c := range output[:64] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", ErrHashOutput
		}
	}
	return output[:64], nil
}
