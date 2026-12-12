package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/config"
)

func TestVideoHelperProcess(t *testing.T) {
	marker := -1
	for i, arg := range os.Args {
		if arg == "--video-helper" {
			marker = i
			break
		}
	}
	if marker < 0 {
		return
	}
	mode, pidPath := os.Args[marker+1], os.Args[marker+2]
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		os.Exit(2)
	}
	frame := []byte{0, 1, 2, 3, 4, 5}
	switch mode {
	case "partial":
		for _, part := range [][]byte{frame[:1], frame[1:3], frame[3:], {9, 9, 9}} {
			if _, err := os.Stdout.Write(part); err != nil {
				os.Exit(3)
			}
		}
	case "blocked":
		if _, err := os.Stdout.Write(frame); err != nil {
			os.Exit(3)
		}
		<-time.NewTimer(time.Minute).C
	case "burst":
		if _, err := os.Stdout.Write(bytes.Repeat(frame, 10000)); err != nil {
			os.Exit(3)
		}
		<-time.NewTimer(time.Minute).C
	case "empty":
	default:
		os.Exit(4)
	}
	os.Exit(0)
}

func helperVideo(t *testing.T, mode string) (config.Video, string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("video command sources require sh")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(t.TempDir(), "source.pid")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	quote := func(s string) string { return "'" + strings.ReplaceAll(filepath.ToSlash(s), "'", "'\"'\"'") + "'" }
	command := "exec " + quote(exe) + " -test.run=^TestVideoHelperProcess$ -- --video-helper " + quote(mode) + " " + quote(pidPath)
	return config.Video{SourceCMD: command, Width: 2, Height: 2, FPS: 60}, pidPath
}

func videoContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	limit := time.Now().Add(5 * time.Second)
	if deadline, ok := t.Deadline(); ok && deadline.Before(limit) {
		limit = deadline.Add(-100 * time.Millisecond)
	}
	return context.WithDeadline(context.Background(), limit)
}

func runVideoBounded(t *testing.T, ctx context.Context, cfg config.Video, push func([]byte, int64) error) error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- Run(ctx, cfg, push) }()
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-timer.C:
		t.Fatal("video source or reader did not terminate")
		return nil
	}
}

func TestRunAssemblesPartialFrameAndDropsTruncatedTail(t *testing.T) {
	cfg, _ := helperVideo(t, "partial")
	ctx, cancel := videoContext(t)
	defer cancel()
	var frames [][]byte
	var timestamps []int64
	err := runVideoBounded(t, ctx, cfg, func(frame []byte, stamp int64) error {
		frames = append(frames, bytes.Clone(frame))
		timestamps = append(timestamps, stamp)
		return nil
	})
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected source EOF, got %v", err)
	}
	if len(frames) != 1 || !bytes.Equal(frames[0], []byte{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("partial source produced %v", frames)
	}
	if timestamps[0] < 0 {
		t.Fatalf("invalid capture timestamp %d", timestamps[0])
	}
}

func TestRunEmptySourceReturnsEOF(t *testing.T) {
	cfg, _ := helperVideo(t, "empty")
	ctx, cancel := videoContext(t)
	defer cancel()
	err := runVideoBounded(t, ctx, cfg, func([]byte, int64) error {
		return errors.New("empty source unexpectedly produced a frame")
	})
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected source EOF, got %v", err)
	}
}

func TestRunCancellationInterruptsSourceAndReader(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shell descendants require process-tree termination support")
	}
	for _, mode := range []string{"blocked", "burst"} {
		t.Run(mode, func(t *testing.T) {
			cfg, pidPath := helperVideo(t, mode)
			ctx, cancel := videoContext(t)
			defer cancel()
			frames := 0
			err := runVideoBounded(t, ctx, cfg, func(frame []byte, _ int64) error {
				if len(frame) != 6 {
					return fmt.Errorf("invalid frame size %d", len(frame))
				}
				frames++
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) || frames == 0 {
				t.Fatalf("cancelled source: frames=%d error=%v", frames, err)
			}
			assertVideoSourceExited(t, pidPath)
		})
	}
}

func TestRunPushFailureStopsBlockedSource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shell descendants require process-tree termination support")
	}
	cfg, pidPath := helperVideo(t, "blocked")
	ctx, cancel := videoContext(t)
	defer cancel()
	want := errors.New("injected frame sink failure")
	err := runVideoBounded(t, ctx, cfg, func([]byte, int64) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("expected sink error, got %v", err)
	}
	assertVideoSourceExited(t, pidPath)
}

func assertVideoSourceExited(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := process.Release(); err != nil {
			t.Error(err)
		}
	}()
	if err := process.Signal(syscall.Signal(0)); err == nil {
		t.Fatalf("video source %d is still alive after Run returned", pid)
	}
}
