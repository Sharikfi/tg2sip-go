package gateway

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/config"
	"github.com/Sharikfi/tg2sip-go/internal/core"
)

type fakeSIPCall struct {
	done     chan struct{}
	once     sync.Once
	answered bool
	closed   int
	dest     string
	mu       sync.Mutex
}

func (s *fakeSIPCall) ID() string          { return "sip" }
func (s *fakeSIPCall) Caller() string      { return "door" }
func (s *fakeSIPCall) Destination() string { return s.dest }
func (s *fakeSIPCall) Ring() error         { return nil }
func (s *fakeSIPCall) Answer(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answered = true
	return ctx.Err()
}
func (s *fakeSIPCall) Close(ctx context.Context, code int) error {
	s.mu.Lock()
	s.closed = code
	s.mu.Unlock()
	s.once.Do(func() { close(s.done) })
	return nil
}
func (s *fakeSIPCall) Done() <-chan struct{} { return s.done }
func (s *fakeSIPCall) Audio() (io.Reader, io.Writer, int, error) {
	return blockingAudio{s.done}, io.Discard, 8000, nil
}

type blockingAudio struct{ done <-chan struct{} }

func (r blockingAudio) Read(p []byte) (int, error) { <-r.done; return 0, io.EOF }

type fakeSIP struct {
	in  chan core.SIPCall
	out *fakeSIPCall
}

func (s *fakeSIP) Run(ctx context.Context, f func(core.SIPCall)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c := <-s.in:
			go f(c)
		}
	}
}
func (s *fakeSIP) Dial(ctx context.Context, _ string, _ map[string]string) (core.SIPCall, error) {
	return s.out, ctx.Err()
}

type fakeTGCall struct {
	done   chan struct{}
	once   sync.Once
	sig    chan []byte
	accept chan struct{}
}

func (t *fakeTGCall) ID() int64     { return 123 }
func (t *fakeTGCall) UserID() int64 { return 42 }
func (t *fakeTGCall) Accepted(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.accept:
		return []byte{1}, nil
	}
}
func (t *fakeTGCall) Confirm(ctx context.Context, _ core.Exchange) (core.Connection, error) {
	return core.Connection{}, ctx.Err()
}
func (t *fakeTGCall) Accept(ctx context.Context, _ []byte) (core.Connection, error) {
	return core.Connection{}, ctx.Err()
}
func (t *fakeTGCall) Received(ctx context.Context) error                { return ctx.Err() }
func (t *fakeTGCall) SendSignaling(ctx context.Context, _ []byte) error { return ctx.Err() }
func (t *fakeTGCall) Signaling() <-chan []byte                          { return t.sig }
func (t *fakeTGCall) Done() <-chan struct{}                             { return t.done }
func (t *fakeTGCall) Close(ctx context.Context, _ bool) error {
	t.once.Do(func() { close(t.done) })
	return nil
}

type fakeTelegram struct {
	call *fakeTGCall
	in   chan core.Incoming
}

func (t *fakeTelegram) Run(ctx context.Context, f func(core.Incoming)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c := <-t.in:
			f(c)
		}
	}
}
func (t *fakeTelegram) DH(context.Context) (core.DHConfig, error) { return core.DHConfig{}, nil }
func (t *fakeTelegram) Outgoing(context.Context, string, []byte, bool) (core.TGCall, error) {
	return t.call, nil
}
func (t *fakeTelegram) Incoming(context.Context, core.Incoming) (core.TGCall, error) {
	return t.call, nil
}
func (t *fakeTelegram) Reject(context.Context, core.Incoming, bool) error { return nil }
func (t *fakeTelegram) Resolve(context.Context, string) (int64, error)    { return 42, nil }
func (t *fakeTelegram) PrepareOutgoing(context.Context, string) (int64, func(context.Context) error, error) {
	return 42, func(context.Context) error { return nil }, nil
}
func (t *fakeTelegram) Notify(context.Context, int64, string) error { return nil }

type fakeMedia struct {
	done chan struct{}
	sig  chan []byte
	once sync.Once
}

func (m *fakeMedia) Init(context.Context, int64, core.DHConfig, []byte) ([]byte, error) {
	return []byte{1}, nil
}
func (m *fakeMedia) Exchange(context.Context, []byte, int64) (core.Exchange, error) {
	return core.Exchange{}, nil
}
func (m *fakeMedia) Connect(ctx context.Context, _ core.Connection) error { return ctx.Err() }
func (m *fakeMedia) SendSignaling(ctx context.Context, _ []byte) error    { return ctx.Err() }
func (m *fakeMedia) Signaling() <-chan []byte                             { return m.sig }
func (m *fakeMedia) Done() <-chan struct{}                                { return m.done }
func (m *fakeMedia) PushAudio([]byte) error                               { return nil }
func (m *fakeMedia) PullAudio(p []byte) int                               { clear(p); return 0 }
func (m *fakeMedia) PushVideo([]byte, int64) error                        { return nil }
func (m *fakeMedia) Close() error                                         { m.once.Do(func() { close(m.done) }); return nil }
func waitState(t *testing.T, g *Gateway, state string) core.Snapshot {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("waiting %s: %+v", state, g.Status())
		case <-ticker.C:
			s := g.Status()
			if s.State == state {
				return s
			}
		}
	}
}
func TestOutboundGoldenPathAndRemoteHangup(t *testing.T) {
	cfg := config.Defaults()
	s := &fakeSIPCall{done: make(chan struct{}), dest: "@callee"}
	sip := &fakeSIP{in: make(chan core.SIPCall, 1)}
	tgcall := &fakeTGCall{done: make(chan struct{}), sig: make(chan []byte), accept: make(chan struct{})}
	close(tgcall.accept)
	tg := &fakeTelegram{call: tgcall, in: make(chan core.Incoming)}
	m := &fakeMedia{done: make(chan struct{}), sig: make(chan []byte)}
	g := New(cfg, sip, tg, func(core.MediaOptions) (core.Media, error) { return m, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	waitState(t, g, "idle")
	sip.in <- s
	waitState(t, g, "bridged")
	tgcall.once.Do(func() { close(tgcall.done) })
	waitState(t, g, "idle")
	s.mu.Lock()
	if !s.answered || s.closed != 480 {
		t.Error(s.answered, s.closed)
	}
	s.mu.Unlock()
	cancel()
	select {
	case err := <-done:
		if err != nil && err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked")
	}
}
func TestSIPCancelDuringTelegramSetupDoesNotAnswer(t *testing.T) {
	cfg := config.Defaults()
	s := &fakeSIPCall{done: make(chan struct{}), dest: "@callee"}
	sip := &fakeSIP{in: make(chan core.SIPCall, 1)}
	tgcall := &fakeTGCall{done: make(chan struct{}), sig: make(chan []byte), accept: make(chan struct{})}
	tg := &fakeTelegram{call: tgcall, in: make(chan core.Incoming)}
	m := &fakeMedia{done: make(chan struct{}), sig: make(chan []byte)}
	g := New(cfg, sip, tg, func(core.MediaOptions) (core.Media, error) { return m, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	waitState(t, g, "idle")
	sip.in <- s
	waitState(t, g, "ringing")
	s.once.Do(func() { close(s.done) })
	waitState(t, g, "idle")
	close(tgcall.accept)
	s.mu.Lock()
	if s.answered {
		t.Fatal("cancelled call answered")
	}
	s.mu.Unlock()
	cancel()
	select {
	case err := <-done:
		if err != nil && err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked")
	}
}
