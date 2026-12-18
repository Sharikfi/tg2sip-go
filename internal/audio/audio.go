package audio

import (
	"encoding/binary"
	"math"
	"sync"
)

type Ring struct {
	mu                 sync.Mutex
	buf                []byte
	head, size         int
	primed             bool
	underruns, dropped int
}

func NewRing(capacity int) *Ring { return &Ring{buf: make([]byte, capacity)} }
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	r.dropped += max(0, r.size+n-len(r.buf))
	if len(p) >= len(r.buf) {
		p = p[len(p)-len(r.buf):]
		r.head = 0
		r.size = 0
	}
	if overflow := r.size + len(p) - len(r.buf); overflow > 0 {
		r.head = (r.head + overflow) % len(r.buf)
		r.size -= overflow
	}
	end := (r.head + r.size) % len(r.buf)
	k := copy(r.buf[end:], p)
	copy(r.buf, p[k:])
	r.size += len(p)
	return n, nil
}
func (r *Ring) Stats() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.underruns, r.dropped
}

func (r *Ring) ReadFrame(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.primed && r.size < len(p) {
		r.underruns++
		r.primed = false
	}
	if !r.primed && r.size < min(len(r.buf), 4*len(p)) {
		clear(p)
		return
	}
	r.primed = true
	r.read(p)
}

func (r *Ring) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.read(p)
}
func (r *Ring) read(p []byte) (int, error) {
	n := min(len(p), r.size)
	k := copy(p[:n], r.buf[r.head:])
	copy(p[k:n], r.buf[:n-k])
	r.head = (r.head + n) % len(r.buf)
	r.size -= n
	clear(p[n:])
	return n, nil
}

// A causal windowed-sinc filter suppresses aliasing when converting 48 kHz to 8 kHz.
type Resampler struct {
	from, to int
	history  [64]float64
	pos      int
	phase    int
	kernels  [][]float64
}

func NewResampler(from, to int) *Resampler {
	r := &Resampler{from: from, to: to}
	phases := to / gcd(from, to)
	r.kernels = make([][]float64, phases)
	cutoff := 0.47 * math.Min(1, float64(to)/float64(from))
	for phase := 0; phase < phases; phase++ {
		k := make([]float64, 64)
		sum := 0.0
		for j := range k {
			x := float64(j) - 31.5 + float64(phase)/float64(phases)
			v := 2 * cutoff
			if x != 0 {
				v = math.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
			}
			v *= 0.5 - 0.5*math.Cos(2*math.Pi*float64(j)/63)
			k[j] = v
			sum += v
		}
		for j := range k {
			k[j] /= sum
		}
		r.kernels[phase] = k
	}
	return r
}
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
func (r *Resampler) Convert(dst, src []byte) int {
	if r.from == r.to {
		return copy(dst, src)
	}
	n := 0
	for i := 0; i+1 < len(src); i += 2 {
		r.history[r.pos] = float64(int16(binary.LittleEndian.Uint16(src[i:]))) // #nosec G115 -- PCM16 stores signed samples as two's-complement bits.
		r.pos = (r.pos + 1) % 64
		r.phase += r.to
		for r.phase >= r.from {
			r.phase -= r.from
			idx := len(r.kernels) - 1 - r.phase/gcd(r.from, r.to)
			sum := 0.0
			for j, k := range r.kernels[idx] {
				sum += r.history[(r.pos-1-j+64)%64] * k
			}
			if n+2 <= len(dst) {
				v := int16(math.Max(-32768, math.Min(32767, math.Round(sum))))
				binary.LittleEndian.PutUint16(dst[n:], uint16(v)) // #nosec G115 -- Preserve the signed PCM16 sample's two's-complement encoding.
				n += 2
			}
		}
	}
	return n
}
