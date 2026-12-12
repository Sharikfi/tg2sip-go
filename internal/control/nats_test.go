package control

import (
	"bufio"
	"context"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	pb "github.com/Sharikfi/tg2sip-go/api/tg2sip/v1"
	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestNATSIntegration(t *testing.T) {
	binary, err := exec.LookPath("nats-server")
	if err != nil {
		t.Skip("nats-server not installed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	process := exec.Command(binary, "-a", "127.0.0.1", "-p", strconv.Itoa(port))
	stderr, err := process.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
	ready := make(chan struct{})
	readErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stderr)
		announced := false
		for scanner.Scan() {
			if !announced && strings.Contains(scanner.Text(), "Server is ready") {
				announced = true
				close(ready)
			}
		}
		readErr <- scanner.Err()
	}()
	select {
	case <-ready:
	case err := <-readErr:
		t.Fatalf("broker stopped before becoming ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("broker start timed out")
	}
	f := &fakeController{snapshot: core.Snapshot{ID: "active", State: "bridged", Ready: true}}
	s, err := New(Options{InstanceID: "integration", NATSURL: "nats://127.0.0.1:" + strconv.Itoa(port)}, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := s.connectNATS()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.pump(ctx, nc) }()
	t.Cleanup(func() { cancel(); <-done })
	client, err := nats.Connect("nats://127.0.0.1:" + strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	events, err := client.SubscribeSync(s.subject("events.call"))
	if err != nil {
		t.Fatal(err)
	}
	if err := client.FlushTimeout(time.Second); err != nil {
		t.Fatal(err)
	}
	s.Publish(core.Event{Sequence: 42, Snapshot: f.Status(), At: time.Now(), Reason: "connected"})
	message, err := events.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	event := new(pb.CallEvent)
	if err := proto.Unmarshal(message.Data, event); err != nil {
		t.Fatal(err)
	}
	if event.Sequence != 42 || event.Snapshot.CallId != "active" || event.InstanceId != "integration" {
		t.Fatal(event)
	}
	for _, tc := range []struct {
		command, id string
		want        pb.ResultCode
	}{
		{"status", "", pb.ResultCode_RESULT_CODE_OK},
		{"hangup", "old-call", pb.ResultCode_RESULT_CODE_NOT_FOUND},
		{"hangup", "active", pb.ResultCode_RESULT_CODE_OK},
	} {
		data, err := proto.Marshal(&pb.CommandRequest{RequestId: "test-" + tc.command, CallId: tc.id, Deadline: timestamppb.New(time.Now().Add(time.Second))})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := client.Request(s.subject("commands."+tc.command), data, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		response := new(pb.CommandResponse)
		if err := proto.Unmarshal(reply.Data, response); err != nil {
			t.Fatal(err)
		}
		if response.Code != tc.want || response.RequestId != "test-"+tc.command || response.Sequence != 42 {
			t.Fatal(response)
		}
	}
	if len(f.calls) != 1 {
		t.Fatalf("unexpected hangups: %v", f.calls)
	}
}
