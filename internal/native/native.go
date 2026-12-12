//go:build ntgcalls && cgo

package native

/*
#cgo LDFLAGS: -lntgcalls
#include <stdlib.h>
#include "ntgcalls.h"
extern void goNTGState(uintptr_t, int, int);
extern void goNTGFrames(uintptr_t, int, int, const ntg_frame*, size_t);
extern void goNTGSignal(uintptr_t, const uint8_t*, size_t);
static void bridge_state(ntg_instance* h, int64_t id, ntg_connection_info s, void* u) { goNTGState((uintptr_t)u, s.state, s.kind); }
static void bridge_frames(ntg_instance* h, int64_t id, ntg_stream_mode m, ntg_stream_device d, const ntg_frame* f, size_t n, void* u) { goNTGFrames((uintptr_t)u, m, d, f, n); }
static void bridge_signal(ntg_instance* h, int64_t id, const uint8_t* d, size_t n, void* u) { goNTGSignal((uintptr_t)u, d, n); }
static ntg_result bridge_register(ntg_instance* h, uintptr_t u) {
 ntg_result r = ntg_on_connection_change_callback(h, bridge_state, (void*)u);
 if (r) return r;
 r = ntg_on_frames_callback(h, bridge_frames, (void*)u);
 if (r) return r;
 return ntg_on_signaling_data_callback(h, bridge_signal, (void*)u);
}
static ntg_result bridge_sources(ntg_instance* h, int64_t id, int w, int height, int fps) {
 ntg_audio_description a = {NTG_MEDIA_SOURCE_EXTERNAL, 48000, 1, "", false};
 ntg_video_description v = {NTG_MEDIA_SOURCE_EXTERNAL, w, height, fps, "", false};
 ntg_media_description capture = {&a, NULL, w ? &v : NULL, NULL};
 ntg_result r = ntg_set_stream_sources(h, id, NTG_STREAM_MODE_CAPTURE, capture);
 if (r) return r;
 ntg_media_description playback = {&a, NULL, NULL, NULL};
 return ntg_set_stream_sources(h, id, NTG_STREAM_MODE_PLAYBACK, playback);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/cgo"
	"strings"
	"sync"
	"unsafe"

	"github.com/Sharikfi/tg2sip-go/internal/core"
)

const audioFrameBytes = 960
const audioBufferBytes = audioFrameBytes * 20
const maxSignalingBytes = 1 << 20

type media struct {
	mu          sync.Mutex
	handle      *C.ntg_instance
	callback    cgo.Handle
	opts        core.MediaOptions
	uid         int64
	initialized bool
	exchanged   bool
	connected   bool
	closed      bool
	done        chan struct{}
	doneOnce    sync.Once
	ready       chan struct{}
	readyOnce   sync.Once
	signaling   chan []byte
	signalMu    sync.Mutex
	audioMu     sync.Mutex
	audio       [audioBufferBytes]byte
	read, size  int
}

func New(opts core.MediaOptions) (core.Media, error) {
	if opts.SampleRate != 48000 || (opts.FrameMS != 10 && opts.FrameMS != 20) {
		return nil, fmt.Errorf("NTgCalls requires 48000 Hz mono PCM with 10 or 20 ms bridge frames")
	}
	if opts.VideoWidth < 0 || opts.VideoHeight < 0 || opts.VideoFPS < 0 || opts.VideoWidth > 4096 || opts.VideoHeight > 4096 || opts.VideoFPS > 60 || opts.VideoWidth%2 != 0 || opts.VideoHeight%2 != 0 || ((opts.VideoWidth == 0 || opts.VideoHeight == 0 || opts.VideoFPS == 0) && (opts.VideoWidth != 0 || opts.VideoHeight != 0 || opts.VideoFPS != 0)) {
		return nil, fmt.Errorf("invalid NTgCalls video dimensions or frame rate")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if v := strings.TrimPrefix(C.GoString(C.ntg_get_version()), "v"); v != "3.0.7" {
		return nil, fmt.Errorf("NTgCalls ABI version mismatch: expected 3.0.7, got %q", v)
	}
	m := &media{opts: opts, done: make(chan struct{}), ready: make(chan struct{}), signaling: make(chan []byte, 32)}
	m.handle = C.ntg_instance_create()
	if m.handle == nil {
		return nil, errors.New("create NTgCalls instance failed")
	}
	m.callback = cgo.NewHandle(m)
	if err := result(C.bridge_register(m.handle, C.uintptr_t(m.callback))); err != nil {
		C.ntg_instance_destroy(m.handle)
		m.callback.Delete()
		return nil, err
	}
	return m, nil
}

func result(r C.ntg_result) error {
	if r == 0 {
		return nil
	}
	return fmt.Errorf("NTgCalls (%d): %s", int(r), C.GoString(C.ntg_last_error()))
}

func bytesPtr(b []byte) *C.uint8_t {
	if len(b) == 0 {
		return nil
	}
	return (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(b)))
}

func (m *media) usable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return core.ErrUnavailable
	}
	select {
	case <-m.done:
		return core.ErrUnavailable
	default:
		return nil
	}
}

func (m *media) Init(ctx context.Context, uid int64, dh core.DHConfig, hash []byte) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return nil, err
	}
	if m.initialized || uid <= 0 || len(dh.P) != 256 || len(dh.Random) != 256 || (len(hash) != 0 && len(hash) != 32) {
		return nil, core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := result(C.ntg_create_p2p_call(m.handle, C.int64_t(uid))); err != nil {
		return nil, err
	}
	m.uid = uid
	m.initialized = true
	if err := result(C.bridge_sources(m.handle, C.int64_t(uid), C.int(m.opts.VideoWidth), C.int(m.opts.VideoHeight), C.int(m.opts.VideoFPS))); err != nil {
		return nil, err
	}
	p := C.CBytes(dh.P)
	defer C.free(p)
	random := C.CBytes(dh.Random)
	defer C.free(random)
	cfg := C.ntg_dh_config{g: C.int32_t(dh.G), p: (*C.uint8_t)(p), p_len: C.size_t(len(dh.P)), random: (*C.uint8_t)(random), random_len: C.size_t(len(dh.Random))}
	var out *C.uint8_t
	var n C.size_t
	err := result(C.ntg_init_exchange(m.handle, C.int64_t(uid), cfg, bytesPtr(hash), C.size_t(len(hash)), &out, &n))
	runtime.KeepAlive(hash)
	if err != nil {
		return nil, err
	}
	defer C.ntg_bytes_free(unsafe.Pointer(out))
	return C.GoBytes(unsafe.Pointer(out), C.int(n)), nil
}

func (m *media) Exchange(ctx context.Context, public []byte, fingerprint int64) (core.Exchange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return core.Exchange{}, err
	}
	if !m.initialized || m.exchanged || len(public) == 0 || len(public) > 256 {
		return core.Exchange{}, core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var out C.ntg_auth_params
	err := result(C.ntg_exchange_keys(m.handle, C.int64_t(m.uid), bytesPtr(public), C.size_t(len(public)), C.int64_t(fingerprint), &out))
	runtime.KeepAlive(public)
	if err != nil {
		return core.Exchange{}, err
	}
	defer C.ntg_auth_params_free(&out)
	m.exchanged = true
	return core.Exchange{Public: C.GoBytes(unsafe.Pointer(out.g_a_or_b), C.int(out.g_a_or_b_len)), Fingerprint: int64(out.key_fingerprint)}, nil
}

func (m *media) Connect(ctx context.Context, connection core.Connection) error {
	err := m.connect(ctx, connection)
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
		return core.ErrUnavailable
	case <-m.ready:
		return nil
	}
}

func (m *media) connect(ctx context.Context, connection core.Connection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return err
	}
	if !m.exchanged || m.connected || len(connection.Servers) == 0 || len(connection.Servers) > 64 || len(connection.Versions) == 0 || len(connection.Versions) > 32 {
		return core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	servers := (*C.ntg_rtc_server)(C.calloc(C.size_t(len(connection.Servers)), C.size_t(unsafe.Sizeof(C.ntg_rtc_server{}))))
	if servers == nil {
		return errors.New("allocate NTgCalls servers failed")
	}
	defer C.free(unsafe.Pointer(servers))
	raw := unsafe.Slice(servers, len(connection.Servers))
	for i, s := range connection.Servers {
		if s.Port <= 0 || s.Port > 65535 {
			return core.ErrInvalid
		}
		raw[i].id = C.uint64_t(s.ID)
		raw[i].port = C.uint16_t(s.Port)
		raw[i].ipv4 = C.CString(s.IP)
		defer C.free(unsafe.Pointer(raw[i].ipv4))
		raw[i].ipv6 = C.CString(s.IPv6)
		defer C.free(unsafe.Pointer(raw[i].ipv6))
		if s.Username != "" {
			raw[i].username = C.CString(s.Username)
			defer C.free(unsafe.Pointer(raw[i].username))
		}
		if s.Password != "" {
			raw[i].password = C.CString(s.Password)
			defer C.free(unsafe.Pointer(raw[i].password))
		}
		raw[i].turn = C.bool(s.TURN)
		raw[i].stun = C.bool(s.STUN)
		raw[i].tcp = C.bool(s.TCP)
		if len(s.PeerTag) != 0 {
			raw[i].peer_tag = (*C.uint8_t)(C.CBytes(s.PeerTag))
			raw[i].peer_tag_len = C.size_t(len(s.PeerTag))
			defer C.free(unsafe.Pointer(raw[i].peer_tag))
		}
	}
	versions := (**C.char)(C.calloc(C.size_t(len(connection.Versions)), C.size_t(unsafe.Sizeof(uintptr(0)))))
	if versions == nil {
		return errors.New("allocate NTgCalls versions failed")
	}
	defer C.free(unsafe.Pointer(versions))
	for i, v := range connection.Versions {
		unsafe.Slice(versions, len(connection.Versions))[i] = C.CString(v)
		defer C.free(unsafe.Pointer(unsafe.Slice(versions, len(connection.Versions))[i]))
	}
	if err := result(C.ntg_connect_p2p(m.handle, C.int64_t(m.uid), servers, C.size_t(len(raw)), versions, C.size_t(len(connection.Versions)), C.bool(connection.P2P), nil)); err != nil {
		return err
	}
	m.connected = true
	return nil
}

func (m *media) SendSignaling(ctx context.Context, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return err
	}
	if !m.initialized || len(data) == 0 || len(data) > maxSignalingBytes {
		return core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := result(C.ntg_send_signaling_data(m.handle, C.int64_t(m.uid), bytesPtr(data), C.size_t(len(data))))
	runtime.KeepAlive(data)
	return err
}

func (m *media) Signaling() <-chan []byte { return m.signaling }
func (m *media) Done() <-chan struct{}    { return m.done }
func (m *media) finish()                  { m.doneOnce.Do(func() { close(m.done) }) }

func (m *media) PushAudio(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !m.connected {
		return core.ErrUnavailable
	}
	select {
	case <-m.done:
		return core.ErrUnavailable
	default:
	}
	if len(data) == 0 || len(data)%audioFrameBytes != 0 || len(data) > audioFrameBytes*10 {
		return core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for offset := 0; offset < len(data); offset += audioFrameBytes {
		if err := result(C.ntg_send_external_frame(m.handle, C.int64_t(m.uid), C.NTG_STREAM_DEVICE_MICROPHONE, bytesPtr(data[offset:]), audioFrameBytes, C.ntg_frame_data{})); err != nil {
			return err
		}
	}
	runtime.KeepAlive(data)
	return nil
}

func (m *media) PullAudio(out []byte) int {
	m.audioMu.Lock()
	defer m.audioMu.Unlock()
	n := min(len(out), m.size)
	first := min(n, len(m.audio)-m.read)
	copy(out, m.audio[m.read:m.read+first])
	copy(out[first:n], m.audio[:n-first])
	m.read = (m.read + n) % len(m.audio)
	m.size -= n
	clear(out[n:])
	return n
}

func (m *media) PushVideo(data []byte, timestamp int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !m.connected {
		return core.ErrUnavailable
	}
	select {
	case <-m.done:
		return core.ErrUnavailable
	default:
	}
	if m.opts.VideoWidth == 0 || len(data) != m.opts.VideoWidth*m.opts.VideoHeight*3/2 {
		return core.ErrInvalid
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	frame := C.ntg_frame_data{absolute_capture_timestamp_ms: C.int64_t(timestamp), width: C.uint16_t(m.opts.VideoWidth), height: C.uint16_t(m.opts.VideoHeight)}
	err := result(C.ntg_send_external_frame(m.handle, C.int64_t(m.uid), C.NTG_STREAM_DEVICE_CAMERA, bytesPtr(data), C.size_t(len(data)), frame))
	runtime.KeepAlive(data)
	return err
}

func (m *media) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	m.finish()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var err error
	if m.initialized {
		err = result(C.ntg_stop(m.handle, C.int64_t(m.uid)))
	}
	C.ntg_instance_destroy(m.handle)
	m.callback.Delete()
	m.handle = nil
	m.audioMu.Lock()
	clear(m.audio[:])
	m.read = 0
	m.size = 0
	m.audioMu.Unlock()
	return err
}

var _ core.Media = (*media)(nil)
