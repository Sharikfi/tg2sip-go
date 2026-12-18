package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
	"gopkg.in/yaml.v3"
)

type Config struct {
	SIP       SIP       `yaml:"sip"`
	Telegram  Telegram  `yaml:"telegram"`
	Bridge    Bridge    `yaml:"bridge"`
	Behaviour Behaviour `yaml:"behaviour"`
	Video     Video     `yaml:"video"`
	HTTP      HTTP      `yaml:"http"`
	NATS      NATS      `yaml:"nats"`
	LogLevel  string    `yaml:"-"`
}
type SIP struct {
	Username, Password, Domain, Registrar, BindAddress string         `yaml:"-"`
	RTPTimeoutSeconds                                  int            `yaml:"rtp_timeout_seconds"`
	Transport                                          string         `yaml:"transport"`
	LocalPort                                          int            `yaml:"local_port"`
	RTPPortRange                                       []int          `yaml:"rtp_port_range"`
	CodecPriorities                                    map[string]int `yaml:"codec_priorities"`
}
type Telegram struct {
	APIID               int               `yaml:"-"`
	APIHash, SessionDir string            `yaml:"-"`
	ForwardUserID       int64             `yaml:"-"`
	SessionName         string            `yaml:"session_name"`
	CallProtocol        Protocol          `yaml:"call_protocol"`
	InboundRoutes       map[string]string `yaml:"inbound_routes"`
	SubscriberSessions  map[string]string `yaml:"subscriber_sessions"`
	OutboundRoutes      map[string]string `yaml:"outbound_routes"`
}
type Protocol struct {
	MinLayer        int      `yaml:"min_layer"`
	MaxLayer        int      `yaml:"max_layer"`
	UDPP2P          bool     `yaml:"udp_p2p"`
	UDPReflector    bool     `yaml:"udp_reflector"`
	LibraryVersions []string `yaml:"library_versions"`
}
type Bridge struct {
	SIPSampleRate int `yaml:"sip_sample_rate"`
	TGSampleRate  int `yaml:"tg_sample_rate"`
	FrameMS       int `yaml:"frame_ms"`
	JitterMS      int `yaml:"jitter_ms"`
}
type Behaviour struct {
	RejectIfBusy        bool `yaml:"reject_if_busy"`
	HangupOnTGDecline   bool `yaml:"hangup_on_tg_decline"`
	CallerIDInTGMessage bool `yaml:"caller_id_in_tg_message"`
}
type Video struct {
	SourceURL, SourceCMD, SourceUser, SourcePass, InputArgs string `yaml:"-"`
	Width                                                   int    `yaml:"width"`
	Height                                                  int    `yaml:"height"`
	FPS                                                     int    `yaml:"fps"`
}

func (v Video) Enabled() bool { return v.SourceURL != "" || v.SourceCMD != "" }

type HTTP struct {
	Listen string `yaml:"listen"`
	Token  string `yaml:"-"`
}
type NATS struct {
	URL         string `yaml:"url"`
	InstanceID  string `yaml:"instance_id"`
	Credentials string `yaml:"-"`
}

func Defaults() Config {
	return Config{
		SIP:       SIP{Transport: "udp", LocalPort: 5062, RTPPortRange: []int{4000, 4100}, CodecPriorities: map[string]int{"PCMA/8000": 200, "PCMU/8000": 180, "opus/48000": 0}},
		Telegram:  Telegram{SessionName: "gateway", CallProtocol: Protocol{MinLayer: 92, MaxLayer: 92, UDPP2P: true, UDPReflector: true, LibraryVersions: []string{"8.0.0", "9.0.0", "12.0.0", "13.0.0"}}},
		Bridge:    Bridge{SIPSampleRate: 8000, TGSampleRate: 48000, FrameMS: 20, JitterMS: 60},
		Behaviour: Behaviour{RejectIfBusy: true, HangupOnTGDecline: true, CallerIDInTGMessage: true},
		Video:     Video{Width: 640, Height: 480, FPS: 15}, HTTP: HTTP{Listen: "127.0.0.1:8080"}, NATS: NATS{InstanceID: "gateway"}, LogLevel: "INFO",
	}
}

