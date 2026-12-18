package sip

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
)

func TestLoopbackAnsweredCallAudioAndCancellation(t *testing.T) {
	t.Run("caller", func(t *testing.T) { loopbackHangup(t, false) })
	t.Run("callee", func(t *testing.T) { loopbackHangup(t, true) })
}

func loopbackHangup(t *testing.T, remote bool) {
	opts := testOptions(t)
	a, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.ua.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	a.mu.Lock()
	a.runCtx = ctx
	a.mu.Unlock()
	a.ready.Store(true)
	defer a.ready.Store(false)
	received := make(chan core.SIPCall, 1)
	a.dg.HandleFunc(func(d *diago.DialogServerSession) {
		a.handleIncoming(ctx, d, func(c core.SIPCall) {
			if err := c.Ring(); err != nil {
				t.Error(err)
				return
			}
			if err := c.Answer(ctx); err != nil {
				t.Error(err)
				return
			}
			received <- c
			<-c.Done()
		})
	})
	ready := make(chan struct{})
	//nolint:staticcheck // sipgo requires its public string context key.
	listenCtx := context.WithValue(ctx, sipgo.ListenReadyCtxKey, sipgo.ListenReadyFuncCtxValue(func(_, _ string) { close(ready) }))
	go func() { _ = a.server.ListenAndServe(listenCtx, "udp", fmt.Sprintf("127.0.0.1:%d", opts.LocalPort)) }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	callCtx, endCall := context.WithCancel(ctx)
	outgoing, err := a.Dial(callCtx, fmt.Sprintf("sip:destination@127.0.0.1:%d", opts.LocalPort), map[string]string{"X-TG-ID": "1234"})
	if err != nil {
		t.Fatal(err)
	}
	var incoming core.SIPCall
	select {
	case incoming = <-received:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	inRead, _, inRate, err := incoming.Audio()
	if err != nil {
		t.Fatal(err)
	}
	_, outWrite, outRate, err := outgoing.Audio()
	if err != nil {
		t.Fatal(err)
	}
	if inRate != 8000 || outRate != 8000 {
		t.Fatalf("rates=%d %d", inRate, outRate)
	}
	pcm := make([]byte, 320)
	for i := range pcm {
		pcm[i] = byte(i)
	}
	for packet := 0; packet < 3; packet++ {
		if n, err := outWrite.Write(pcm); n != len(pcm) || err != nil {
			t.Fatalf("write=%d,%v", n, err)
		}
	}
	got := make([]byte, 320)
	for packet := 0; packet < 3; packet++ {
		n, err := io.ReadFull(inRead, got)
		if err != nil || n != 320 {
			t.Fatalf("read=%d,%v", n, err)
		}
	}
	blocked := make(chan error, 1)
	go func() { _, err := inRead.Read(got); blocked <- err }()
	endCall()
	select {
	case <-outgoing.Done():
		t.Fatal("Dial setup context cancellation ended established call")
	default:
	}
	first := outgoing
	if remote {
		first = incoming
	}
	if err := first.Close(ctx, 480); err != nil {
		t.Fatal(err)
	}
	select {
	case <-incoming.Done():
	case <-ctx.Done():
		t.Fatal("incoming did not end")
	}
	select {
	case err := <-blocked:
		if err == nil {
			t.Fatal("blocked RTP reader returned no error")
		}
	case <-ctx.Done():
		t.Fatal("RTP reader did not unblock")
	}
	select {
	case <-outgoing.Done():
	case <-ctx.Done():
		t.Fatal("outgoing did not end")
	}
}
