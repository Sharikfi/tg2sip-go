package sip

import (
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

type rtpSink struct{ packets []*rtp.Packet }

func (s *rtpSink) WriteRTP(p *rtp.Packet) error { s.packets = append(s.packets, p.Clone()); return nil }

func TestAudioWriterUsesGatewayClock(t *testing.T) {
	codec := media.CodecAudioAlaw
	sink := &rtpSink{}
	packetWriter := media.NewRTPPacketWriter(sink, codec)
	// A stopped packet ticker makes accidental use of Write block deterministically.
	packetWriter.ClockDisable()
	med := &diago.DialogMedia{}
	med.InitMediaSession(&media.MediaSession{Codecs: []media.Codec{codec}}, nil, packetWriter)
	call := &Call{med: med, done: make(chan struct{}), answered: true}
	writer, err := newPCMWriter(&unpacedRTPWriter{call: call, first: true}, codec, call.done)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := writer.Write(make([]byte, codec.Samples16()*3)); finished <- err }()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("PCM writer waited for a second media clock")
	}
	if len(sink.packets) != 3 {
		t.Fatalf("packets=%d", len(sink.packets))
	}
	for i, p := range sink.packets {
		if p.Marker != (i == 0) {
			t.Fatalf("packet %d marker=%v", i, p.Marker)
		}
		if p.PayloadType != codec.PayloadType {
			t.Fatalf("packet %d payload=%d", i, p.PayloadType)
		}
		if i > 0 && p.Timestamp-sink.packets[i-1].Timestamp != codec.SampleTimestamp() {
			t.Fatal("wrong RTP clock increment")
		}
	}
}
