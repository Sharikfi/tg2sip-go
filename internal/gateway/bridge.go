package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/audio"
)

func (g *Gateway) bridge(c *call) error {
	r, w, rate, err := c.sip.Audio()
	if err != nil {
		return err
	}
	if rate != 8000 && rate != 48000 {
		return fmt.Errorf("unsupported PCM rate %d", rate)
	}
	g.transition(c, "bridged")
	activity := make(chan struct{}, 1)
	audioErrors := make(chan error, 2)
	ring := audio.NewRing(48000 * 2 * g.cfg.Bridge.JitterMS / 1000)
	c.workers.Add(2)
	go func() {
		defer c.workers.Done()
		src := make([]byte, rate/50*2)
		dst := make([]byte, 1920)
		resample := audio.NewResampler(rate, 48000)
		for {
			if _, err := io.ReadFull(r, src); err != nil {
				select {
				case audioErrors <- err:
				default:
				}
				return
			}
			n := resample.Convert(dst, src)
			if c.ctx.Err() != nil {
				return
			}
			_, _ = ring.Write(dst[:n])
			select {
			case activity <- struct{}{}:
			default:
			}
		}
	}()
	go func() {
		defer c.workers.Done()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			gaps, dropped := ring.Stats()
			g.log.Info("SIP capture stats", "call", c.id, "underruns", gaps, "dropped_ms", dropped/96)
		}()
		capture := make([]byte, 960)
		playback := make([]byte, 960)
		out := make([]byte, rate/100*2)
		resample := audio.NewResampler(48000, rate)
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				ring.ReadFrame(capture)
				if err := c.media.PushAudio(capture); err != nil {
					select {
					case audioErrors <- err:
					default:
					}
					return
				}
				clear(playback)
				c.media.PullAudio(playback)
				n := resample.Convert(out, playback)
				if err := writeFull(w, out[:n]); err != nil {
					select {
					case audioErrors <- err:
					default:
					}
					return
				}
			}
		}
	}()
	g.startVideo(c)
	return waitAudio(c.ctx, audioErrors, activity, time.Duration(g.cfg.SIP.RTPTimeoutSeconds)*time.Second)
}

func waitAudio(ctx context.Context, failures <-chan error, activity <-chan struct{}, timeout time.Duration) error {
	var timer *time.Timer
	var expired <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	} else {
		activity = nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failures:
			return err
		case <-expired:
			return errors.New("SIP RTP timeout")
		case <-activity:
			timer.Reset(timeout)
		}
	}
}
func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
