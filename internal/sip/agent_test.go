package sip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/emiago/diago"
	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	sips "github.com/emiago/sipgo/sip"
)

func TestPCMReaderSmallBuffers(t *testing.T) {
	for _, codec := range []media.Codec{media.CodecAudioAlaw, media.CodecAudioUlaw} {
		t.Run(codec.Name, func(t *testing.T) {
			encoded := bytes.Repeat([]byte{0x55, 0xd5, 0xff, 0x7f}, 40)
			decoder := &audio.PCMDecoder{}
			if err := decoder.Init(codec); err != nil {
				t.Fatal(err)
			}
			want := make([]byte, len(encoded)*2)
			n, err := decoder.DecoderTo(want, encoded)
			if err != nil {
				t.Fatal(err)
			}
			want = want[:n]
			r, err := newPCMReader(bytes.NewReader(encoded), codec)
			if err != nil {
				t.Fatal(err)
			}
			var got []byte
			buf := make([]byte, 17)
			for {
				n, err := r.Read(buf)
				got = append(got, buf[:n]...)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("decoded samples changed: got %d want %d", len(got), len(want))
			}
		})
	}
}

type packetSink struct{ packets [][]byte }

func (w *packetSink) Write(p []byte) (int, error) {
	w.packets = append(w.packets, bytes.Clone(p))
	return len(p), nil
}
func TestPCMWriterFramesPartialWrites(t *testing.T) {
	for _, codec := range []media.Codec{media.CodecAudioAlaw, media.CodecAudioUlaw} {
		t.Run(codec.Name, func(t *testing.T) {
			target := &packetSink{}
			w, err := newPCMWriter(target, codec, make(chan struct{}))
			if err != nil {
				t.Fatal(err)
			}
			pcm := make([]byte, codec.Samples16()*3)
			for i := range pcm {
				pcm[i] = byte(i)
			}
			for start := 0; start < len(pcm); {
				end := min(start+71, len(pcm))
				n, err := w.Write(pcm[start:end])
				if err != nil || n != end-start {
					t.Fatalf("Write=%d,%v", n, err)
				}
				start = end
			}
			if len(target.packets) != 3 {
				t.Fatalf("got %d packets", len(target.packets))
			}
			for _, p := range target.packets {
				if len(p) != 160 {
					t.Fatalf("encoded packet=%d", len(p))
				}
			}
		})
	}
}
func TestPCMWriterClosed(t *testing.T) {
	done := make(chan struct{})
	close(done)
	w, err := newPCMWriter(io.Discard, media.CodecAudioAlaw, done)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(make([]byte, 320)); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestCallerHeaders(t *testing.T) {
	hh, err := callerHeaders(map[string]string{"X-TG-ID": "1", "X-TG-FirstName": "Alice\r\nInjected: yes\x00", "X-TG-Phone": " "})
	if err != nil {
		t.Fatal(err)
	}
	if len(hh) != 2 {
		t.Fatalf("headers=%d", len(hh))
	}
	for _, h := range hh {
		if strings.ContainsAny(h.Value(), "\r\n\x00") {
			t.Fatal("header injection")
		}
	}
	if _, err := callerHeaders(map[string]string{"Via": "bad"}); err == nil {
		t.Fatal("unexpected header accepted")
	}
}
func TestCodecs(t *testing.T) {
	cc, err := selectCodecs(map[string]int{"PCMU/8000": 180, "PCMA/8000": 200, "opus/48000": 0})
	if err != nil || len(cc) != 2 || cc[0].Name != "pcma" {
		t.Fatalf("codecs=%v err=%v", cc, err)
	}
	if _, err := selectCodecs(map[string]int{"PCMA/8000": 0}); err == nil {
		t.Fatal("empty codecs allowed")
	}
	if _, err := selectCodecs(map[string]int{"broken": 10}); err == nil {
		t.Fatal("unknown codec allowed")
	}
}

func testOptions(t *testing.T) Options {
	t.Helper()
	listener, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.LocalAddr().(*net.UDPAddr).Port
	_ = listener.Close()
	return Options{Username: "gateway", Password: "test", Domain: "127.0.0.1", BindAddress: "127.0.0.1", Transport: "udp", LocalPort: port, RTPMin: 20000, RTPMax: 20100, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestUnansweredCallRejectsWithoutAnswer(t *testing.T) {
	for _, status := range []int{480, 486} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			ua, err := sipgo.NewUA()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ua.Close() }()
			client, err := sipgo.NewClient(ua)
			if err != nil {
				t.Fatal(err)
			}
			tx := newFakeTX()
			request := testInvite(t)
			dua := &sipgo.DialogUA{Client: client, ContactHDR: sips.ContactHeader{Address: sips.Uri{Scheme: "sip", User: "gateway", Host: "127.0.0.1", Port: 5062}}}
			sd, err := dua.ReadInvite(request, tx)
			if err != nil {
				t.Fatal(err)
			}
			call := newIncoming(&diago.DialogServerSession{DialogServerSession: sd}, tx)
			if err := call.Ring(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := call.Close(ctx, status); err != nil {
				t.Fatal(err)
			}
			tx.mu.Lock()
			defer tx.mu.Unlock()
			if len(tx.responses) != 2 {
				t.Fatalf("responses=%d", len(tx.responses))
			}
			if tx.responses[0].StatusCode != 180 || tx.responses[1].StatusCode != status {
				t.Fatalf("got %d then %d", tx.responses[0].StatusCode, tx.responses[1].StatusCode)
			}
			for _, res := range tx.responses {
				if res.StatusCode == 200 {
					t.Fatal("unanswered call was answered")
				}
			}
			select {
			case <-call.Done():
			default:
				t.Fatal("call still alive")
			}
			if err := call.Answer(ctx); !errors.Is(err, core.ErrNotFound) {
				t.Fatalf("closed call Answer=%v", err)
			}
		})
	}
}

