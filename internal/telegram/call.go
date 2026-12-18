package telegram

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type call struct {
	a             *Adapter
	peer          tg.InputPhoneCall
	uid           int64
	contact       resolution
	accepted      chan []byte
	established   chan *tg.PhoneCall
	signaling     chan []byte
	done          chan struct{}
	discardReason atomic.Pointer[string]
	finishOnce    sync.Once
	closeOnce     sync.Once
	closeErr      error
}

func newCall(a *Adapter, id, hash, uid int64) *call {
	return &call{a: a, peer: tg.InputPhoneCall{ID: id, AccessHash: hash}, uid: uid, accepted: make(chan []byte, 1), established: make(chan *tg.PhoneCall, 1), signaling: make(chan []byte, 64), done: make(chan struct{})}
}
func (c *call) ID() int64                { return c.peer.ID }
func (c *call) UserID() int64            { return c.uid }
func (c *call) Done() <-chan struct{}    { return c.done }
func (c *call) Signaling() <-chan []byte { return c.signaling }
func (c *call) finish()                  { c.finishOnce.Do(func() { close(c.done) }) }
func (c *call) signal(data []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	select {
	case c.signaling <- append([]byte(nil), data...):
	default:
		c.finish()
	}
}
func (c *call) update(p tg.PhoneCallClass) {
	if p.GetID() != c.ID() {
		return
	}
	switch v := p.(type) {
	case *tg.PhoneCallAccepted:
		select {
		case c.accepted <- append([]byte(nil), v.GB...):
		default:
		}
	case *tg.PhoneCall:
		select {
		case c.established <- v:
		default:
		}
	case *tg.PhoneCallDiscarded:
		reason := fmt.Sprintf("%T", v.Reason)
		c.discardReason.Store(&reason)
		c.finish()
	}
}
func (c *call) DiscardReason() string {
	if reason := c.discardReason.Load(); reason != nil {
		return *reason
	}
	return ""
}
func (c *call) Accepted(ctx context.Context) ([]byte, error) {
	select {
	case <-c.done:
		return nil, errors.New("telegram call discarded")
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("telegram call discarded")
	case data := <-c.accepted:
		return data, nil
	}
}
func (c *call) Received(ctx context.Context) error {
	_, err := c.a.api.PhoneReceivedCall(ctx, c.peer)
	return err
}
func (c *call) SendSignaling(ctx context.Context, data []byte) error {
	_, err := c.a.api.PhoneSendSignalingData(ctx, &tg.PhoneSendSignalingDataRequest{Peer: c.peer, Data: data})
	return err
}
func (c *call) Confirm(ctx context.Context, e core.Exchange) (core.Connection, error) {
	r, err := c.a.api.PhoneConfirmCall(ctx, &tg.PhoneConfirmCallRequest{Peer: c.peer, GA: e.Public, KeyFingerprint: e.Fingerprint, Protocol: c.a.protocol()})
	if err != nil {
		return core.Connection{}, err
	}
	c.a.remember(r.Users)
	p, ok := r.PhoneCall.(*tg.PhoneCall)
	if !ok || p.ID != c.ID() {
		return core.Connection{}, errors.New("unexpected Telegram confirm response")
	}
	return connection(p)
}
func (c *call) Accept(ctx context.Context, gb []byte) (core.Connection, error) {
	r, err := c.a.api.PhoneAcceptCall(ctx, &tg.PhoneAcceptCallRequest{Peer: c.peer, GB: gb, Protocol: c.a.protocol()})
	if err != nil {
		return core.Connection{}, err
	}
	c.a.remember(r.Users)
	c.update(r.PhoneCall)
	select {
	case <-ctx.Done():
		return core.Connection{}, ctx.Err()
	case <-c.done:
		return core.Connection{}, errors.New("telegram call discarded")
	case p := <-c.established:
		return connection(p)
	}
}
func (c *call) Close(ctx context.Context, busy bool) error {
	c.closeOnce.Do(func() {
		c.finish()
		var reason tg.PhoneCallDiscardReasonClass = &tg.PhoneCallDiscardReasonHangup{}
		if busy {
			reason = &tg.PhoneCallDiscardReasonBusy{}
		}
		var err error
		if c.DiscardReason() == "" {
			_, err = c.a.api.PhoneDiscardCall(ctx, &tg.PhoneDiscardCallRequest{Peer: c.peer, Reason: reason})
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		c.closeErr = errors.Join(err, c.a.cleanup(cleanupCtx, c.contact))
		c.a.remove(c)
	})
	return c.closeErr
}

func (a *Adapter) Outgoing(ctx context.Context, target string, hash []byte, video bool) (core.TGCall, error) {
	c := newCall(a, 0, 0, 0)
	a.mu.Lock()
	if a.pending != nil {
		a.mu.Unlock()
		return nil, core.ErrBusy
	}
	a.pending = c
	a.early = nil
	a.earlySignals = nil
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.pending == c {
			a.pending = nil
			a.early = nil
			a.earlySignals = nil
		}
		a.mu.Unlock()
	}()
	a.mu.Lock()
	prepared := a.prepared[targetKey(target)]
	if prepared != nil && !prepared.ready {
		a.mu.Unlock()
		return nil, core.ErrBusy
	}
	if prepared != nil {
		delete(a.prepared, targetKey(target))
		prepared.claimed = true
	}
	a.mu.Unlock()
	var r resolution
	var err error
	if prepared != nil {
		r = prepared.resolution
	} else {
		r, err = a.resolve(ctx, target, false)
	}
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = a.cleanup(cleanupCtx, r)
		}
	}()
	result, err := a.requestOutgoing(ctx, target, &r, hash, video)
	if err != nil {
		return nil, err
	}
	if err := a.adoptOutgoing(c, r, result); err != nil {
		return nil, err
	}
	success = true
	return c, nil
}

