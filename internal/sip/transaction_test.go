package sip

import (
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sips "github.com/emiago/sipgo/sip"
)

func TestMissingACKWaitStopsAfterTermination(t *testing.T) {
	ua, err := sipgo.NewUA()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ua.Close() }()
	client, err := sipgo.NewClient(ua)
	if err != nil {
		t.Fatal(err)
	}
	base := newFakeTX()
	tx := guardedTransaction{base}
	request := testInvite(t)
	dua := sipgo.DialogUA{Client: client, ContactHDR: sips.ContactHeader{Address: sips.Uri{Scheme: "sip", Host: "127.0.0.1", Port: 5062}}}
	sd, err := dua.ReadInvite(request, tx)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- sd.RespondSDP([]byte("v=0\r\n")) }()
	deadline := time.Now().Add(time.Second)
	for sd.LoadState() != sips.DialogStateEstablished && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	tx.Terminate()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("missing ACK reported success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ACK waiter leaked after transaction termination")
	}
}
