package cli

import (
	"bytes"
	"context"
	"example.org/auguard/internal/authn"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestServeArguments(t *testing.T) {
	t.Chdir("../..")
	for _, args := range [][]string{
		{"serve", "--addr", "0.0.0.0:8080"},
		{"serve", "--addr", "localhost:8080"},
		{"serve", "--addr", "127.0.0.1:65536"},
		{"serve", "--events-per-second", "-1"},
		{"serve", "extra"},
	} {
		if code := Run(context.Background(), args, nil, io.Discard, io.Discard); code != 2 {
			t.Fatal(args, code)
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var diag bytes.Buffer
	dir := filepath.Join(t.TempDir(), "tokens")
	if err := authn.Init(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if code := Run(context.Background(), []string{"serve", "--addr", listener.Addr().String(), "--tokens-file", filepath.Join(dir, "tokens.json"), "--artifact-root", "testdata/artifacts", "--db", filepath.Join(t.TempDir(), "var", "state.db")}, nil, io.Discard, &diag); code != 4 || diag.String() != "cannot bind HTTP listener\n" {
		t.Fatal(code, diag.String())
	}
}

func TestServeShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	started, stopped := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	srv := newHTTPServer(ctx, listener.Addr().String(), handler)
	if srv.ReadHeaderTimeout != 2*time.Second || srv.ReadTimeout != 5*time.Second || srv.WriteTimeout != 5*time.Second || srv.IdleTimeout != 30*time.Second || srv.MaxHeaderBytes != 16<<10 {
		t.Fatal("incorrect HTTP limits")
	}
	done := make(chan error, 1)
	go func() { done <- serveHTTP(ctx, srv, listener) }()
	client := &http.Client{Timeout: 5 * time.Second}
	go func() {
		resp, err := client.Get("http://" + listener.Addr().String())
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown exceeded five seconds")
	}
	select {
	case <-stopped:
		t.Logf("request canceled and server stopped in %s", time.Since(start))
	default:
		t.Fatal("request did not see cancellation")
	}
}
