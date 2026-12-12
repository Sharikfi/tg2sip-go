package telegram

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/gotd/td/tg"
)

var phonePattern = regexp.MustCompile(`^\+[0-9]{5,15}$`)

const peerLimit = 1024

type preparedContact struct {
	resolution resolution
	claimed    bool
	ready      bool
}

func (a *Adapter) PrepareOutgoing(ctx context.Context, target string) (int64, func(context.Context) error, error) {
	a.mu.Lock()
	if len(a.prepared) != 0 {
		a.mu.Unlock()
		return 0, nil, core.ErrBusy
	}
	// Reserve the sole preparation slot before the network lookup.
	p := &preparedContact{}
	a.prepared[targetKey(target)] = p
	a.mu.Unlock()
	r, err := a.resolve(ctx, target, false)
	if err != nil {
		a.mu.Lock()
		delete(a.prepared, targetKey(target))
		a.mu.Unlock()
		return 0, nil, err
	}
	a.mu.Lock()
	if a.prepared[targetKey(target)] != p {
		a.mu.Unlock()
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return 0, nil, errors.Join(core.ErrUnavailable, a.cleanup(cleanupCtx, r))
	}
	p.resolution = r
	p.ready = true
	a.mu.Unlock()
	return r.peer.UserID, func(cleanupCtx context.Context) error {
		a.mu.Lock()
		if p.claimed {
			a.mu.Unlock()
			return nil
		}
		p.claimed = true
		delete(a.prepared, targetKey(target))
		a.mu.Unlock()
		return a.cleanup(cleanupCtx, r)
	}, nil
}

type resolution struct {
	peer      tg.InputUser
	temporary bool
}

func (a *Adapter) rememberUser(u *tg.User) {
	if u.AccessHash == 0 {
		return
	}
	if _, ok := a.peers[u.ID]; !ok && len(a.peers) >= peerLimit {
		for id := range a.peers {
			delete(a.peers, id)
			for key, v := range a.targets {
				if v == id {
					delete(a.targets, key)
				}
			}
			break
		}
	}
	a.peers[u.ID] = tg.InputUser{UserID: u.ID, AccessHash: u.AccessHash}
	if u.Username != "" {
		if len(a.targets) >= peerLimit {
			for key := range a.targets {
				delete(a.targets, key)
				break
			}
		}
		a.targets["@"+strings.ToLower(u.Username)] = u.ID
	}
}
func (a *Adapter) remember(users []tg.UserClass) {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	for _, v := range users {
		if u, ok := v.(*tg.User); ok {
			a.rememberUser(u)
		}
	}
}
func (a *Adapter) invalidate(uid int64) {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	delete(a.peers, uid)
	for k, v := range a.targets {
		if v == uid {
			delete(a.targets, k)
		}
	}
}
func targetKey(target string) string {
	target = strings.TrimSpace(target)
	if strings.HasPrefix(target, "@") {
		target = strings.ToLower(target)
	}
	return target
}

func (a *Adapter) resolve(ctx context.Context, target string, force bool) (resolution, error) {
	a.lookupMu.Lock()
	defer a.lookupMu.Unlock()
	key := targetKey(target)
	if key == "" {
		return resolution{}, core.ErrInvalid
	}
	a.resolveMu.Lock()
	uid := a.targets[key]
	peer, found := a.peers[uid]
	a.resolveMu.Unlock()
	if found && !force {
		return resolution{peer: peer}, nil
	}
	var out resolution
	var err error
	switch {
	case phonePattern.MatchString(key):
		out, err = a.resolvePhone(ctx, key, force)
	case strings.HasPrefix(key, "@"):
		var r *tg.ContactsResolvedPeer
		r, err = a.api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: strings.TrimPrefix(key, "@")})
		if err == nil {
			a.remember(r.Users)
			out.peer, err = userFromResolved(r)
		}
	default:
		var id int64
		id, err = strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			return resolution{}, core.ErrInvalid
		}
		a.resolveMu.Lock()
		p, ok := a.peers[id]
		a.resolveMu.Unlock()
		if !ok {
			contacts, e := a.api.ContactsGetContacts(ctx, 0)
			if e != nil {
				return resolution{}, e
			}
			if c, ok := contacts.(*tg.ContactsContacts); ok {
				a.remember(c.Users)
			}
			a.resolveMu.Lock()
			p, ok = a.peers[id]
			a.resolveMu.Unlock()
			if !ok {
				return resolution{}, errors.New("numeric Telegram ID is unknown: use @username or +phone first")
			}
		}
		out.peer = p
	}
	if err != nil {
		return resolution{}, err
	}
	a.resolveMu.Lock()
	if len(a.targets) >= peerLimit {
		for k := range a.targets {
			delete(a.targets, k)
			break
		}
	}
	a.targets[key] = out.peer.UserID
	a.peers[out.peer.UserID] = out.peer
	a.resolveMu.Unlock()
	return out, nil
}

