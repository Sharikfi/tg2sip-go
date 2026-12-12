package sip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/emiago/diago"
	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	sips "github.com/emiago/sipgo/sip"
)

type Options struct {
	Username, Password, Domain, Registrar, BindAddress, Transport string
	LocalPort, RTPMin, RTPMax                                     int
	CodecPriorities                                               map[string]int
	Logger                                                        *slog.Logger
}

type Agent struct {
	opts       Options
	ua         *sipgo.UserAgent
	dg         *diago.Diago
	server     *sipgo.Server
	registrar  sips.Uri
	mu         sync.Mutex
	calls      map[*Call]struct{}
	incomingTx sync.Map
	runCtx     context.Context
	ready      atomic.Bool
	running    atomic.Bool
}

var _ core.SIP = (*Agent)(nil)

var rtpConfig struct {
	sync.Mutex
	initialized bool
	min, max    int
}

func New(opts Options) (*Agent, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Transport == "" {
		opts.Transport = "udp"
	}
	opts.Transport = strings.ToLower(opts.Transport)
	if opts.Transport != "udp" && opts.Transport != "tcp" {
		return nil, fmt.Errorf("SIP transport must be udp or tcp")
	}
	if opts.LocalPort <= 0 || opts.LocalPort > 65535 {
		return nil, fmt.Errorf("invalid SIP local port")
	}
	if opts.BindAddress == "" {
		opts.BindAddress = "0.0.0.0"
	}
	if net.ParseIP(opts.BindAddress) == nil {
		return nil, fmt.Errorf("SIP bind address must be an IP address")
	}
	if opts.RTPMin <= 0 || opts.RTPMin%2 != 0 || opts.RTPMax <= opts.RTPMin || opts.RTPMax > 65535 {
		return nil, fmt.Errorf("invalid RTP port range")
	}
	if opts.Username == "" || opts.Domain == "" {
		return nil, fmt.Errorf("SIP username and domain are required")
	}
	if opts.Registrar == "" {
		opts.Registrar = opts.Domain
	}
	registrar, err := parseURI(opts.Registrar)
	if err != nil {
		return nil, fmt.Errorf("SIP registrar: %w", err)
	}
	registrar.User = opts.Username
	if registrar.UriParams == nil {
		registrar.UriParams = sips.NewParams()
	}
	registrar.UriParams.Add("transport", opts.Transport)
	codecs, err := selectCodecs(opts.CodecPriorities)
	if err != nil {
		return nil, err
	}
	rtpConfig.Lock()
	if rtpConfig.initialized && (rtpConfig.min != opts.RTPMin || rtpConfig.max != opts.RTPMax) {
		rtpConfig.Unlock()
		return nil, fmt.Errorf("diago RTP port range is process-wide and already configured")
	}
	if !rtpConfig.initialized {
		media.RTPPortStart, media.RTPPortEnd = opts.RTPMin, opts.RTPMax
		rtpConfig.initialized, rtpConfig.min, rtpConfig.max = true, opts.RTPMin, opts.RTPMax
	}
	rtpConfig.Unlock()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(opts.Username))
	if err != nil {
		return nil, err
	}
	server, err := sipgo.NewServer(ua, sipgo.WithServerLogger(opts.Logger))
	if err != nil {
		_ = ua.Close()
		return nil, err
	}
	a := &Agent{opts: opts, ua: ua, server: server, registrar: registrar, calls: make(map[*Call]struct{})}
	dg := diago.NewDiago(ua,
		diago.WithServer(server),
		diago.WithServerRequestMiddleware(func(next sipgo.RequestHandler) sipgo.RequestHandler {
			return func(req *sips.Request, tx sips.ServerTransaction) {
				tx = guardedTransaction{ServerTransaction: tx}
				if req.Method == sips.INVITE && req.To() != nil && !req.To().Params.Has("tag") && req.CallID() != nil {
					key := req.CallID().Value()
					a.incomingTx.Store(key, tx)
					defer a.incomingTx.Delete(key)
				}
				next(req, tx)
			}
		}),
		diago.WithLogger(opts.Logger),
		diago.WithTransport(diago.Transport{Transport: opts.Transport, BindHost: opts.BindAddress, BindPort: opts.LocalPort}),
		diago.WithMediaConfig(diago.MediaConfig{Codecs: codecs}),
	)
	a.dg = dg
	return a, nil
}

