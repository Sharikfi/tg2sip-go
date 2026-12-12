package video

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/config"
)

func Args(c config.Video) ([]string, error) {
	if c.SourceCMD != "" {
		return []string{"sh", "-c", c.SourceCMD}, nil
	}
	u, err := url.Parse(c.SourceURL)
	if err != nil {
		return nil, fmt.Errorf("invalid video URL")
	}
	if c.SourceUser != "" {
		u.User = url.UserPassword(c.SourceUser, c.SourcePass)
	}
	args := []string{"ffmpeg", "-nostdin", "-v", "error"}
	if u.Scheme == "http" || u.Scheme == "https" {
		args = append(args, "-reconnect", "1", "-reconnect_at_eof", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "2")
	}
	extra, err := splitArgs(c.InputArgs)
	if err != nil {
		return nil, err
	}
	args = append(args, extra...)
	return append(args, "-i", u.String(), "-f", "rawvideo", "-r", fmt.Sprint(c.FPS), "-pix_fmt", "yuv420p", "-vf", fmt.Sprintf("scale=%d:%d", c.Width, c.Height), "pipe:1"), nil
}
func Run(ctx context.Context, c config.Video, push func([]byte, int64) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args, err := Args(c)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) // #nosec G204 -- Video sources and the optional shell command are trusted administrator configuration.
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("video pipe: %w", err)
	}
	// FFmpeg diagnostics can contain source credentials.
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("start video source: executable unavailable")
	}
	defer func() {
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	size := c.Width * c.Height * 3 / 2
	frames := make(chan []byte, 2)
	free := make(chan []byte, 3)
	for range 3 {
		free <- make([]byte, size)
	}
	readDone := make(chan struct{})
	defer func() { cancel(); _ = stdout.Close(); <-readDone }()
	go readFrames(ctx, stdout, frames, free, readDone)
	ticker := time.NewTicker(time.Second / time.Duration(c.FPS))
	defer ticker.Stop()
	start := time.Now()
	var last int64 = -1
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			var frame []byte
			select {
			case frame = <-frames:
				if frame == nil {
					return io.EOF
				}
			default:
				continue
			}
			stamp := max(last+1, time.Since(start).Milliseconds())
			last = stamp
			err := push(frame, stamp)
			free <- frame
			if err != nil {
				return err
			}
		}
	}
}
func readFrames(ctx context.Context, source io.Reader, frames chan []byte, free chan []byte, done chan struct{}) {
	defer close(done)
	defer close(frames)
	for {
		var frame []byte
		select {
		case <-ctx.Done():
			return
		case frame = <-free:
		}
		if _, err := io.ReadFull(source, frame); err != nil {
			return
		}
		select {
		case frames <- frame:
		case <-ctx.Done():
			return
		default:
			select {
			case old := <-frames:
				free <- old
			default:
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}
}

func splitArgs(s string) ([]string, error) {
	var args []string
	var b strings.Builder
	var quote rune
	escaped, started := false, false
	for _, r := range s {
		if escaped {
			b.WriteRune(r)
			escaped = false
			started = true
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			started = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			started = true
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			if started {
				args = append(args, b.String())
				b.Reset()
				started = false
			}
			continue
		}
		b.WriteRune(r)
		started = true
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("invalid VIDEO_INPUT_ARGS quoting")
	}
	if started {
		args = append(args, b.String())
	}
	return args, nil
}
