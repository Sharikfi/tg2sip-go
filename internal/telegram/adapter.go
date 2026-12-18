package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"

	"github.com/Sharikfi/tg2sip-go/internal/core"
)

type Options struct {
	APIID                int
	APIHash              string
	SessionPath          string
	MinLayer, MaxLayer   int
	Versions             []string
	UDPP2P, UDPReflector bool
}

type Adapter struct {
	opts         Options
	client       *gotd.Client
	api          api
	mu           sync.Mutex
	calls        map[int64]*call
	pending      *call
	early        []tg.PhoneCallClass
	earlySignals []signal
	incoming     chan core.Incoming
	ready        bool
	running      bool
	lookupMu     sync.Mutex
	resolveMu    sync.Mutex
	peers        map[int64]tg.InputUser
	targets      map[string]int64
	prepared     map[string]*preparedContact
}

type signal struct {
	id   int64
	data []byte
}

func New(opts Options) (*Adapter, error) {
	if opts.APIID <= 0 || opts.APIHash == "" || opts.SessionPath == "" {
		return nil, fmt.Errorf("telegram credentials and session path are required")
	}
	if !strings.HasSuffix(opts.SessionPath, ".json") {
		return nil, fmt.Errorf("telegram session path must end in .json")
	}
	if opts.MinLayer == 0 {
		opts.MinLayer = 92
	}
	if opts.MaxLayer == 0 {
		opts.MaxLayer = 92
	}
	if len(opts.Versions) == 0 {
		opts.Versions = []string{"8.0.0", "9.0.0", "12.0.0", "13.0.0"}
	}
	if opts.MinLayer < 1 || opts.MaxLayer < opts.MinLayer {
		return nil, fmt.Errorf("invalid Telegram protocol layers")
	}
	a := &Adapter{opts: opts, calls: make(map[int64]*call), peers: make(map[int64]tg.InputUser), targets: make(map[string]int64), incoming: make(chan core.Incoming, 8), prepared: make(map[string]*preparedContact)}
	dispatcher := tg.NewUpdateDispatcher()
	dispatcher.OnPhoneCall(a.onPhoneCall)
	dispatcher.OnPhoneCallSignalingData(a.onSignaling)
	a.client = gotd.NewClient(opts.APIID, opts.APIHash, gotd.Options{
		Device:         gotd.DeviceConfig{DeviceModel: "tg2sip"},
		SessionStorage: &fileSession{path: opts.SessionPath},
		UpdateHandler:  dispatcher,
	})
	a.api = a.client.API()
	return a, nil
}

func (a *Adapter) Ready() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.ready }

func (a *Adapter) Run(ctx context.Context, incoming func(core.Incoming)) error {
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return errors.New("telegram adapter already started")
	}
	a.running = true
	a.mu.Unlock()
	return a.client.Run(ctx, func(ctx context.Context) error {
		status, err := a.client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			return errors.New("telegram session is not authorized; run tg2sip auth first")
		}
		a.mu.Lock()
		a.ready = true
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.ready = false; a.mu.Unlock() }()
		defer a.stopCalls()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case in := <-a.incoming:
				incoming(in)
			}
		}
	})
}

func Authenticate(ctx context.Context, opts Options, phone, password string, code func(context.Context, *tg.AuthSentCode) (string, error)) error {
	a, err := New(opts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(opts.SessionPath), 0700); err != nil {
		return err
	}
	return a.client.Run(ctx, func(ctx context.Context) error {
		return a.client.Auth().IfNecessary(ctx, auth.NewFlow(auth.Constant(phone, password, auth.CodeAuthenticatorFunc(code)), auth.SendCodeOptions{}))
	})
}

func (a *Adapter) protocol() tg.PhoneCallProtocol {
	return tg.PhoneCallProtocol{UDPP2P: a.opts.UDPP2P, UDPReflector: a.opts.UDPReflector, MinLayer: a.opts.MinLayer, MaxLayer: a.opts.MaxLayer, LibraryVersions: append([]string(nil), a.opts.Versions...)}
}

func (a *Adapter) DH(ctx context.Context) (core.DHConfig, error) {
	r, err := a.api.MessagesGetDhConfig(ctx, &tg.MessagesGetDhConfigRequest{Version: 0, RandomLength: 256})
	if err != nil {
		return core.DHConfig{}, err
	}
	dh, ok := r.(*tg.MessagesDhConfig)
	if !ok {
		return core.DHConfig{}, errors.New("unexpected Telegram DH config")
	}
	if dh.G < 2 || dh.G > 7 {
		return core.DHConfig{}, errors.New("invalid telegram DH generator")
	}
	return core.DHConfig{G: int32(dh.G), P: dh.P, Random: dh.Random}, nil
}