func (a *Agent) Ready() bool { return a.ready.Load() }

func (a *Agent) Run(ctx context.Context, incoming func(core.SIPCall)) error {
	if !a.running.CompareAndSwap(false, true) {
		return fmt.Errorf("SIP agent cannot be run twice")
	}
	defer func() { _ = a.ua.Close() }()
	if incoming == nil {
		return fmt.Errorf("incoming SIP handler is required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer func() { cancel(); a.closeCalls() }()
	a.mu.Lock()
	a.runCtx = runCtx
	a.mu.Unlock()
	serveErr := make(chan error, 1)
	serveDone := make(chan struct{})
	listening := make(chan struct{})
	var listenOnce sync.Once
	listenerCtx, stopListener := context.WithCancel(context.WithoutCancel(ctx))
	defer func() { stopListener(); <-serveDone }()
	//nolint:staticcheck // sipgo requires its public string context key.
	listenCtx := context.WithValue(listenerCtx, sipgo.ListenReadyCtxKey, sipgo.ListenReadyFuncCtxValue(func(_, _ string) { listenOnce.Do(func() { close(listening) }) }))
	a.dg.HandleFunc(func(d *diago.DialogServerSession) { a.handleIncoming(runCtx, d, incoming) })
	go func() {
		defer close(serveDone)
		serveErr <- a.server.ListenAndServe(listenCtx, a.opts.Transport, net.JoinHostPort(a.opts.BindAddress, fmt.Sprint(a.opts.LocalPort)))
	}()
	select {
	case <-listening:
	case err := <-serveErr:
		return fmt.Errorf("SIP listener: %w", err)
	case <-ctx.Done():
		return ctx.Err()
	}
	reg, err := a.dg.RegisterTransaction(runCtx, a.registrar, diago.RegisterOptions{Username: a.opts.Username, Password: a.opts.Password, Expiry: 300 * time.Second})
	if err != nil {
		return err
	}
	regCtx, regCancel := context.WithTimeout(runCtx, 15*time.Second)
	err = reg.Register(regCtx)
	regCancel()
	if err != nil {
		return fmt.Errorf("SIP register: %w", err)
	}
	a.ready.Store(true)
	regDone := make(chan struct{})
	defer func() {
		a.ready.Store(false)
		cancel()
		<-regDone
		a.closeCalls()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutdownCancel()
		if err := reg.Unregister(shutdownCtx); err != nil {
			a.opts.Logger.Warn("SIP unregister failed", "error", err)
		}
	}()
	regErr := make(chan error, 1)
	go func() { defer close(regDone); regErr <- reg.QualifyLoop(runCtx) }()
	select {
	case err := <-serveErr:
		return fmt.Errorf("SIP listener: %w", err)
	case err := <-regErr:
		return fmt.Errorf("SIP registration refresh: %w", err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Agent) handleIncoming(ctx context.Context, d *diago.DialogServerSession, handler func(core.SIPCall)) {
	var tx sips.ServerTransaction
	if value, ok := a.incomingTx.Load(d.InviteRequest.CallID().Value()); ok {
		tx = value.(sips.ServerTransaction)
	}
	c := newIncoming(d, tx)
	if !a.track(c) {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Close(closeCtx, 480)
		return
	}
	defer a.untrack(c)
	stop := context.AfterFunc(ctx, func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Close(closeCtx, 480)
	})
	defer stop()
	handler(c)
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.Close(closeCtx, 480)
}

func (a *Agent) Dial(ctx context.Context, destination string, headers map[string]string) (core.SIPCall, error) {
	if !a.Ready() {
		return nil, core.ErrUnavailable
	}
	uri, err := parseURI(destination)
	if err != nil {
		return nil, fmt.Errorf("SIP destination: %w", err)
	}
	hh, err := callerHeaders(headers)
	if err != nil {
		return nil, err
	}
	d, err := a.dg.NewDialog(uri, diago.NewDialogOptions{Transport: a.opts.Transport})
	if err != nil {
		return nil, err
	}
	c := newOutgoing(d)
	if !a.track(c) {
		_ = d.Close()
		return nil, core.ErrUnavailable
	}
	successful := false
	defer func() {
		if !successful {
			_ = d.Close()
			c.finish()
			a.untrack(c)
		}
	}()
	ctx, cancelSetup := context.WithCancelCause(ctx)
	a.mu.Lock()
	runCtx := a.runCtx
	a.mu.Unlock()
	stopRun := context.AfterFunc(runCtx, func() { cancelSetup(sipgo.WaitAnswerForceCancelErr) })
	defer func() { stopRun(); cancelSetup(nil) }()
	med, err := d.Invite(ctx, diago.InviteClientOptions{Username: a.opts.Username, Password: a.opts.Password, Headers: hh, RTPNAT: media.RTPNATDisabled, OnMediaUpdate: c.updateMedia})
	if err != nil {
		return nil, err
	}
	c.setMedia(med)
	if err = d.Ack(ctx); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Close(closeCtx, 480)
		return nil, err
	}
	c.mu.Lock()
	c.id = d.ID
	c.answered = true
	c.mu.Unlock()
	go func() { <-c.Done(); a.untrack(c) }()
	successful = true
	return c, nil
}

func (a *Agent) track(c *Call) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runCtx == nil || a.runCtx.Err() != nil {
		return false
	}
	a.calls[c] = struct{}{}
	return true
}
func (a *Agent) untrack(c *Call) { a.mu.Lock(); delete(a.calls, c); a.mu.Unlock() }
func (a *Agent) closeCalls() {
	a.mu.Lock()
	calls := make([]*Call, 0, len(a.calls))
	for c := range a.calls {
		calls = append(calls, c)
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = c.Close(ctx, 480)
		}()
	}
	wg.Wait()
}

