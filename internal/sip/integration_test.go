package sip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	sips "github.com/emiago/sipgo/sip"
)

func TestRegisterFailureKeepsAgentUnavailableAndReleasesListener(t *testing.T) {
	pbxUA, err := sipgo.NewUA()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pbxUA.Close() }()
	pbx, err := sipgo.NewServer(pbxUA)
	if err != nil {
		t.Fatal(err)
	}
	pbx.OnRegister(func(req *sips.Request, tx sips.ServerTransaction) {
		_ = tx.Respond(sips.NewResponseFromRequest(req, 403, "Forbidden", nil))
	})
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	go func() { _ = pbx.ServeUDP(conn) }()
	opts := testOptions(t)
	opts.Registrar = conn.LocalAddr().String()
	a, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = a.Run(ctx, func(core.SIPCall) { t.Error("received call after failed registration") })
	if err == nil || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Fatalf("register failure=%v", err)
	}
	if a.Ready() {
		t.Fatal("failed registration marked agent ready")
	}
	if _, err := a.Dial(ctx, "sip:callee@127.0.0.1", nil); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("Dial=%v", err)
	}
	rebound, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", opts.LocalPort))
	if err != nil {
		t.Fatalf("failed startup leaked SIP listener: %v", err)
	}
	if err := rebound.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLoopbackRegisterRejectAndShutdown(t *testing.T) {
	pbxUA, err := sipgo.NewUA()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pbxUA.Close() }()
	pbx, err := sipgo.NewServer(pbxUA)
	if err != nil {
		t.Fatal(err)
	}
	registrations := make(chan *sips.Request, 8)
	pbx.OnRegister(func(req *sips.Request, tx sips.ServerTransaction) {
		registrations <- req.Clone()
		res := sips.NewResponseFromRequest(req, 200, "OK", nil)
		if h := req.GetHeader("Expires"); h != nil {
			res.AppendHeader(sips.HeaderClone(h))
		}
		_ = tx.Respond(res)
	})
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pbxPort := conn.LocalAddr().(*net.UDPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { _ = pbx.ServeUDP(conn) }()
	t.Cleanup(func() { _ = conn.Close() })
	opts := testOptions(t)
	opts.Registrar = fmt.Sprintf("127.0.0.1:%d", pbxPort)
	a, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, stop := context.WithCancel(ctx)
	defer stop()
	finished := make(chan error, 1)
	go func() {
		finished <- a.Run(agentCtx, func(call core.SIPCall) {
			if err := call.Ring(); err != nil {
				t.Error(err)
			}
			closeCtx, closeCancel := context.WithTimeout(context.Background(), time.Second)
			defer closeCancel()
			if err := call.Close(closeCtx, 486); err != nil {
				t.Error(err)
			}
		})
	}()
	select {
	case <-registrations:
	case err := <-finished:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	deadline := time.Now().Add(time.Second)
	for !a.Ready() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !a.Ready() {
		t.Fatal("not ready after registration")
	}
	callerUA, err := sipgo.NewUA()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = callerUA.Close() }()
	caller := diago.NewDiago(callerUA, diago.WithTransport(diago.Transport{Transport: "udp", BindHost: "127.0.0.1", BindPort: 0}))
	_, _, err = caller.Invite(ctx, sips.Uri{Scheme: "sip", User: "+123456789", Host: "127.0.0.1", Port: opts.LocalPort}, diago.InviteOptions{Headers: []sips.Header{}})
	var responseErr *sipgo.ErrDialogResponse
	if !errors.As(err, &responseErr) || responseErr.Res.StatusCode != 486 {
		t.Fatalf("invite=%v", err)
	}
	stop()
	select {
	case req := <-registrations:
		if h := req.GetHeader("Expires"); h == nil || h.Value() != "0" {
			t.Fatal("registration was not removed")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run=%v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if a.Ready() {
		t.Fatal("ready after shutdown")
	}
}
