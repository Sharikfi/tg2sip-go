package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/config"
	"github.com/Sharikfi/tg2sip-go/internal/control"
	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/Sharikfi/tg2sip-go/internal/gateway"
	"github.com/Sharikfi/tg2sip-go/internal/native"
	sipadapter "github.com/Sharikfi/tg2sip-go/internal/sip"
	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
	tgadapter "github.com/Sharikfi/tg2sip-go/internal/telegram"
	"github.com/gotd/td/tg"
	"github.com/joho/godotenv"
	"golang.org/x/term"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}
	command := "serve"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command = args[0]
		args = args[1:]
	}
	if command == "dial" {
		return speeddial.Command(env("SESSION_DIR", "sessions"), args, os.Stdout)
	}
	flags := flag.NewFlagSet("tg2sip "+command, flag.ContinueOnError)
	path := flags.String("config", env("CONFIG_PATH", "config/config.yaml"), "YAML configuration path")
	var subscriber string
	if command == "auth" {
		flags.StringVar(&subscriber, "subscriber", "", "SIP account in telegram.subscriber_sessions")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if command != "serve" && command != "auth" && command != "check" {
		return errors.New("usage: tg2sip [serve|auth|check] [-config path] | tg2sip dial [set|list|delete] ACCOUNT [NUMBER [TARGET]]")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	var level slog.Level
	if err = level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return errors.New("invalid LOG_LEVEL")
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	opts := tgadapter.Options{APIID: cfg.Telegram.APIID, APIHash: cfg.Telegram.APIHash, SessionPath: cfg.Telegram.SessionPath(), MinLayer: cfg.Telegram.CallProtocol.MinLayer, MaxLayer: cfg.Telegram.CallProtocol.MaxLayer, Versions: cfg.Telegram.CallProtocol.LibraryVersions, UDPP2P: cfg.Telegram.CallProtocol.UDPP2P, UDPReflector: cfg.Telegram.CallProtocol.UDPReflector}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if command == "auth" {
		if subscriber != "" {
			name, ok := cfg.Telegram.SubscriberSessions[subscriber]
			if !ok {
				return errors.New("subscriber not configured")
			}
			cfg.Telegram.SessionName = name
			opts.SessionPath = cfg.Telegram.SessionPath()
		}
		return authenticate(ctx, opts)
	}
	probe, err := native.New(core.MediaOptions{SampleRate: 48000, FrameMS: 10})
	if err != nil {
		return err
	}
	if err = probe.Close(); err != nil {
		return err
	}
	if command == "check" {
		logger.Info("configuration and native media validated")
		return nil
	}
	return serve(ctx, cfg, opts, logger)
}

func serve(ctx context.Context, cfg config.Config, opts tgadapter.Options, logger *slog.Logger) error {
	tgclient, err := tgadapter.New(opts)
	if err != nil {
		return err
	}
	s := cfg.SIP
	sipclient, err := sipadapter.New(sipadapter.Options{Username: s.Username, Password: s.Password, Domain: s.Domain, Registrar: s.Registrar, BindAddress: s.BindAddress, Transport: s.Transport, LocalPort: s.LocalPort, RTPMin: s.RTPPortRange[0], RTPMax: s.RTPPortRange[1], CodecPriorities: s.CodecPriorities, Logger: logger})
	if err != nil {
		return err
	}
	gw := gateway.New(cfg, sipclient, tgclient, native.New, logger)
	for account, name := range cfg.Telegram.SubscriberSessions {
		personal := cfg.Telegram
		personal.SessionName = name
		options := opts
		options.SessionPath = personal.SessionPath()
		client, err := tgadapter.New(options)
		if err != nil {
			return err
		}
		gw.BindSubscriber(account, client)
	}
	api, err := control.New(control.Options{Listen: cfg.HTTP.Listen, Token: cfg.HTTP.Token, NATSURL: cfg.NATS.URL, NATSCredentials: cfg.NATS.Credentials, InstanceID: cfg.NATS.InstanceID}, gw, logger)
	if err != nil {
		return err
	}
	gw.SetPublisher(api.Publish)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	errs := make(chan error, 2)
	go func() { errs <- gw.Run(ctx) }()
	go func() { errs <- api.Run(ctx) }()
	err = <-errs
	stop()
	select {
	case other := <-errs:
		if err == nil || errors.Is(err, context.Canceled) {
			err = other
		}
	case <-time.After(30 * time.Second):
		return errors.Join(err, errors.New("shutdown timed out"))
	}
	return err
}
func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}
func authenticate(ctx context.Context, opts tgadapter.Options) error {
	reader := bufio.NewReader(os.Stdin)
	fmt.Fprint(os.Stderr, "Telegram phone number: ")
	phone, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stderr, "2FA password (empty if disabled): ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	defer clear(password)
	return tgadapter.Authenticate(ctx, opts, strings.TrimSpace(phone), string(password), func(ctx context.Context, _ *tg.AuthSentCode) (string, error) {
		fmt.Fprint(os.Stderr, "Telegram login code: ")
		code, err := reader.ReadString('\n')
		return strings.TrimSpace(code), err
	})
}
