package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"example.org/auguard/internal/cli"
)

func dupStream(fd int, name string) (*os.File, error) {
	dupFD, err := syscall.Dup(fd)
	if err != nil {
		return nil, err
	}
	if err := syscall.SetNonblock(dupFD, true); err != nil {
		_ = syscall.Close(dupFD)
		return nil, err
	}
	file := os.NewFile(uintptr(dupFD), name)
	if file == nil {
		_ = syscall.Close(dupFD)
		return nil, fmt.Errorf("cannot wrap fd %d", fd)
	}
	return file, nil
}

func run() int {
	return runWithReady(nil)
}

func runWithReady(ready func()) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		return cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	}
	in, err := dupStream(0, "stdin")
	if err != nil {
		fmt.Fprintln(os.Stderr, "не удалось подготовить stdin")
		return 4
	}
	defer in.Close()
	out, err := dupStream(1, "stdout")
	if err != nil {
		fmt.Fprintln(os.Stderr, "не удалось подготовить stdout")
		return 4
	}
	defer out.Close()

	finished := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			_ = in.Close()
			_ = out.Close()
		case <-finished:
		}
	}()
	if ready != nil {
		ready()
	}
	code := cli.Run(ctx, os.Args[1:], in, out, os.Stderr)
	close(finished)
	<-watcherDone
	return code
}

func main() { os.Exit(run()) }
