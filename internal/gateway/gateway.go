package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/audio"
	"github.com/Sharikfi/tg2sip-go/internal/config"
	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
)

type call struct {
	id, direction, state string
	started              time.Time
	ctx                  context.Context
	cancel               context.CancelFunc
	done                 chan struct{}
	sip                  core.SIPCall
	client               core.Telegram
	owner                string
	tg                   core.TGCall
	media                core.Media
	workers              sync.WaitGroup
}
type Gateway struct {
	cfg        config.Config
	sip        core.SIP
	tg         core.Telegram
	media      core.MediaFactory
	log        *slog.Logger
	mu         sync.Mutex
	active     *call
	personal   map[string]core.Telegram
	lastCaller map[string]string
	ctx        context.Context
	stopping   bool
	workers    sync.WaitGroup
	sequence   uint64
	publish    func(core.Event)
}

func New(cfg config.Config, sip core.SIP, tg core.Telegram, media core.MediaFactory, log *slog.Logger) *Gateway {
	return &Gateway{cfg: cfg, sip: sip, tg: tg, media: media, log: log, stopping: true}
}
func (g *Gateway) BindSubscriber(account string, client core.Telegram) {
	if g.personal == nil {
		g.personal = make(map[string]core.Telegram)
	}
	g.personal[account] = client
}

func (g *Gateway) clientFor(account string) core.Telegram {
	if client, ok := g.personal[account]; ok {
		return client
	}
	return g.tg
}

