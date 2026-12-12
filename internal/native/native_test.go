//go:build ntgcalls && cgo

package native

import (
	"os"
	"sync"
	"testing"

	"github.com/Sharikfi/tg2sip-go/internal/core"
)

func TestInvalidOptions(t *testing.T) {
	for _, opts := range []core.MediaOptions{
		{},
		{SampleRate: 8000, FrameMS: 20},
		{SampleRate: 48000, FrameMS: 30},
		{SampleRate: 48000, FrameMS: 20, VideoWidth: 641, VideoHeight: 480, VideoFPS: 25},
		{SampleRate: 48000, FrameMS: 20, VideoWidth: 640},
	} {
		if m, err := New(opts); err == nil || m != nil {
			t.Fatalf("New(%+v) = %v, %v", opts, m, err)
		}
	}
}

func TestPullAudioWrapAndSilence(t *testing.T) {
	m := &media{read: audioBufferBytes - 2, size: 4}
	m.audio[audioBufferBytes-2] = 1
	m.audio[audioBufferBytes-1] = 2
	m.audio[0] = 3
	m.audio[1] = 4
	out := []byte{9, 9, 9, 9, 9, 9}
	if n := m.PullAudio(out); n != 4 {
		t.Fatalf("read %d, want 4", n)
	}
	for i, v := range []byte{1, 2, 3, 4, 0, 0} {
		if out[i] != v {
			t.Fatalf("out = %v", out)
		}
	}
	if m.size != 0 || m.read != 2 {
		t.Fatalf("remaining size=%d read=%d", m.size, m.read)
	}
}

func TestFinishConcurrent(t *testing.T) {
	m := &media{done: make(chan struct{})}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Go(m.finish)
	}
	wg.Wait()
	select {
	case <-m.Done():
	default:
		t.Fatal("Done remains open")
	}
}

func TestNativeLifecycle(t *testing.T) {
	if os.Getenv("TG2SIP_NATIVE_TEST") != "1" {
		t.Skip("set TG2SIP_NATIVE_TEST=1 to test the installed NTgCalls shared library")
	}
	m, err := New(core.MediaOptions{SampleRate: 48000, FrameMS: 20})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.Done():
	default:
		t.Fatal("Done remains open after Close")
	}
}