func Load(path string) (Config, error) { return LoadWithEnv(path, os.LookupEnv) }
func LoadWithEnv(path string, env func(string) (string, bool)) (Config, error) {
	c := Defaults()
	f, err := os.Open(path) // #nosec G304 -- The administrator selects this local configuration path via CLI or environment.
	if err != nil {
		return c, err
	}
	defer func() { _ = f.Close() }()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err = dec.Decode(&c); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	get := func(key, def string) string {
		if v, ok := env(key); ok {
			return v
		}
		return def
	}
	c.SIP.Username = get("SIP_USERNAME", "")
	c.SIP.Password = get("SIP_PASSWORD", "")
	c.SIP.Domain = get("SIP_DOMAIN", "")
	c.SIP.Registrar = get("SIP_REGISTRAR", c.SIP.Domain)
	if c.SIP.Registrar == "" {
		c.SIP.Registrar = c.SIP.Domain
	}
	c.SIP.BindAddress = get("SIP_BIND_ADDRESS", "127.0.0.1")
	if c.SIP.BindAddress == "" {
		c.SIP.BindAddress = "0.0.0.0"
	}
	c.Telegram.APIHash = get("TG_API_HASH", "")
	c.Telegram.SessionDir = get("SESSION_DIR", "sessions")
	if v := get("TG_API_ID", ""); v != "" {
		c.Telegram.APIID, err = strconv.Atoi(v)
		if err != nil {
			return c, errors.New("TG_API_ID must be an integer")
		}
	}
	if v := get("TG_FORWARD_USER_ID", ""); v != "" {
		c.Telegram.ForwardUserID, err = strconv.ParseInt(v, 10, 64)
		if err != nil {
			return c, errors.New("TG_FORWARD_USER_ID must be an integer")
		}
	}
	c.Video.SourceURL = strings.TrimSpace(get("VIDEO_SOURCE_URL", ""))
	c.Video.SourceCMD = strings.TrimSpace(get("VIDEO_SOURCE_CMD", ""))
	c.Video.SourceUser = get("VIDEO_SOURCE_USER", "")
	c.Video.SourcePass = get("VIDEO_SOURCE_PASS", "")
	c.Video.InputArgs = get("VIDEO_INPUT_ARGS", "")
	c.HTTP.Listen = get("HTTP_LISTEN", c.HTTP.Listen)
	c.HTTP.Token = get("HTTP_TOKEN", "")
	c.NATS.URL = get("NATS_URL", c.NATS.URL)
	c.NATS.Credentials = get("NATS_CREDENTIALS", "")
	c.NATS.InstanceID = get("INSTANCE_ID", c.NATS.InstanceID)
	c.LogLevel = strings.ToUpper(get("LOG_LEVEL", "INFO"))
	return c, c.Validate()
}
func (c Config) Validate() error {
	for k, v := range map[string]string{"SIP_USERNAME": c.SIP.Username, "SIP_PASSWORD": c.SIP.Password, "SIP_DOMAIN": c.SIP.Domain, "TG_API_HASH": c.Telegram.APIHash} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required", k)
		}
	}
	if c.Telegram.APIID <= 0 {
		return errors.New("TG_API_ID must be positive")
	}
	if c.SIP.Transport != "udp" && c.SIP.Transport != "tcp" {
		return errors.New("sip.transport must be udp or tcp")
	}
	if c.SIP.RTPTimeoutSeconds < 0 || c.SIP.RTPTimeoutSeconds > 3600 {
		return errors.New("invalid sip.rtp_timeout_seconds")
	}
	if net.ParseIP(c.SIP.BindAddress) == nil {
		return errors.New("SIP_BIND_ADDRESS must be an IP address")
	}
	if c.SIP.LocalPort < 1 || c.SIP.LocalPort > 65535 {
		return errors.New("invalid SIP port")
	}
	p := c.SIP.RTPPortRange
	if len(p) != 2 || p[0] < 2 || p[0]%2 != 0 || p[1] <= p[0] || p[1] > 65535 {
		return errors.New("invalid RTP port range: expected even start and larger end")
	}
	if c.Bridge.TGSampleRate != 48000 {
		return errors.New("bridge.tg_sample_rate must be 48000")
	}
	if c.Bridge.FrameMS != 20 {
		return errors.New("bridge.frame_ms must be 20")
	}
	if c.Bridge.JitterMS < 20 || c.Bridge.JitterMS > 200 {
		return errors.New("bridge.jitter_ms must be between 20 and 200")
	}
	if !c.Behaviour.RejectIfBusy || !c.Behaviour.HangupOnTGDecline {
		return errors.New("single-call gateway requires reject_if_busy and hangup_on_tg_decline")
	}
	if c.Telegram.SessionName == "" || filepath.Base(c.Telegram.SessionName) != c.Telegram.SessionName || strings.ContainsAny(c.Telegram.SessionName, "/\\") {
		return errors.New("invalid telegram.session_name")
	}
	seen := map[string]bool{strings.ToLower(c.Telegram.SessionName): true}
	for account, name := range c.Telegram.SubscriberSessions {
		if !subscriberID.MatchString(account) || !sessionID.MatchString(name) || seen[strings.ToLower(name)] {
			return errors.New("invalid or duplicate telegram.subscriber_sessions binding")
		}
		seen[strings.ToLower(name)] = true
	}
	ptl := c.Telegram.CallProtocol
	if ptl.MinLayer <= 0 || ptl.MaxLayer < ptl.MinLayer || len(ptl.LibraryVersions) == 0 {
		return errors.New("invalid telegram.call_protocol")
	}
	if c.Video.Width < 2 || c.Video.Width > 3840 || c.Video.Width%2 != 0 || c.Video.Height < 2 || c.Video.Height > 2160 || c.Video.Height%2 != 0 || c.Video.FPS < 1 || c.Video.FPS > 60 {
		return errors.New("invalid video dimensions or FPS")
	}
	if c.Video.SourceURL != "" && c.Video.SourceCMD != "" {
		return errors.New("configure only one video source")
	}
	for ext, target := range c.Telegram.OutboundRoutes {
		if !shortNumber.MatchString(ext) || ext == "8000" || !speeddial.ValidateTarget(target) {
			return errors.New("invalid telegram.outbound_routes extension or target")
		}
	}
	for k, v := range c.Telegram.InboundRoutes {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("invalid inbound route")
		}
	}
	return nil
}

var subscriberID = regexp.MustCompile(`^[0-9]{1,32}$`)
var sessionID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var shortNumber = regexp.MustCompile(`^[0-9]{1,4}$`)

func IsShortNumber(number string) bool { return shortNumber.MatchString(number) }

func (t Telegram) SpeedDial(dest string) (string, bool) {
	if t.OutboundRoutes == nil || !shortNumber.MatchString(dest) {
		return "", false
	}
	return t.OutboundRoutes[dest], true
}

func (t Telegram) SessionPath() string {
	return filepath.Join(t.SessionDir, t.SessionName+".gotd.json")
}
