package sip

import (
	"io"

	"github.com/emiago/diago/audio"
	"github.com/emiago/diago/media"
)

type pcmReader struct {
	source     io.Reader
	decoder    audio.PCMDecoder
	encoded    []byte
	decoded    []byte
	pending    []byte
	pendingErr error
}

func newPCMReader(source io.Reader, codec media.Codec) (*pcmReader, error) {
	r := &pcmReader{source: source, encoded: make([]byte, media.RTPBufSize), decoded: make([]byte, max(media.RTPBufSize*2, int(codec.SampleRate)*2*120/1000))}
	if err := r.decoder.Init(codec); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *pcmReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.pendingErr != nil {
		err := r.pendingErr
		r.pendingErr = nil
		return 0, err
	}
	n, err := r.source.Read(r.encoded)
	if n == 0 {
		return 0, err
	}
	count, decodeErr := r.decoder.DecoderTo(r.decoded, r.encoded[:n])
	if decodeErr != nil {
		return 0, decodeErr
	}
	r.pendingErr = err
	n = copy(p, r.decoded[:count])
	r.pending = r.decoded[n:count]
	return n, nil
}

type unpacedRTPWriter struct {
	call  *Call
	first bool
}

func (w *unpacedRTPWriter) Write(payload []byte) (int, error) {
	w.call.mu.Lock()
	defer w.call.mu.Unlock()
	select {
	case <-w.call.done:
		return 0, io.ErrClosedPipe
	default:
	}
	if w.call.closed || w.call.med == nil {
		return 0, io.ErrClosedPipe
	}
	codec := media.CodecAudioFromSession(w.call.med.MediaSession())
	n, err := w.call.med.RTPPacketWriter.WriteSamples(payload, codec.SampleTimestamp(), w.first, codec.PayloadType)
	if err == nil {
		w.first = false
	}
	return n, err
}

type pcmWriter struct {
	target  io.Writer
	encoder audio.PCMEncoder
	pcm     []byte
	encoded []byte
	used    int
	done    <-chan struct{}
}

func newPCMWriter(target io.Writer, codec media.Codec, done <-chan struct{}) (*pcmWriter, error) {
	w := &pcmWriter{target: target, pcm: make([]byte, codec.Samples16()), encoded: make([]byte, media.RTPBufSize), done: done}
	if err := w.encoder.Init(codec); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *pcmWriter) Write(p []byte) (int, error) {
	consumed := 0
	for len(p) > 0 {
		select {
		case <-w.done:
			return consumed, io.ErrClosedPipe
		default:
		}
		n := copy(w.pcm[w.used:], p)
		w.used += n
		consumed += n
		p = p[n:]
		if w.used < len(w.pcm) {
			continue
		}
		encoded, err := w.encoder.EncoderTo(w.encoded, w.pcm)
		if err != nil {
			return consumed, err
		}
		n, err = w.target.Write(w.encoded[:encoded])
		if err != nil {
			return consumed, err
		}
		if n != encoded {
			return consumed, io.ErrShortWrite
		}
		w.used = 0
	}
	return consumed, nil
}