func (g *Gateway) SetPublisher(f func(core.Event)) { g.mu.Lock(); g.publish = f; g.mu.Unlock() }
func (g *Gateway) Status() core.Snapshot           { g.mu.Lock(); defer g.mu.Unlock(); return g.snapshotLocked() }
func (g *Gateway) snapshotLocked() core.Snapshot {
	s := core.Snapshot{State: "idle", Ready: !g.stopping}
	for _, v := range []any{g.sip, g.tg} {
		if r, ok := v.(interface{ Ready() bool }); ok && !r.Ready() {
			s.Ready = false
		}
	}
	if c := g.active; c != nil {
		s.ID = c.id
		s.State = c.state
		s.Direction = c.direction
		s.StartedAt = c.started
	}
	return s
}
func (g *Gateway) eventLocked(reason string) {
	g.sequence++
	if g.publish != nil {
		g.publish(core.Event{Sequence: g.sequence, Snapshot: g.snapshotLocked(), Reason: reason, At: time.Now().UTC()})
	}
}
func (g *Gateway) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g.mu.Lock()
	g.ctx = ctx
	g.stopping = false
	g.mu.Unlock()
	remaining := 2 + len(g.personal)
	errs := make(chan error, remaining)
	go func() { errs <- g.sip.Run(ctx, g.incomingSIP) }()
	go func() { errs <- g.tg.Run(ctx, g.incomingTG) }()
	for account, client := range g.personal {
		go func() { errs <- client.Run(ctx, func(in core.Incoming) { g.acceptIncoming(account, client, in) }) }()
	}
	var result error
	select {
	case result = <-errs:
		remaining--
		if result == nil && ctx.Err() == nil {
			result = errors.New("gateway transport stopped unexpectedly")
		}
	case <-ctx.Done():
		result = ctx.Err()
	}
	g.mu.Lock()
	g.stopping = true
	if g.active != nil {
		g.active.cancel()
	}
	g.mu.Unlock()
	cancel()
	g.workers.Wait()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for range remaining {
		select {
		case err := <-errs:
			if err != nil && !errors.Is(err, context.Canceled) {
				result = errors.Join(result, err)
			}
		case <-timer.C:
			return errors.Join(result, errors.New("transport shutdown timed out"))
		}
	}
	return result
}
func (g *Gateway) reserve(direction string) (*call, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping || g.ctx == nil || g.ctx.Err() != nil {
		return nil, core.ErrUnavailable
	}
	if g.active != nil {
		return nil, core.ErrBusy
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(g.ctx)
	c := &call{id: hex.EncodeToString(id[:]), direction: direction, state: "ringing", started: time.Now().UTC(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	g.active = c
	g.workers.Add(1)
	g.eventLocked("")
	return c, nil
}
func (g *Gateway) transition(c *call, state string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == c && c.ctx.Err() == nil {
		c.state = state
		g.eventLocked("")
	}
}
func (g *Gateway) Hangup(ctx context.Context, id string) error {
	g.mu.Lock()
	c := g.active
	if c == nil || id == "" || c.id != id {
		g.mu.Unlock()
		return core.ErrNotFound
	}
	c.cancel()
	g.mu.Unlock()
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (g *Gateway) watch(c *call, source string, done <-chan struct{}) {
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		select {
		case <-c.ctx.Done():
		case <-done:
			if c.ctx.Err() == nil {
				g.log.Info("call leg ended", "call", c.id, "source", source)
				c.cancel()
			}
		}
	}()
}
func (g *Gateway) finish(c *call, err error) {
	g.transition(c, "ending")
	c.cancel()
	// Close the dialog first to interrupt blocking RTP reads, then join media users.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var telegramClose sync.WaitGroup
	if c.tg != nil {
		telegramClose.Go(func() {
			if e := c.tg.Close(ctx, false); e != nil {
				g.log.Warn("Telegram cleanup failed", "call", c.id, "error", e)
			}
		})
	}
	if c.sip != nil {
		if e := c.sip.Close(ctx, 480); e != nil {
			g.log.Warn("SIP cleanup failed", "call", c.id, "error", e)
		}
	}
	c.workers.Wait()
	if c.media != nil {
		if e := c.media.Close(); e != nil {
			g.log.Warn("media cleanup failed", "call", c.id, "error", e)
		}
	}
	telegramClose.Wait()
	if tg, ok := c.tg.(interface{ DiscardReason() string }); ok && tg.DiscardReason() != "" {
		g.log.Info("Telegram discard received", "call", c.id, "reason", tg.DiscardReason())
	}
	reason := "completed"
	if err != nil && !errors.Is(err, context.Canceled) {
		reason = "failed"
		g.log.Warn("call failed", "call", c.id, "error", err)
	}
	g.mu.Lock()
	if g.active == c {
		g.active = nil
		g.eventLocked(reason)
	}
	g.mu.Unlock()
	close(c.done)
	g.workers.Done()
}
func (g *Gateway) incomingSIP(s core.SIPCall) {
	c, err := g.reserve("sip_to_telegram")
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.Close(ctx, 486)
		return
	}
	c.client = g.clientFor(s.Caller())
	c.sip = s
	g.watch(c, "sip", s.Done())
	err = g.outbound(c)
	g.finish(c, err)
}
func (g *Gateway) incomingTG(in core.Incoming) {
	g.acceptIncoming("", g.tg, in)
}
func (g *Gateway) acceptIncoming(owner string, client core.Telegram, in core.Incoming) {
	c, err := g.reserve("telegram_to_sip")
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		g.log.Info("Telegram rejected locally", "busy", errors.Is(err, core.ErrBusy))
		if e := client.Reject(ctx, in, errors.Is(err, core.ErrBusy)); e != nil {
			g.log.Warn("Telegram reject failed", "error", e)
		}
		return
	}
	c.client, c.owner = client, owner
	go func() { err := g.inbound(c, in); g.finish(c, err) }()
}
func (g *Gateway) newMedia(c *call) error {
	v := g.cfg.Video
	o := core.MediaOptions{SampleRate: 48000, FrameMS: 10}
	if v.Enabled() {
		o.VideoWidth = v.Width
		o.VideoHeight = v.Height
		o.VideoFPS = v.FPS
	}
	m, err := g.media(o)
	if err != nil {
		return err
	}
	c.media = m
	g.watch(c, "media", m.Done())
	return nil
}

type recallStore interface {
	SaveCaller(string, int64) error
	Recall(string) (string, error)
}

func (g *Gateway) rememberCaller(dest string, uid int64) {
	account, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(dest, "sip:"), "sips:"), "@")
	if uid <= 0 || account == "" {
		return
	}
	if store, ok := g.clientFor(account).(recallStore); ok {
		if err := store.SaveCaller(account, uid); err != nil {
			g.log.Warn("could not persist recall entry")
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lastCaller == nil {
		g.lastCaller = make(map[string]string)
	}
	g.lastCaller[account] = strconv.FormatInt(uid, 10)
}

func (g *Gateway) target(account, dest string) (string, error) {
	if dest == "8000" {
		g.mu.Lock()
		cached := g.lastCaller[account]
		g.mu.Unlock()
		if cached == "" && account != "" {
			if store, ok := g.clientFor(account).(recallStore); ok {
				return store.Recall(account)
			}
		}
		return cached, nil
	}
	t := g.cfg.Telegram
	if config.IsShortNumber(dest) && t.SessionDir != "" {
		if v, err := speeddial.Lookup(t.SessionDir, account, dest); err != nil || v != "" {
			return v, err
		}
	}
	if v, short := t.SpeedDial(dest); short {
		return v, nil
	}
	return PickTarget(dest, t.ForwardUserID), nil
}

func (g *Gateway) outbound(c *call) error {
	ctx, cancel := context.WithTimeout(c.ctx, 60*time.Second)
	defer cancel()
	if err := c.sip.Ring(); err != nil {
		return err
	}
	dest := strings.TrimSpace(c.sip.Destination())
	target, err := g.target(c.sip.Caller(), dest)
	if err != nil {
		return err
	}
	if config.IsShortNumber(dest) {
		g.log.Info("speed dial", "call", c.id, "mapped", target != "")
	}
	if target == "" {
		return errors.New("no Telegram target")
	}
	if err := g.newMedia(c); err != nil {
		return err
	}
	dh, err := c.client.DH(ctx)
	if err != nil {
		return err
	}
	// The native engine keys sessions by peer ID, so resolve before creating one.
	uid, cleanup, err := c.client.PrepareOutgoing(ctx, target)
	if err != nil {
		return err
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := cleanup(cleanCtx); e != nil {
			g.log.Warn("temporary contact cleanup failed", "call", c.id)
		}
	}()
	hash, err := c.media.Init(ctx, uid, dh, nil)
	if err != nil {
		return err
	}
	c.tg, err = c.client.Outgoing(ctx, target, hash, g.cfg.Video.Enabled())
	if err != nil {
		return err
	}
	g.watch(c, "telegram", c.tg.Done())
	g.signaling(c)
	if g.cfg.Behaviour.CallerIDInTGMessage {
		if e := c.client.Notify(ctx, c.tg.UserID(), "[TG2SIP] Incoming call from "+c.sip.Caller()); e != nil {
			g.log.Debug("caller notification failed", "call", c.id)
		}
	}
	gb, err := c.tg.Accepted(ctx)
	if err != nil {
		return err
	}
	g.transition(c, "connecting")
	exchange, err := c.media.Exchange(ctx, gb, 0)
	if err != nil {
		return err
	}
	conn, err := c.tg.Confirm(ctx, exchange)
	if err != nil {
		return err
	}
	if err = c.media.Connect(ctx, conn); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = c.sip.Answer(ctx); err != nil {
		return err
	}
	return g.bridge(c)
}
func (g *Gateway) inbound(c *call, in core.Incoming) error {
	var err error
	log := g.log.With("call", c.id)
	log.Info("Telegram incoming")
	c.tg, err = c.client.Incoming(c.ctx, in)
	if err != nil {
		return err
	}
	g.watch(c, "telegram", c.tg.Done())
	ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
	defer cancel()
	dest, err := g.routeFor(ctx, c.client, c.owner, in.Caller)
	if err != nil {
		return err
	}
	if dest == "" {
		return errors.New("caller has no inbound route")
	}
	log.Info("Telegram route matched")
	if err = c.tg.Received(ctx); err != nil {
		return err
	}
	log.Info("Telegram acknowledged")
	if err = g.newMedia(c); err != nil {
		return err
	}
	dh, err := c.client.DH(ctx)
	if err != nil {
		return err
	}
	gb, err := c.media.Init(ctx, in.Caller.ID, dh, in.GAHash)
	if err != nil {
		return err
	}
	g.signaling(c)
	g.rememberCaller(dest, in.Caller.ID)
	log.Info("SIP dialing")
	c.sip, err = g.sip.Dial(ctx, SIPURI(dest, g.cfg.SIP.Domain), Headers(in.Caller))
	if err != nil {
		return err
	}
	g.watch(c, "sip", c.sip.Done())
	g.log.Info("SIP answered", "call", c.id)
	acceptCtx, acceptCancel := context.WithTimeout(c.ctx, 60*time.Second)
	defer acceptCancel()
	g.transition(c, "connecting")
	conn, err := c.tg.Accept(acceptCtx, gb)
	if err != nil {
		return err
	}
	if _, err = c.media.Exchange(acceptCtx, conn.GAOrB, conn.Fingerprint); err != nil {
		return err
	}
	if err = c.media.Connect(acceptCtx, conn); err != nil {
		return err
	}
	return g.bridge(c)
}
func (g *Gateway) signaling(c *call) {
	c.workers.Add(2)
	go func() {
		defer c.workers.Done()
		for {
			select {
			case <-c.ctx.Done():
				return
			case data, ok := <-c.tg.Signaling():
				if !ok {
					return
				}
				ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
				err := c.media.SendSignaling(ctx, data)
				cancel()
				if err != nil {
					c.cancel()
					return
				}
			}
		}
	}()
	go func() {
		defer c.workers.Done()
		for {
			select {
			case <-c.ctx.Done():
				return
			case data, ok := <-c.media.Signaling():
				if !ok {
					return
				}
				ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
				err := c.tg.SendSignaling(ctx, data)
				cancel()
				if err != nil {
					c.cancel()
					return
				}
			}
		}
	}()
}
func (g *Gateway) bridge(c *call) error {
	r, w, rate, err := c.sip.Audio()
	if err != nil {
		return err
	}
	if rate != 8000 && rate != 48000 {
		return fmt.Errorf("unsupported PCM rate %d", rate)
	}
	g.transition(c, "bridged")
	activity := make(chan struct{}, 1)
	audioErrors := make(chan error, 2)
	ring := audio.NewRing(48000 * 2 * g.cfg.Bridge.JitterMS / 1000)
	c.workers.Add(2)
	go func() {
		defer c.workers.Done()
		src := make([]byte, rate/50*2)
		dst := make([]byte, 1920)
		resample := audio.NewResampler(rate, 48000)
		for {
			if _, err := io.ReadFull(r, src); err != nil {
				select {
				case audioErrors <- err:
				default:
				}
				return
			}
			n := resample.Convert(dst, src)
			if c.ctx.Err() != nil {
				return
			}
			_, _ = ring.Write(dst[:n])
			select {
			case activity <- struct{}{}:
			default:
			}
		}
	}()
	go func() {
		defer c.workers.Done()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			gaps, dropped := ring.Stats()
			g.log.Info("SIP capture stats", "call", c.id, "underruns", gaps, "dropped_ms", dropped/96)
		}()
		capture := make([]byte, 960)
		playback := make([]byte, 960)
		out := make([]byte, rate/100*2)
		resample := audio.NewResampler(48000, rate)
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				ring.ReadFrame(capture)
				if err := c.media.PushAudio(capture); err != nil {
					select {
					case audioErrors <- err:
					default:
					}
					return
				}
				clear(playback)
				c.media.PullAudio(playback)
				n := resample.Convert(out, playback)
				if err := writeFull(w, out[:n]); err != nil {
					select {
					case audioErrors <- err:
					default:
					}
					return
				}
			}
		}
	}()
	g.startVideo(c)
	return waitAudio(c.ctx, audioErrors, activity, time.Duration(g.cfg.SIP.RTPTimeoutSeconds)*time.Second)
}