func (a *Adapter) stopCalls() {
	a.mu.Lock()
	calls := make([]*call, 0, len(a.calls))
	for _, c := range a.calls {
		calls = append(calls, c)
	}
	prepared := make([]resolution, 0, len(a.prepared))
	for _, p := range a.prepared {
		if p.ready && !p.claimed {
			p.claimed = true
			prepared = append(prepared, p.resolution)
		}
	}
	a.prepared = make(map[string]*preparedContact)
	if a.pending != nil {
		a.pending.finish()
	}
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range calls {
		_ = c.Close(ctx, false)
	}
	for _, r := range prepared {
		_ = a.cleanup(ctx, r)
	}
}

func (a *Adapter) onPhoneCall(ctx context.Context, entities tg.Entities, u *tg.UpdatePhoneCall) error {
	a.rememberEntities(entities)
	if p, ok := u.PhoneCall.(*tg.PhoneCallRequested); ok {
		a.mu.Lock()
		if _, exists := a.calls[p.ID]; exists {
			a.mu.Unlock()
			return nil
		}
		if len(a.calls) >= 8 {
			a.mu.Unlock()
			return errors.New("too many pending Telegram calls")
		}
		c := newCall(a, p.ID, p.AccessHash, p.AdminID)
		a.calls[p.ID] = c
		a.mu.Unlock()
		caller := core.Caller{ID: p.AdminID}
		if user := entities.Users[p.AdminID]; user != nil {
			caller = callerInfo(user)
		}
		in := core.Incoming{ID: p.ID, AccessHash: p.AccessHash, Caller: caller, GAHash: append([]byte(nil), p.GAHash...), Video: p.Video}
		select {
		case a.incoming <- in:
		default:
			c.finish()
			a.remove(c)
			return errors.New("telegram incoming queue full")
		}
		return nil
	}
	a.mu.Lock()
	c := a.calls[u.PhoneCall.GetID()]
	if c == nil && a.pending != nil && len(a.early) < 32 {
		a.early = append(a.early, u.PhoneCall)
	}
	a.mu.Unlock()
	if c != nil {
		c.update(u.PhoneCall)
	}
	return nil
}

func (a *Adapter) onSignaling(ctx context.Context, entities tg.Entities, u *tg.UpdatePhoneCallSignalingData) error {
	if len(u.Data) > 64*1024 {
		return errors.New("telegram signaling payload too large")
	}
	a.mu.Lock()
	c := a.calls[u.PhoneCallID]
	if c == nil && a.pending != nil && len(a.earlySignals) < 64 {
		a.earlySignals = append(a.earlySignals, signal{id: u.PhoneCallID, data: append([]byte(nil), u.Data...)})
	}
	a.mu.Unlock()
	if c != nil {
		c.signal(u.Data)
	}
	return nil
}

func callerInfo(u *tg.User) core.Caller {
	return core.Caller{ID: u.ID, FirstName: u.FirstName, LastName: u.LastName, Username: u.Username, Phone: strings.TrimPrefix(u.Phone, "+")}
}
func (a *Adapter) rememberEntities(e tg.Entities) {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	for _, u := range e.Users {
		a.rememberUser(u)
	}
}

func (a *Adapter) Incoming(ctx context.Context, in core.Incoming) (core.TGCall, error) {
	a.mu.Lock()
	c := a.calls[in.ID]
	a.mu.Unlock()
	if c == nil || c.peer.AccessHash != in.AccessHash {
		return nil, core.ErrNotFound
	}
	select {
	case <-c.done:
		_ = c.Close(ctx, false)
		return nil, errors.New("telegram caller cancelled")
	default:
		return c, nil
	}
}
func (a *Adapter) Reject(ctx context.Context, in core.Incoming, busy bool) error {
	a.mu.Lock()
	c := a.calls[in.ID]
	a.mu.Unlock()
	if c == nil {
		c = newCall(a, in.ID, in.AccessHash, in.Caller.ID)
	}
	return c.Close(ctx, busy)
}
func (a *Adapter) remove(c *call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.calls[c.ID()] == c {
		delete(a.calls, c.ID())
	}
}

var _ core.Telegram = (*Adapter)(nil)
