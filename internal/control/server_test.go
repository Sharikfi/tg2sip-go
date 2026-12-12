package control

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/Sharikfi/tg2sip-go/api/tg2sip/v1"
	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/gofiber/fiber/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeController struct {
	mu       sync.Mutex
	snapshot core.Snapshot
	calls    []string
	err      error
}

func (f *fakeController) Status() core.Snapshot { f.mu.Lock(); defer f.mu.Unlock(); return f.snapshot }
func (f *fakeController) Hangup(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != f.snapshot.ID {
		return core.ErrNotFound
	}
	f.calls = append(f.calls, id)
	return f.err
}
func makeServer(t *testing.T, f *fakeController) *Server {
	t.Helper()
	s, err := New(Options{Token: "secret", InstanceID: "test"}, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestListenAndInstanceValidation(t *testing.T) {
	for _, tc := range []struct {
		opts    Options
		wantErr bool
	}{
		{Options{}, false}, {Options{Listen: "localhost:8080"}, false},
		{Options{Listen: "0.0.0.0:8080"}, true}, {Options{Listen: ":8080"}, true},
		{Options{Listen: "[::]:8080", Token: "secret"}, false},
		{Options{Listen: "[::1]:8080"}, false}, {Options{Listen: "127.0.0.1:99999"}, true},
		{Options{NATSURL: "nats://127.0.0.1:4222", InstanceID: "*"}, true},
		{Options{NATSURL: "nats://127.0.0.1:4222", InstanceID: "one.two"}, true},
		{Options{NATSURL: "nats://127.0.0.1:4222", InstanceID: "gateway-1"}, false},
	} {
		_, err := New(tc.opts, &fakeController{}, nil)
		if (err != nil) != tc.wantErr {
			t.Errorf("opts=%+v err=%v", tc.opts, err)
		}
	}
}

func TestHTTPAuthenticationAndHangup(t *testing.T) {
	f := &fakeController{snapshot: core.Snapshot{ID: "active", State: "bridged", Ready: true}}
	s := makeServer(t, f)
	for _, tc := range []struct {
		method, path, token, body string
		status                    int
	}{
		{"GET", "/healthz", "", "", 200}, {"GET", "/readyz", "", "", 200},
		{"GET", "/v1/status", "", "", 401}, {"GET", "/v1/status", "Bearer wrong", "", 401},
		{"GET", "/v1/status", "Bearer secret", "", 200},
		{"POST", "/v1/calls/active/hangup", "", "", 401},
		{"POST", "/v1/calls/other/hangup", "Bearer secret", "", 404},
		{"POST", "/v1/calls/active/hangup", "Bearer secret", "{}", 400},
		{"POST", "/v1/calls/active/hangup", "Bearer secret", "", 204},
		{"POST", "/v1/calls/active/hangup", "Bearer secret", strings.Repeat("x", maxCommandBytes+1), 413},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.token != "" {
			req.Header.Set("Authorization", tc.token)
		}
		response, err := s.app.Test(req)
		if tc.status == 413 && err != nil {
			if !strings.Contains(err.Error(), "body size exceeds") {
				t.Fatal(err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != tc.status {
			t.Errorf("%s %s => %d want %d", tc.method, tc.path, response.StatusCode, tc.status)
		}
	}
	if len(f.calls) != 1 || f.calls[0] != "active" {
		t.Fatalf("unexpected hangups: %v", f.calls)
	}
	f.snapshot.Ready = false
	response, err := s.app.Test(httptest.NewRequest("GET", "/readyz", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 503 {
		t.Fatal(response.StatusCode)
	}
}

func TestNoTokenDoesNotEnableControl(t *testing.T) {
	s, err := New(Options{}, &fakeController{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := s.app.Test(httptest.NewRequest("GET", "/v1/status", nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
}

func TestProtobufCommands(t *testing.T) {
	f := &fakeController{snapshot: core.Snapshot{ID: "active", State: "bridged", Ready: true}}
	s := makeServer(t, f)
	s.Publish(core.Event{Sequence: 17})
	for _, tc := range []struct {
		name, command, id string
		deadline          *timestamppb.Timestamp
		want              pb.ResultCode
	}{
		{"status", "status", "", timestamppb.New(time.Now().Add(time.Minute)), pb.ResultCode_RESULT_CODE_OK},
		{"exact hangup", "hangup", "active", timestamppb.New(time.Now().Add(time.Minute)), pb.ResultCode_RESULT_CODE_OK},
		{"wrong call", "hangup", "other", timestamppb.New(time.Now().Add(time.Minute)), pb.ResultCode_RESULT_CODE_NOT_FOUND},
		{"missing call", "hangup", "", timestamppb.New(time.Now().Add(time.Minute)), pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
		{"expired", "hangup", "active", timestamppb.New(time.Now().Add(-time.Minute)), pb.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED},
		{"missing deadline", "status", "", nil, pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
		{"invalid deadline", "status", "", &timestamppb.Timestamp{Nanos: -1}, pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
		{"unknown command", "dial", "", timestamppb.New(time.Now().Add(time.Minute)), pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := proto.Marshal(&pb.CommandRequest{RequestId: "request-1", Deadline: tc.deadline, CallId: tc.id})
			if err != nil {
				t.Fatal(err)
			}
			result := s.command(context.Background(), s.subject("commands."+tc.command), data)
			encoded, err := proto.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			decoded := new(pb.CommandResponse)
			if err := proto.Unmarshal(encoded, decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Code != tc.want || decoded.RequestId != "request-1" || decoded.Sequence != 17 || decoded.Timestamp == nil || decoded.Snapshot.CallId != "active" {
				t.Fatalf("unexpected response %v", decoded)
			}
		})
	}
	if len(f.calls) != 1 {
		t.Fatalf("unexpected hangups: %v", f.calls)
	}
	invalid := s.command(context.Background(), s.subject("commands.hangup"), []byte{0xff})
	if invalid.Code != pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT {
		t.Fatal(invalid)
	}
}

func TestPublishIsBoundedAndConcurrent(t *testing.T) {
	s := makeServer(t, &fakeController{})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				s.Publish(core.Event{Sequence: uint64(i + 1)})
			}
		}()
	}
	wg.Wait()
	if len(s.events) != queueCapacity || s.dropped.Load() != 8000-queueCapacity || s.sequence.Load() != 1000 {
		t.Fatal("event buffer was not bounded")
	}
}

func TestRunStopsWithContext(t *testing.T) {
	s, err := New(Options{Listen: "127.0.0.1:0"}, &fakeController{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	s.app.Hooks().OnListen(func(_ fiber.ListenData) error { close(started); return nil })
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("early stop: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("shutdown timeout")
	}
}

func TestReplyAndHangupErrors(t *testing.T) {
	for _, reply := range []string{"", "tg2sip.v1.test.commands.hangup", "_INBOX.*", "_INBOX.>"} {
		if validReply(reply) {
			t.Errorf("accepted %q", reply)
		}
	}
	if !validReply("_INBOX.a.b") {
		t.Fatal("valid inbox rejected")
	}
	for _, err := range []error{core.ErrUnavailable, context.DeadlineExceeded, errors.New("private error")} {
		f := &fakeController{snapshot: core.Snapshot{ID: "active"}, err: err}
		s := makeServer(t, f)
		data, _ := proto.Marshal(&pb.CommandRequest{RequestId: "1", CallId: "active", Deadline: timestamppb.New(time.Now().Add(time.Second))})
		result := s.command(context.Background(), s.subject("commands.hangup"), data)
		if result.Code == pb.ResultCode_RESULT_CODE_OK {
			t.Fatalf("ignored error %v", err)
		}
	}
}

func Example_subjects() {
	fmt.Println("tg2sip.v1.gateway-1.commands.status")
	fmt.Println("tg2sip.v1.gateway-1.commands.hangup")
	fmt.Println("tg2sip.v1.gateway-1.events.call")
	// Output:
	// tg2sip.v1.gateway-1.commands.status
	// tg2sip.v1.gateway-1.commands.hangup
	// tg2sip.v1.gateway-1.events.call
}
