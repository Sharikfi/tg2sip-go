package sip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	sips "github.com/emiago/sipgo/sip"
)

type Call struct {
	mu                          sync.Mutex
	id, caller, destination     string
	incoming                    *diago.DialogServerSession
	outgoing                    *diago.DialogClientSession
	tx                          sips.ServerTransaction
	med                         *diago.DialogMedia
	answered, answering, closed bool
	done                        chan struct{}
	doneOnce                    sync.Once
	closeOnce                   sync.Once
	closeDone                   chan struct{}
	closeErr                    error
	audioReader                 io.Reader
	audioWriter                 io.Writer
	sampleRate                  int
	codec                       media.Codec
}

var _ core.SIPCall = (*Call)(nil)

func newIncoming(d *diago.DialogServerSession, tx sips.ServerTransaction) *Call {
	c := &Call{id: d.ID, caller: d.FromUser(), destination: d.ToUser(), incoming: d, tx: tx, done: make(chan struct{}), closeDone: make(chan struct{})}
	d.OnState(func(s sips.DialogState) {
		if s == sips.DialogStateEnded {
			c.finish()
		}
	})
	if d.Context().Err() != nil {
		c.finish()
	}
	return c
}
func newOutgoing(d *diago.DialogClientSession) *Call {
	c := &Call{outgoing: d, done: make(chan struct{}), closeDone: make(chan struct{})}
	d.OnState(func(s sips.DialogState) {
		if s == sips.DialogStateEnded {
			c.finish()
		}
	})
	return c
}
func (c *Call) ID() string            { c.mu.Lock(); defer c.mu.Unlock(); return c.id }
func (c *Call) Caller() string        { return c.caller }
func (c *Call) Destination() string   { return c.destination }
func (c *Call) Done() <-chan struct{} { return c.done }
func (c *Call) finish()               { c.doneOnce.Do(func() { close(c.done) }) }

func (c *Call) Ring() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return core.ErrNotFound
	}
	if c.incoming == nil || c.answered || c.answering {
		return nil
	}
	select {
	case <-c.done:
		return core.ErrNotFound
	default:
	}
	return c.incoming.Ringing()
}

func (c *Call) Answer(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return core.ErrNotFound
	}
	if c.answered {
		c.mu.Unlock()
		return nil
	}
	if c.incoming == nil || c.answering {
		c.mu.Unlock()
		return core.ErrInvalid
	}
	select {
	case <-c.done:
		c.mu.Unlock()
		return core.ErrNotFound
	default:
	}
	c.answering = true
	d, tx := c.incoming, c.tx
	c.mu.Unlock()
	stop := context.AfterFunc(ctx, func() {
		if tx != nil {
			tx.Terminate()
		}
	})
	med, err := d.Answer(diago.AnswerOptions{OnMediaUpdate: c.updateMedia})
	stop()
	c.mu.Lock()
	c.answering = false
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if c.closed && err == nil {
		err = core.ErrNotFound
	}
	if err == nil {
		c.med = med
		c.answered = true
	}
	c.mu.Unlock()
	if err != nil && med != nil {
		_ = med.Close()
	}
	return err
}

func (c *Call) Close(ctx context.Context, status int) error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		med := c.med
		c.mu.Unlock()
		c.finish()
		if med != nil {
			_ = med.Close()
		}
		go func() {
			defer close(c.closeDone)
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var err error
			if c.incoming != nil {
				stop := context.AfterFunc(closeCtx, func() {
					if c.tx != nil {
						c.tx.Terminate()
					}
				})
				state := c.incoming.LoadState()
				switch {
				case state == sips.DialogStateEnded:
				case state >= sips.DialogStateEstablished:
					err = c.incoming.Bye(closeCtx)
				default:
					if status < 400 || status > 699 {
						status = 480
					}
					err = c.incoming.Respond(status, statusReason(status), nil)
				}
				stop()
				if c.tx != nil {
					c.tx.Terminate()
				}
				err = errors.Join(err, c.incoming.Close())
			} else if c.outgoing != nil {
				if c.outgoing.LoadState() >= sips.DialogStateEstablished && c.outgoing.LoadState() != sips.DialogStateEnded {
					err = c.outgoing.Hangup(closeCtx)
				}
				err = errors.Join(err, c.outgoing.Close())
			}
			c.closeErr = err
		}()
	})
	select {
	case <-c.closeDone:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func statusReason(status int) string {
	switch status {
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	case 487:
		return "Request Terminated"
	case 488:
		return "Not Acceptable Here"
	case 503:
		return "Service Unavailable"
	default:
		return "Call Rejected"
	}
}

func (c *Call) setMedia(med *diago.DialogMedia) { c.mu.Lock(); c.med = med; c.mu.Unlock() }
func (c *Call) updateMedia(med *diago.DialogMedia) {
	c.mu.Lock()
	previousRate := c.sampleRate
	previousCodec := c.codec
	c.med = med
	c.mu.Unlock()
	if previousRate != 0 {
		codec := media.CodecAudioFromSession(med.MediaSession())
		if !codec.Matches(previousCodec) || codec.SampleDur != previousCodec.SampleDur {
			c.finish()
		}
	}
}

func (c *Call) Audio() (io.Reader, io.Writer, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.answered || c.med == nil {
		return nil, nil, 0, core.ErrUnavailable
	}
	if c.audioReader != nil {
		return c.audioReader, c.audioWriter, c.sampleRate, nil
	}
	codec := media.CodecAudioFromSession(c.med.MediaSession())
	if codec.NumChannels != 1 {
		return nil, nil, 0, fmt.Errorf("SIP audio must be mono")
	}
	reader, err := c.med.AudioReader()
	if err != nil {
		return nil, nil, 0, err
	}
	writer := &unpacedRTPWriter{call: c, first: true}
	pcmReader, err := newPCMReader(reader, codec)
	if err != nil {
		return nil, nil, 0, err
	}
	pcmWriter, err := newPCMWriter(writer, codec, c.done)
	if err != nil {
		return nil, nil, 0, err
	}
	c.codec = codec
	c.audioReader, c.audioWriter, c.sampleRate = pcmReader, pcmWriter, int(codec.SampleRate)
	return c.audioReader, c.audioWriter, c.sampleRate, nil
}
