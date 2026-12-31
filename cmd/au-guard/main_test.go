package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestShutdownChild(t *testing.T) {
	if os.Getenv("AUGUARD_CHILD_MODE") != "ingest" {
		return
	}
	os.Args = []string{"au-guard", "ingest", "--input", "-", "--workers", "1", "--queue", "1"}
	os.Exit(runWithReady(func() {
		fmt.Fprintln(os.Stderr, "CHILD_READY")
	}))
}

func TestShutdownStdin(t *testing.T) {
	testShutdown(t, false, os.Interrupt)
}

func TestShutdownTerm(t *testing.T) {
	testShutdown(t, false, syscall.SIGTERM)
}

func TestShutdownStdout(t *testing.T) {
	testShutdown(t, true, os.Interrupt)
}

func pipeSize(t *testing.T, fd uintptr) int {
	t.Helper()
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_SETPIPE_SZ, 4096); errno != 0 {
		t.Fatalf("F_SETPIPE_SZ: %v", errno)
	}
	size, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETPIPE_SZ, 0)
	if errno != 0 {
		t.Fatalf("F_GETPIPE_SZ: %v", errno)
	}
	return int(size)
}

func waitForFullPipe(t *testing.T, reader *os.File, capacity int) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		var queued int32
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, reader.Fd(), syscall.TIOCINQ, uintptr(unsafe.Pointer(&queued)))
		if errno != 0 {
			t.Fatalf("TIOCINQ: %v", errno)
		}
		if queued > 0 && capacity-int(queued) < 64 {
			t.Logf("stdout: queued=%d capacity=%d free=%d next=64", queued, capacity, capacity-int(queued))
			return
		}
		select {
		case <-poll.C:
		case <-timer.C:
			t.Fatalf("stdout pipe did not fill: queued=%d capacity=%d", queued, capacity)
		}
	}
}

func testShutdown(t *testing.T, blockOutput bool, sig os.Signal) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestShutdownChild$")
	cmd.Env = append(os.Environ(), "AUGUARD_CHILD_MODE=ingest")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	diag, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer diag.Close()
	var reader, writer *os.File
	var capacity int
	if blockOutput {
		reader, writer, err = os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		defer writer.Close()
		capacity = pipeSize(t, writer.Fd())
		cmd.Stdout = writer
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var inputDone chan struct{}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		_ = in.Close()
		if inputDone != nil {
			<-inputDone
		}
	}()
	if writer != nil {
		_ = writer.Close()
	}
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(diag).ReadString('\n')
		ready <- line
	}()
	select {
	case line := <-ready:
		if line != "CHILD_READY\n" {
			t.Fatalf("unexpected child response %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child did not signal readiness")
	}
	if blockOutput {
		inputDone = make(chan struct{})
		go func() {
			defer close(inputDone)
			for i := 1; i <= 1000; i++ {
				if _, err := fmt.Fprintf(in, "{\"id\":\"e%04d\",\"kind\":\"auth\",\"severity\":1,\"message\":\"x\"}\n", i); err != nil {
					return
				}
			}
		}()
		waitForFullPipe(t, reader, capacity)
	}
	started := time.Now()
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		waited = true
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		waited = true
		t.Fatal("child did not stop within 3s")
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 130 {
		t.Fatalf("signal %v: expected exit 130, got %v", sig, err)
	}
	t.Logf("signal=%v exit=%d elapsed=%v", sig, exit.ExitCode(), time.Since(started))
}
