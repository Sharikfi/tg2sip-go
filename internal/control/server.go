package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	pb "github.com/Sharikfi/tg2sip-go/api/tg2sip/v1"
	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	maxCommandBytes = 4096
	queueCapacity   = 64
	commandTimeout  = 5 * time.Second
)

type Options struct {
	Listen          string
	Token           string
	NATSURL         string
	NATSCredentials string
	InstanceID      string
}

type Server struct {
	opts       Options
	controller core.Controller
	logger     *slog.Logger
	app        *fiber.App
	events     chan core.Event
	commands   chan *nats.Msg
	sequence   atomic.Uint64
	dropped    atomic.Uint64
	running    atomic.Bool
}

func New(opts Options, controller core.Controller, logger *slog.Logger) (*Server, error) {
	if controller == nil {
		return nil, errors.New("control: controller is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(opts.Listen)
	if err != nil {
		return nil, errors.New("control: listen must be host:port")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return nil, errors.New("control: invalid listen port")
	}
	if host == "localhost" {
		host = "127.0.0.1"
		opts.Listen = net.JoinHostPort(host, port)
	}
	ip := net.ParseIP(host)
	if (ip == nil || !ip.IsLoopback()) && opts.Token == "" {
		return nil, errors.New("control: non-loopback listen requires a bearer token")
	}
	if opts.NATSURL != "" && !validInstance(opts.InstanceID) {
		return nil, errors.New("control: NATS requires an instance ID containing only letters, digits, hyphens or underscores (max 64)")
	}
	if strings.ContainsAny(opts.Token, "\r\n") {
		return nil, errors.New("control: invalid bearer token")
	}
	s := &Server{opts: opts, controller: controller, logger: logger, events: make(chan core.Event, queueCapacity), commands: make(chan *nats.Msg, queueCapacity)}
	s.app = fiber.New(fiber.Config{
		BodyLimit: maxCommandBytes, ReadTimeout: commandTimeout, WriteTimeout: commandTimeout,
		IdleTimeout: 30 * time.Second,
	})
	s.app.Get("/healthz", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	s.app.Get("/readyz", func(c fiber.Ctx) error {
		if !s.controller.Status().Ready {
			return c.SendStatus(fiber.StatusServiceUnavailable)
		}
		return c.SendStatus(fiber.StatusOK)
	})
	expected := sha256.Sum256([]byte(opts.Token))
	auth := func(c fiber.Ctx) error {
		header := c.Get("Authorization")
		token, present := strings.CutPrefix(header, "Bearer ")
		actual := sha256.Sum256([]byte(token))
		if opts.Token == "" || !present || subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
			c.Set("WWW-Authenticate", "Bearer")
			return c.SendStatus(fiber.StatusUnauthorized)
		}
		return c.Next()
	}
	s.app.Get("/v1/status", auth, func(c fiber.Ctx) error { return c.JSON(s.controller.Status()) })
	s.app.Post("/v1/calls/:id/hangup", auth, func(c fiber.Ctx) error {
		if len(c.Body()) != 0 {
			return c.SendStatus(fiber.StatusBadRequest)
		}
		id := strings.Clone(c.Params("id"))
		ctx, cancel := context.WithTimeout(c.Context(), commandTimeout)
		defer cancel()
		err := s.hangup(ctx, id)
		switch {
		case err == nil:
			return c.SendStatus(fiber.StatusNoContent)
		case errors.Is(err, core.ErrNotFound):
			return c.SendStatus(fiber.StatusNotFound)
		case errors.Is(err, core.ErrInvalid):
			return c.SendStatus(fiber.StatusBadRequest)
		case errors.Is(err, context.DeadlineExceeded):
			return c.SendStatus(fiber.StatusGatewayTimeout)
		case errors.Is(err, core.ErrUnavailable):
			return c.SendStatus(fiber.StatusServiceUnavailable)
		default:
			return c.SendStatus(fiber.StatusInternalServerError)
		}
	})
	return s, nil
}

func validInstance(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func (s *Server) hangup(ctx context.Context, id string) error {
	if id == "" || len(id) > 256 {
		return core.ErrInvalid
	}
	snapshot := s.controller.Status()
	if snapshot.ID == "" || snapshot.ID != id {
		return core.ErrNotFound
	}
	return s.controller.Hangup(ctx, id)
}

func (s *Server) Publish(event core.Event) {
	for {
		prev := s.sequence.Load()
		if event.Sequence <= prev || s.sequence.CompareAndSwap(prev, event.Sequence) {
			break
		}
	}
	select {
	case s.events <- event:
	default:
		s.dropped.Add(1)
	}
}

func (s *Server) Run(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return errors.New("control: server is already running")
	}
	defer s.running.Store(false)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if ctx.Err() != nil {
		return nil
	}
	nc, err := s.connectNATS()
	if err != nil {
		return err
	}
	if nc != nil {
		defer nc.Close()
	}
	listener, err := net.Listen("tcp", s.opts.Listen)
	if err != nil {
		return fmt.Errorf("control: listen: %w", err)
	}
	defer func() { _ = listener.Close() }()
	done := make(chan struct{})
	go func() { defer close(done); s.pump(ctx, nc) }()
	defer func() { cancel(); <-done }()
	return s.app.Listener(listener, fiber.ListenConfig{GracefulContext: ctx, ShutdownTimeout: commandTimeout, DisableStartupMessage: true})
}

func (s *Server) connectNATS() (*nats.Conn, error) {
	if s.opts.NATSURL == "" {
		return nil, nil
	}
	options := []nats.Option{
		nats.Name("tg2sip-" + s.opts.InstanceID), nats.Timeout(3 * time.Second),
		nats.MaxReconnects(-1), nats.ReconnectWait(2 * time.Second), nats.ReconnectBufSize(64 * 1024),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, _ error) {
			s.logger.Warn("NATS asynchronous error; a control message may have been dropped")
		}),
		nats.DisconnectErrHandler(func(_ *nats.Conn, _ error) { s.logger.Warn("NATS disconnected; calls continue without broker control") }),
		nats.ReconnectHandler(func(_ *nats.Conn) { s.logger.Info("NATS reconnected") }),
	}
	if s.opts.NATSCredentials != "" {
		options = append(options, nats.UserCredentials(s.opts.NATSCredentials))
	}
	nc, err := nats.Connect(s.opts.NATSURL, options...)
	if err != nil {
		return nil, errors.New("control: NATS connection failed (check broker address and credentials)")
	}
	for _, command := range []string{"status", "hangup"} {
		sub, err := nc.Subscribe(s.subject("commands."+command), func(msg *nats.Msg) {
			if len(msg.Data) > maxCommandBytes || !validReply(msg.Reply) {
				return
			}
			select {
			case s.commands <- msg:
			default:
				s.dropped.Add(1)
			}
		})
		if err != nil {
			nc.Close()
			return nil, errors.New("control: NATS subscription failed")
		}
		if err := sub.SetPendingLimits(queueCapacity, queueCapacity*maxCommandBytes); err != nil {
			nc.Close()
			return nil, errors.New("control: NATS pending limit failed")
		}
	}
	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		nc.Close()
		return nil, errors.New("control: NATS subscriptions were not acknowledged")
	}
	return nc, nil
}