func waitAudio(ctx context.Context, failures <-chan error, activity <-chan struct{}, timeout time.Duration) error {
	var timer *time.Timer
	var expired <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	} else {
		activity = nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failures:
			return err
		case <-expired:
			return errors.New("SIP RTP timeout")
		case <-activity:
			timer.Reset(timeout)
		}
	}
}
func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
func PickTarget(dest string, fallback int64) string {
	d := strings.TrimSpace(dest)
	digits := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(d, "+") && len(d) >= 6 && len(d) <= 16 && digits(d[1:]) {
		return d
	}
	if strings.HasPrefix(d, "@") && len(d) > 1 {
		return d
	}
	if len(d) >= 5 && digits(d) {
		return d
	}
	if fallback > 0 {
		return strconv.FormatInt(fallback, 10)
	}
	return ""
}
func SIPURI(dest, domain string) string {
	d := strings.TrimSpace(dest)
	if strings.HasPrefix(d, "sip:") || strings.HasPrefix(d, "sips:") {
		return d
	}
	if strings.Contains(d, "@") {
		return "sip:" + d
	}
	return "sip:" + d + "@" + domain
}
func Headers(c core.Caller) map[string]string {
	h := map[string]string{"X-TG-ID": strconv.FormatInt(c.ID, 10)}
	for k, v := range map[string]string{"X-TG-FirstName": c.FirstName, "X-TG-LastName": c.LastName, "X-TG-Username": strings.TrimPrefix(c.Username, "@"), "X-TG-Phone": strings.TrimPrefix(c.Phone, "+")} {
		v = strings.Join(strings.Fields(strings.ReplaceAll(v, "\x00", "")), " ")
		if v != "" {
			h[k] = v
		}
	}
	return h
}
func (g *Gateway) route(ctx context.Context, c core.Caller) (string, error) {
	return g.routeFor(ctx, g.tg, "", c)
}
func (g *Gateway) routeFor(ctx context.Context, client core.Telegram, owner string, c core.Caller) (string, error) {
	dest, err := g.lookupRoute(ctx, client, c)
	if err != nil || dest == "" {
		return "", err
	}
	if owner != "" {
		return owner, nil
	}
	account, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(dest, "sip:"), "sips:"), "@")
	if _, bound := g.personal[account]; bound {
		return "", nil
	}
	return dest, nil
}
func (g *Gateway) lookupRoute(ctx context.Context, client core.Telegram, c core.Caller) (string, error) {
	routes := g.cfg.Telegram.InboundRoutes
	if v := routes[strconv.FormatInt(c.ID, 10)]; v != "" {
		return v, nil
	}
	if c.Username != "" {
		for k, v := range routes {
			if strings.HasPrefix(k, "@") && strings.EqualFold(k[1:], strings.TrimPrefix(c.Username, "@")) {
				return v, nil
			}
		}
	}
	for k, v := range routes {
		if strings.HasPrefix(k, "+") {
			uid, err := client.Resolve(ctx, k)
			if err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				g.log.Debug("route lookup failed")
				continue
			}
			if uid == c.ID {
				return v, nil
			}
		}
	}
	return routes["*"], nil
}
