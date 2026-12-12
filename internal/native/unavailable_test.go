//go:build !ntgcalls || !cgo

package native

import (
	"strings"
	"testing"

	"github.com/Sharikfi/tg2sip-go/internal/core"
)

func TestUnavailable(t *testing.T) {
	m, err := New(core.MediaOptions{SampleRate: 48000, FrameMS: 20})
	if m != nil || err == nil || !strings.Contains(err.Error(), "-tags ntgcalls") {
		t.Fatalf("New = %v, %v", m, err)
	}
}