func validReply(reply string) bool {
	return len(reply) <= 256 && strings.HasPrefix(reply, "_INBOX.") && !strings.ContainsAny(reply, " \t\r\n*>")
}

func (s *Server) subject(suffix string) string {
	return "tg2sip.v1." + s.opts.InstanceID + "." + suffix
}

func (s *Server) pump(ctx context.Context, nc *nats.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-s.events:
			if nc == nil || !nc.IsConnected() {
				continue
			}
			message := &pb.CallEvent{InstanceId: s.opts.InstanceID, Snapshot: snapshotPB(event.Snapshot), Sequence: event.Sequence, Timestamp: timestamppb.New(event.At), Reason: event.Reason}
			data, err := proto.Marshal(message)
			if err == nil {
				err = nc.Publish(s.subject("events.call"), data)
			}
			if err != nil {
				s.dropped.Add(1)
			}
		case msg := <-s.commands:
			if nc == nil || !nc.IsConnected() {
				continue
			}
			response := s.command(ctx, msg.Subject, msg.Data)
			data, err := proto.Marshal(response)
			if err == nil {
				err = nc.Publish(msg.Reply, data)
			}
			if err != nil {
				s.dropped.Add(1)
			}
		}
	}
}

func (s *Server) command(ctx context.Context, subject string, data []byte) *pb.CommandResponse {
	response := &pb.CommandResponse{Code: pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT}
	defer func() {
		response.Timestamp = timestamppb.Now()
		response.Sequence = s.sequence.Load()
		response.Snapshot = snapshotPB(s.controller.Status())
	}()
	request := new(pb.CommandRequest)
	if len(data) > maxCommandBytes || proto.Unmarshal(data, request) != nil {
		return response
	}
	if len(request.RequestId) == 0 || len(request.RequestId) > 128 {
		return response
	}
	response.RequestId = request.RequestId
	if request.Deadline == nil || request.Deadline.CheckValid() != nil {
		return response
	}
	deadline := request.Deadline.AsTime()
	if !deadline.After(time.Now()) {
		response.Code = pb.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED
		return response
	}
	if limit := time.Now().Add(commandTimeout); deadline.After(limit) {
		deadline = limit
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	switch subject {
	case s.subject("commands.status"):
		if request.CallId != "" {
			return response
		}
		response.Code = pb.ResultCode_RESULT_CODE_OK
	case s.subject("commands.hangup"):
		err := s.hangup(ctx, request.CallId)
		switch {
		case err == nil:
			response.Code = pb.ResultCode_RESULT_CODE_OK
		case errors.Is(err, core.ErrInvalid):
			response.Code = pb.ResultCode_RESULT_CODE_INVALID_ARGUMENT
		case errors.Is(err, core.ErrNotFound):
			response.Code = pb.ResultCode_RESULT_CODE_NOT_FOUND
		case errors.Is(err, core.ErrUnavailable):
			response.Code = pb.ResultCode_RESULT_CODE_UNAVAILABLE
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			response.Code = pb.ResultCode_RESULT_CODE_DEADLINE_EXCEEDED
		default:
			response.Code = pb.ResultCode_RESULT_CODE_INTERNAL
		}
	}
	return response
}

func snapshotPB(snapshot core.Snapshot) *pb.Snapshot {
	result := &pb.Snapshot{CallId: snapshot.ID, State: snapshot.State, Direction: snapshot.Direction, Ready: snapshot.Ready}
	if !snapshot.StartedAt.IsZero() {
		result.StartedAt = timestamppb.New(snapshot.StartedAt)
	}
	return result
}