func parseURI(value string) (sips.Uri, error) {
	if strings.ContainsAny(value, "\r\n\x00") {
		return sips.Uri{}, fmt.Errorf("invalid SIP URI")
	}
	if !strings.HasPrefix(value, "sip:") {
		value = "sip:" + value
	}
	var uri sips.Uri
	if err := sips.ParseUri(value, &uri); err != nil {
		return uri, err
	}
	if uri.Scheme != "sip" || uri.Host == "" || uri.Password != "" {
		return uri, fmt.Errorf("invalid SIP URI")
	}
	return uri, nil
}

func callerHeaders(headers map[string]string) ([]sips.Header, error) {
	result := make([]sips.Header, 0, len(headers))
	for name, value := range headers {
		switch name {
		case "X-TG-ID", "X-TG-FirstName", "X-TG-LastName", "X-TG-Username", "X-TG-Phone":
		default:
			return nil, fmt.Errorf("unsupported SIP caller header")
		}
		value = strings.Join(strings.Fields(value), " ")
		value = strings.ReplaceAll(value, "\x00", "")
		if value != "" {
			result = append(result, sips.NewHeader(name, value))
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name() < result[j].Name() })
	return result, nil
}

func selectCodecs(priorities map[string]int) ([]media.Codec, error) {
	if priorities == nil {
		priorities = map[string]int{"PCMA/8000": 200, "PCMU/8000": 180}
	}
	type ranked struct {
		codec    media.Codec
		priority int
	}
	selected := make([]ranked, 0, 3)
	for name, priority := range priorities {
		if priority <= 0 {
			continue
		}
		var codec media.Codec
		switch strings.ToLower(name) {
		case "pcma/8000":
			codec = media.CodecAudioAlaw
		case "pcmu/8000":
			codec = media.CodecAudioUlaw
		case "opus/48000":
			codec = media.CodecAudioOpus
			codec.NumChannels = 1
			dec, enc := &audio.PCMDecoder{}, &audio.PCMEncoder{}
			if err := dec.Init(codec); err != nil {
				return nil, fmt.Errorf("SIP Opus is enabled but unavailable: %w", err)
			}
			if err := enc.Init(codec); err != nil {
				return nil, fmt.Errorf("SIP Opus is enabled but unavailable: %w", err)
			}
		default:
			return nil, fmt.Errorf("unsupported enabled SIP codec %q", name)
		}
		selected = append(selected, ranked{codec, priority})
	}
	if len(selected) == 0 {
		return nil, errors.New("at least one SIP codec must be enabled")
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].priority == selected[j].priority {
			return selected[i].codec.Name < selected[j].codec.Name
		}
		return selected[i].priority > selected[j].priority
	})
	codecs := make([]media.Codec, 0, len(selected))
	for _, s := range selected {
		codecs = append(codecs, s.codec)
	}
	return codecs, nil
}
