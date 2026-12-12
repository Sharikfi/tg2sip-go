package gateway

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/config"
	"github.com/Sharikfi/tg2sip-go/internal/core"
)

func TestInboundGoldenPathAndExactHangup(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.InboundRoutes = map[string]string{"42": "12"}
	s := &fakeSIPCall{done: make(chan struct{}), answered: true}
	sip := &fakeSIP{in: make(chan core.SIPCall), out: s}
	tgcall := &fakeTGCall{done: make(chan struct{}), sig: make(chan []byte), accept: make(chan struct{})}
	tg := &fakeTelegram{call: tgcall, in: make(chan core.Incoming, 1)}
	m := &fakeMedia{done: make(chan struct{}), sig: make(chan []byte)}
	g := New(cfg, sip, tg, func(core.MediaOptions) (core.Media, error) { return m, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	waitState(t, g, "idle")
	tg.in <- core.Incoming{ID: 123, Caller: core.Caller{ID: 42}}
	snapshot := waitState(t, g, "bridged")
	if snapshot.Direction != "telegram_to_sip" {
		t.Fatal(snapshot)
	}
	hangCtx, hangCancel := context.WithTimeout(context.Background(), time.Second)
	defer hangCancel()
	if err := g.Hangup(hangCtx, snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if g.Status().State != "idle" {
		t.Fatal(g.Status())
	}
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
func TestInboundNoRouteCleansCall(t *testing.T) {
	cfg := config.Defaults()
	sip := &fakeSIP{in: make(chan core.SIPCall)}
	tgcall := &fakeTGCall{done: make(chan struct{}), sig: make(chan []byte), accept: make(chan struct{})}
	tg := &fakeTelegram{call: tgcall, in: make(chan core.Incoming, 1)}
	g := New(cfg, sip, tg, func(core.MediaOptions) (core.Media, error) {
		t.Error("media started for unlisted caller")
		return nil, core.ErrInvalid
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	waitState(t, g, "idle")
	tg.in <- core.Incoming{ID: 123, Caller: core.Caller{ID: 42}}
	select {
	case <-tgcall.Done():
	case <-time.After(time.Second):
		t.Fatal("unlisted incoming call not closed")
	}
	waitState(t, g, "idle")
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
