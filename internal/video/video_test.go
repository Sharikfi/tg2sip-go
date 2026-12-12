package video

import (
	"strings"
	"testing"

	"github.com/Sharikfi/tg2sip-go/internal/config"
)

func TestArgsNoShell(t *testing.T) {
	v := config.Video{SourceURL: "https://camera/video?x=a;b", SourceUser: "u@x", SourcePass: "p:a", InputArgs: `-f mjpeg -headers 'X-Test: value'`, Width: 640, Height: 480, FPS: 15}
	args, err := Args(v)
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "ffmpeg" {
		t.Fatal(args)
	}
	if !strings.Contains(strings.Join(args, " "), "u%40x:p%3Aa@camera") {
		t.Fatal("credentials not encoded")
	}
	found := false
	for _, arg := range args {
		if arg == "X-Test: value" {
			found = true
		}
	}
	if !found {
		t.Fatal(args)
	}
}
func TestSplitArgs(t *testing.T) {
	if _, err := splitArgs(`-f "unterminated`); err == nil {
		t.Fatal("invalid quotes accepted")
	}
	a, err := splitArgs(`-f mjpeg "" 'a b'`)
	if err != nil || len(a) != 4 || a[2] != "" || a[3] != "a b" {
		t.Fatal(a, err)
	}
}