type fakeServerTransaction struct {
	mu          sync.Mutex
	responses   []*sips.Response
	done        chan struct{}
	acks        chan *sips.Request
	once        sync.Once
	onTerminate sips.FnTxTerminate
	onCancel    sips.FnTxCancel
}

func newFakeTX() *fakeServerTransaction {
	return &fakeServerTransaction{done: make(chan struct{}), acks: make(chan *sips.Request, 1)}
}
func (f *fakeServerTransaction) Terminate() {
	f.once.Do(func() {
		close(f.done)
		if f.onTerminate != nil {
			f.onTerminate("", nil)
		}
	})
}
func (f *fakeServerTransaction) OnTerminate(fn sips.FnTxTerminate) bool {
	f.onTerminate = fn
	return true
}
func (f *fakeServerTransaction) Done() <-chan struct{} { return f.done }
func (f *fakeServerTransaction) Err() error            { return nil }
func (f *fakeServerTransaction) Respond(res *sips.Response) error {
	f.mu.Lock()
	f.responses = append(f.responses, res)
	f.mu.Unlock()
	if res.StatusCode >= 300 {
		f.acks <- sips.NewRequest(sips.ACK, sips.Uri{Scheme: "sip", Host: "localhost"})
	}
	return nil
}
func (f *fakeServerTransaction) Acks() <-chan *sips.Request       { return f.acks }
func (f *fakeServerTransaction) OnCancel(fn sips.FnTxCancel) bool { f.onCancel = fn; return true }

func testInvite(t *testing.T) *sips.Request {
	t.Helper()
	raw := "INVITE sip:+123456789@127.0.0.1 SIP/2.0\r\nVia: SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bKtest\r\nFrom: <sip:caller@127.0.0.1>;tag=caller\r\nTo: <sip:+123456789@127.0.0.1>\r\nCall-ID: adapter-test\r\nCSeq: 1 INVITE\r\nContact: <sip:caller@127.0.0.1:5060>\r\nMax-Forwards: 70\r\nContent-Length: 0\r\n\r\n"
	msg, err := sips.ParseMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return msg.(*sips.Request)
}

var _ core.SIP = (*Agent)(nil)
