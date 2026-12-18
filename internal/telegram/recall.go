package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/gotd/td/session"
	"github.com/gotd/td/tg"
)

type recallPeer struct{ ID, Hash int64 }

func (a *Adapter) recallFile(account string) *fileSession {
	return &fileSession{path: fmt.Sprintf("%s.recall-%x", a.opts.SessionPath, sha256.Sum256([]byte(account)))}
}

func (a *Adapter) SaveCaller(account string, id int64) error {
	a.resolveMu.Lock()
	peer := recallPeer{id, a.peers[id].AccessHash}
	a.resolveMu.Unlock()
	data, err := json.Marshal(peer)
	if err != nil {
		return err
	}
	return a.recallFile(account).StoreSession(context.Background(), data)
}

func (a *Adapter) Recall(account string) (string, error) {
	data, err := a.recallFile(account).LoadSession(context.Background())
	if errors.Is(err, session.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var peer recallPeer
	if json.Unmarshal(data, &peer) != nil || peer.ID <= 0 {
		return "", errors.New("invalid recall entry")
	}
	a.resolveMu.Lock()
	if _, ok := a.peers[peer.ID]; !ok {
		a.rememberUser(&tg.User{ID: peer.ID, AccessHash: peer.Hash})
	}
	a.resolveMu.Unlock()
	return strconv.FormatInt(peer.ID, 10), nil
}
