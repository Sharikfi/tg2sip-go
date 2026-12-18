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
	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
)

func TestAccountDial(t *testing.T) {
	g := &Gateway{}
	dir := t.TempDir()
	g.cfg.Telegram.SessionDir = dir
	g.cfg.Telegram.ForwardUserID = 99999
	g.cfg.Telegram.OutboundRoutes = map[string]string{"701": "@shared"}
	for _, account := range []string{"101", "102"} {
		if err := speeddial.Command(dir, []string{"set", account, "701", "@user" + account}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	g.rememberCaller("sip:101@pbx", 12345)
	g.rememberCaller("101", 56789)
	for _, tc := range [][3]string{{"101", "701", "@user101"}, {"102", "701", "@user102"}, {"103", "701", "@shared"}, {"101", "8000", "56789"}, {"102", "8000", ""}} {
		if got, err := g.target(tc[0], tc[1]); got != tc[2] || err != nil {
			t.Fatalf("%v: %q %v", tc, got, err)
		}
	}
}

func TestLostRTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := waitAudio(ctx, nil, nil, time.Millisecond); err == nil || err.Error() != "SIP RTP timeout" {
		t.Fatal(err)
	}
}

func TestTargets(t *testing.T) {
	for _, tc := range []struct{ in, out string }{{"+123456789", "+123456789"}, {"@name", "@name"}, {"123456", "123456"}, {"12", "99"}, {"door", "99"}, {"+abc", "99"}} {
		if got := PickTarget(tc.in, 99); got != tc.out {
			t.Errorf("%q: %q", tc.in, got)
		}
	}
}
func TestHeaders(t *testing.T) {
	h := Headers(core.Caller{ID: 5, FirstName: "A\r\nX-Forged: yes", Phone: "+123", Username: "@test"})
	if h["X-TG-FirstName"] != "A X-Forged: yes" || h["X-TG-Phone"] != "123" || h["X-TG-Username"] != "test" {
		t.Fatal(h)
	}
	if _, ok := h["X-TG-LastName"]; ok {
		t.Fatal(h)
	}
}
func TestSIPURI(t *testing.T) {
	for _, tc := range []struct{ in, out string }{{"12", "sip:12@pbx"}, {"u@pbx2", "sip:u@pbx2"}, {"sip:u@pbx2", "sip:u@pbx2"}} {
		if got := SIPURI(tc.in, "pbx"); got != tc.out {
			t.Fatal(got)
		}
	}
}
func TestCancelDoesNotReleaseSlotBeforeCleanup(t *testing.T) {
	cfg := config.Defaults()
	g := New(cfg, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	g.ctx = context.Background()
	g.stopping = false
	c, err := g.reserve("test")
	if err != nil {
		t.Fatal(err)
	}
	c.cancel()
	if _, err = g.reserve("test"); err != core.ErrBusy {
		t.Fatal(err)
	}
	g.finish(c, nil)
	next, err := g.reserve("test")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Hangup(context.Background(), c.id); err != core.ErrNotFound {
		t.Fatal(err)
	}
	if next.ctx.Err() != nil {
		t.Fatal("stale call cancelled new call")
	}
	g.finish(next, nil)
}
func TestReserveConcurrent(t *testing.T) {
	g := New(config.Defaults(), nil, nil, nil, slog.Default())
	g.ctx = context.Background()
	g.stopping = false
	var wg sync.WaitGroup
	winners := make(chan *call, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, err := g.reserve("test"); err == nil {
				winners <- c
			}
		}()
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatal(len(winners))
	}
	for c := range winners {
		g.finish(c, nil)
	}
}
func TestHangupWaitsForCleanup(t *testing.T) {
	g := New(config.Defaults(), nil, nil, nil, slog.Default())
	g.ctx = context.Background()
	g.stopping = false
	c, _ := g.reserve("test")
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := g.Hangup(ctx, c.id); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	g.finish(c, nil)
}
