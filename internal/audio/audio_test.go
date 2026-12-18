package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestUpsampleTone(t *testing.T) {
	src, dst := make([]byte, 320), make([]byte, 1920)
	tone := func(i float64) float64 { return 12000 * math.Sin(2*math.Pi*1700*i/8000) }
	for i := range 160 {
		binary.LittleEndian.PutUint16(src[2*i:], uint16(int16(tone(float64(i)))))
	}
	NewResampler(8000, 48000).Convert(dst, src)
	var power, noise float64
	for i := 64 * 6; i < 960; i++ {
		want := tone(float64(i)/6 - 31.5)
		delta := float64(int16(binary.LittleEndian.Uint16(dst[2*i:]))) - want
		power += want * want
		noise += delta * delta
	}
	snr := 10 * math.Log10(power/noise)
	t.Logf("1700 Hz SNR: %.1f dB", snr)
	if snr < 60 {
		t.Fatal("distorted upsampled tone")
	}
}

func TestCaptureJitter(t *testing.T) {
	r := NewRing(6)
	frame := []byte{9}
	_, _ = r.Write([]byte{1, 2})
	r.ReadFrame(frame)
	if frame[0] != 0 {
		t.Fatal("started without reserve")
	}
	_, _ = r.Write([]byte{3, 4})
	for i := 1; i <= 6; i++ {
		if i == 4 {
			_, _ = r.Write([]byte{5, 6})
		}
		r.ReadFrame(frame)
		if int(frame[0]) != i {
			t.Fatal("gap or reorder", i)
		}
	}
	r.ReadFrame(frame)
	if gaps, drops := r.Stats(); gaps != 1 || drops != 0 || frame[0] != 0 {
		t.Fatal(gaps, drops)
	}
}

func TestRingDropsOldestAndPads(t *testing.T) {
	r := NewRing(8)
	if n, err := r.Write([]byte{1, 2, 3, 4, 5, 6}); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	p := make([]byte, 4)
	if n, err := r.Read(p); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	if n, err := r.Write([]byte{7, 8, 9, 10, 11, 12, 13, 14}); err != nil || n != 8 {
		t.Fatal(n, err)
	}
	p = make([]byte, 10)
	n, _ := r.Read(p)
	if n != 8 || p[0] != 7 || p[7] != 14 || p[8] != 0 || p[9] != 0 {
		t.Fatal(n, p)
	}
}
func TestResamplerFrameLengths(t *testing.T) {
	for _, rates := range [][2]int{{8000, 48000}, {48000, 8000}, {48000, 48000}} {
		r := NewResampler(rates[0], rates[1])
		src := make([]byte, rates[0]/100*2)
		dst := make([]byte, rates[1]/100*2)
		for range 100 {
			if n := r.Convert(dst, src); n != len(dst) {
				t.Fatalf("%v: %d != %d", rates, n, len(dst))
			}
		}
	}
}
func TestDownsampleRejectsAliasing(t *testing.T) {
	r := NewResampler(48000, 8000)
	src := make([]byte, 960)
	dst := make([]byte, 160)
	energy := 0.0
	for f := 0; f < 50; f++ {
		for i := 0; i < 480; i++ {
			v := int16(20000 * math.Sin(2*math.Pi*10000*float64(f*480+i)/48000))
			binary.LittleEndian.PutUint16(src[i*2:], uint16(v))
		}
		r.Convert(dst, src)
		if f > 2 {
			for i := 0; i < len(dst); i += 2 {
				v := float64(int16(binary.LittleEndian.Uint16(dst[i:])))
				energy += v * v
			}
		}
	}
	if math.Sqrt(energy/(47*80)) > 100 {
		t.Fatal("insufficient anti-alias filtering")
	}
}
func BenchmarkRing(b *testing.B) {
	r := NewRing(5760)
	p := make([]byte, 960)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := r.Write(p); err != nil {
			b.Fatal(err)
		}
		if _, err := r.Read(p); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkResample48to8(b *testing.B) {
	r := NewResampler(48000, 8000)
	src := make([]byte, 960)
	dst := make([]byte, 160)
	b.ReportAllocs()
	for b.Loop() {
		r.Convert(dst, src)
	}
}
