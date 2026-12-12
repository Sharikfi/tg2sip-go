package core

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrBusy        = errors.New("gateway is busy")
	ErrUnavailable = errors.New("gateway is not ready")
	ErrNotFound    = errors.New("call not found")
	ErrInvalid     = errors.New("invalid request")
)

type Caller struct {
	ID                                   int64
	FirstName, LastName, Username, Phone string
}

type SIPCall interface {
	ID() string
	Caller() string
	Destination() string
	Ring() error
	Answer(context.Context) error
	Close(context.Context, int) error
	Done() <-chan struct{}
	Audio() (io.Reader, io.Writer, int, error)
}

type SIP interface {
	Run(context.Context, func(SIPCall)) error
	Dial(context.Context, string, map[string]string) (SIPCall, error)
}

type Incoming struct {
	ID, AccessHash int64
	Caller         Caller
	GAHash         []byte
	Video          bool
}

type DHConfig struct {
	G         int32
	P, Random []byte
}
type Exchange struct {
	Public      []byte
	Fingerprint int64
}
type Server struct {
	ID                 int64
	IP, IPv6           string
	Port               int32
	Username, Password string
	TURN, STUN, TCP    bool
	PeerTag            []byte
}
type Connection struct {
	GAOrB       []byte
	Fingerprint int64
	Servers     []Server
	Versions    []string
	P2P         bool
}

type TGCall interface {
	ID() int64
	UserID() int64
	Accepted(context.Context) ([]byte, error)
	Confirm(context.Context, Exchange) (Connection, error)
	Accept(context.Context, []byte) (Connection, error)
	Received(context.Context) error
	SendSignaling(context.Context, []byte) error
	Signaling() <-chan []byte
	Done() <-chan struct{}
	Close(context.Context, bool) error
}

type Telegram interface {
	Run(context.Context, func(Incoming)) error
	DH(context.Context) (DHConfig, error)
	Outgoing(context.Context, string, []byte, bool) (TGCall, error)
	Incoming(context.Context, Incoming) (TGCall, error)
	Reject(context.Context, Incoming, bool) error
	Resolve(context.Context, string) (int64, error)
	PrepareOutgoing(context.Context, string) (int64, func(context.Context) error, error)
	Notify(context.Context, int64, string) error
}

type MediaOptions struct {
	SampleRate, FrameMS               int
	VideoWidth, VideoHeight, VideoFPS int
}
type Media interface {
	Init(context.Context, int64, DHConfig, []byte) ([]byte, error)
	Exchange(context.Context, []byte, int64) (Exchange, error)
	Connect(context.Context, Connection) error
	SendSignaling(context.Context, []byte) error
	Signaling() <-chan []byte
	Done() <-chan struct{}
	PushAudio([]byte) error
	PullAudio([]byte) int
	PushVideo([]byte, int64) error
	Close() error
}
type MediaFactory func(MediaOptions) (Media, error)

type Snapshot struct {
	ID        string    `json:"id,omitempty"`
	State     string    `json:"state"`
	Direction string    `json:"direction,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	Ready     bool      `json:"ready"`
}

type Event struct {
	Sequence uint64
	Snapshot Snapshot
	Reason   string
	At       time.Time
}
type Controller interface {
	Status() Snapshot
	Hangup(context.Context, string) error
}
