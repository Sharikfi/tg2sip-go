//go:build !ntgcalls || !cgo

package native

import (
	"fmt"

	"github.com/Sharikfi/tg2sip-go/internal/core"
)

func New(core.MediaOptions) (core.Media, error) {
	return nil, fmt.Errorf("Telegram media unavailable: build with CGO_ENABLED=1 and -tags ntgcalls, and install NTgCalls v3.0.7")
}