func userFromResolved(r *tg.ContactsResolvedPeer) (tg.InputUser, error) {
	p, ok := r.Peer.(*tg.PeerUser)
	if !ok {
		return tg.InputUser{}, errors.New("telegram target is not a user")
	}
	for _, v := range r.Users {
		if u, ok := v.(*tg.User); ok && u.ID == p.UserID && u.AccessHash != 0 {
			return tg.InputUser{UserID: u.ID, AccessHash: u.AccessHash}, nil
		}
	}
	return tg.InputUser{}, errors.New("telegram user has no access hash")
}

func (a *Adapter) resolvePhone(ctx context.Context, phone string, force bool) (resolution, error) {
	digits := strings.TrimPrefix(phone, "+")
	contacts, err := a.api.ContactsGetContacts(ctx, 0)
	if err != nil {
		return resolution{}, err
	}
	if c, ok := contacts.(*tg.ContactsContacts); ok {
		a.remember(c.Users)
		for _, v := range c.Users {
			if u, ok := v.(*tg.User); ok && strings.TrimPrefix(u.Phone, "+") == digits && u.AccessHash != 0 {
				// Existing contacts are never renamed or deleted, even if named "tg2sip".
				return resolution{peer: tg.InputUser{UserID: u.ID, AccessHash: u.AccessHash}}, nil
			}
		}
	}
	if !force {
		r, err := a.api.ContactsResolvePhone(ctx, digits)
		if err == nil {
			a.remember(r.Users)
			p, e := userFromResolved(r)
			if e == nil {
				return resolution{peer: p}, nil
			}
		}
	}
	clientID, err := randomID()
	if err != nil {
		return resolution{}, err
	}
	r, err := a.api.ContactsImportContacts(ctx, []tg.InputPhoneContact{{ClientID: clientID, Phone: digits, FirstName: "tg2sip"}})
	if err != nil {
		return resolution{}, err
	}
	a.remember(r.Users)
	var id int64
	for _, v := range r.Imported {
		if v.ClientID == clientID {
			id = v.UserID
			break
		}
	}
	for _, v := range r.Users {
		if u, ok := v.(*tg.User); ok && u.ID == id && u.AccessHash != 0 {
			return resolution{peer: tg.InputUser{UserID: u.ID, AccessHash: u.AccessHash}, temporary: true}, nil
		}
	}
	if id != 0 {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, cleanupErr := a.api.ContactsDeleteByPhones(cleanupCtx, []string{digits})
		a.invalidate(id)
		return resolution{}, errors.Join(errors.New("imported Telegram user has no usable access hash"), cleanupErr)
	}
	return resolution{}, errors.New("phone number could not be imported as a Telegram user")
}

func (a *Adapter) cleanup(ctx context.Context, r resolution) error {
	if !r.temporary {
		return nil
	}
	_, err := a.api.ContactsDeleteContacts(ctx, []tg.InputUserClass{&r.peer})
	a.invalidate(r.peer.UserID)
	if err != nil {
		return fmt.Errorf("remove temporary Telegram contact: %w", err)
	}
	return nil
}
func (a *Adapter) Resolve(ctx context.Context, target string) (int64, error) {
	r, err := a.resolve(ctx, target, false)
	if err != nil {
		return 0, err
	}
	if r.temporary {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := a.cleanup(cleanupCtx, r); err != nil {
			return 0, err
		}
	}
	return r.peer.UserID, nil
}
func (a *Adapter) Notify(ctx context.Context, uid int64, text string) error {
	a.resolveMu.Lock()
	p, ok := a.peers[uid]
	a.resolveMu.Unlock()
	if !ok {
		return core.ErrNotFound
	}
	id, err := randomID()
	if err != nil {
		return err
	}
	_, err = a.api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{Peer: &tg.InputPeerUser{UserID: p.UserID, AccessHash: p.AccessHash}, Message: text, RandomID: id})
	return err
}
func randomID() (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[:])), nil // #nosec G115 -- Telegram random IDs preserve all 64 random bits as signed integer.
}