func (a *Adapter) requestOutgoing(ctx context.Context, target string, r *resolution, hash []byte, video bool) (*tg.PhonePhoneCall, error) {
	request := func(p tg.InputUser) (*tg.PhonePhoneCall, error) {
		id, err := randomID()
		if err != nil {
			return nil, err
		}
		return a.api.PhoneRequestCall(ctx, &tg.PhoneRequestCallRequest{UserID: &p, RandomID: int(id & 0x7fffffff), GAHash: hash, Protocol: a.protocol(), Video: video})
	}
	result, err := request(r.peer)
	if err == nil || (!tgerr.Is(err, "USER_ID_INVALID") && !tgerr.Is(err, "PEER_ID_INVALID")) {
		return result, err
	}
	a.invalidate(r.peer.UserID)
	if r.temporary {
		// Keep our imported contact alive while refreshing its access hash.
		users, refreshErr := a.api.UsersGetUsers(ctx, []tg.InputUserClass{&r.peer})
		if refreshErr != nil {
			return nil, errors.Join(err, refreshErr)
		}
		a.remember(users)
		for _, v := range users {
			if u, ok := v.(*tg.User); ok && u.ID == r.peer.UserID && u.AccessHash != 0 {
				r.peer.AccessHash = u.AccessHash
			}
		}
	} else {
		refreshed, refreshErr := a.resolve(ctx, target, true)
		if refreshErr != nil {
			return nil, refreshErr
		}
		*r = refreshed
	}
	return request(r.peer)
}

func (a *Adapter) adoptOutgoing(c *call, r resolution, result *tg.PhonePhoneCall) error {
	if result == nil {
		return errors.New("empty telegram request response")
	}
	a.remember(result.Users)
	peer, err := phonePeer(result.PhoneCall)
	if err != nil {
		return err
	}
	c.peer = peer
	c.uid = r.peer.UserID
	c.contact = r
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls[c.ID()] = c
	early, signals := a.early, a.earlySignals
	a.early = nil
	a.earlySignals = nil
	a.pending = nil
	c.update(result.PhoneCall)
	for _, p := range early {
		c.update(p)
	}
	for _, s := range signals {
		if s.id == c.ID() {
			c.signal(s.data)
		}
	}
	return nil
}
func phonePeer(p tg.PhoneCallClass) (tg.InputPhoneCall, error) {
	switch v := p.(type) {
	case *tg.PhoneCallWaiting:
		return tg.InputPhoneCall{ID: v.ID, AccessHash: v.AccessHash}, nil
	case *tg.PhoneCallAccepted:
		return tg.InputPhoneCall{ID: v.ID, AccessHash: v.AccessHash}, nil
	case *tg.PhoneCall:
		return tg.InputPhoneCall{ID: v.ID, AccessHash: v.AccessHash}, nil
	default:
		return tg.InputPhoneCall{}, fmt.Errorf("unexpected Telegram request response %T", p)
	}
}
func connection(p *tg.PhoneCall) (core.Connection, error) {
	out := core.Connection{GAOrB: p.GAOrB, Fingerprint: p.KeyFingerprint, Versions: append([]string(nil), p.Protocol.LibraryVersions...), P2P: p.P2PAllowed}
	for _, v := range p.Connections {
		switch s := v.(type) {
		case *tg.PhoneConnection:
			if s.Port < 1 || s.Port > 65535 {
				return core.Connection{}, errors.New("invalid telegram relay port")
			}
			out.Servers = append(out.Servers, core.Server{ID: s.ID, IP: s.IP, IPv6: s.Ipv6, Port: int32(s.Port), TURN: true, TCP: s.TCP, PeerTag: s.PeerTag})
		case *tg.PhoneConnectionWebrtc:
			if s.Port < 1 || s.Port > 65535 {
				return core.Connection{}, errors.New("invalid telegram relay port")
			}
			out.Servers = append(out.Servers, core.Server{ID: s.ID, IP: s.IP, IPv6: s.Ipv6, Port: int32(s.Port), Username: s.Username, Password: s.Password, TURN: s.Turn, STUN: s.Stun})
		}
	}
	return out, nil
}

var _ core.TGCall = (*call)(nil)
