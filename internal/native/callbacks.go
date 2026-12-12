//go:build ntgcalls && cgo

package native

/*
#include "ntgcalls.h"
*/
import "C"

import (
	"runtime/cgo"
	"unsafe"
)

//export goNTGState
func goNTGState(handle C.uintptr_t, state C.int, kind C.int) {
	m := cgo.Handle(handle).Value().(*media)
	if kind != C.NTG_CONNECTION_KIND_NORMAL {
		return
	}
	switch state {
	case C.NTG_CONNECTION_STATE_CONNECTED:
		m.readyOnce.Do(func() { close(m.ready) })
	case C.NTG_CONNECTION_STATE_FAILED, C.NTG_CONNECTION_STATE_TIMEOUT, C.NTG_CONNECTION_STATE_CLOSED:
		m.finish()
	}
}

//export goNTGSignal
func goNTGSignal(handle C.uintptr_t, data *C.uint8_t, n C.size_t) {
	m := cgo.Handle(handle).Value().(*media)
	select {
	case <-m.done:
		return
	default:
	}
	if n == 0 || n > maxSignalingBytes {
		m.finish()
		return
	}
	if !m.signalMu.TryLock() {
		m.finish()
		return
	}
	defer m.signalMu.Unlock()
	if len(m.signaling) == cap(m.signaling) {
		m.finish()
		return
	}
	packet := C.GoBytes(unsafe.Pointer(data), C.int(n))
	select {
	case m.signaling <- packet:
	default:
		m.finish()
	}
}

//export goNTGFrames
func goNTGFrames(handle C.uintptr_t, mode C.int, device C.int, frames *C.ntg_frame, n C.size_t) {
	if mode != C.NTG_STREAM_MODE_PLAYBACK || device != C.NTG_STREAM_DEVICE_MICROPHONE {
		return
	}
	m := cgo.Handle(handle).Value().(*media)
	select {
	case <-m.done:
		return
	default:
	}
	if n > 64 || !m.audioMu.TryLock() {
		return
	}
	defer m.audioMu.Unlock()
	for _, frame := range unsafe.Slice(frames, int(n)) {
		if frame.data_len != audioFrameBytes {
			continue
		}
		if m.size+audioFrameBytes > len(m.audio) {
			m.read = (m.read + audioFrameBytes) % len(m.audio)
			m.size -= audioFrameBytes
		}
		data := unsafe.Slice((*byte)(unsafe.Pointer(frame.data)), audioFrameBytes)
		write := (m.read + m.size) % len(m.audio)
		first := min(audioFrameBytes, len(m.audio)-write)
		copy(m.audio[write:write+first], data[:first])
		copy(m.audio[:audioFrameBytes-first], data[first:])
		m.size += audioFrameBytes
	}
}
