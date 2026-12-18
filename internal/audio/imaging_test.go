package audio

import (
	"encoding/binary"
	"math"
	"math/cmplx"
	"testing"
)

func TestSIPCaptureImaging(t *testing.T) {
	for _, tc := range []struct {
		name         string
		start, slope float64
	}{{"1900Hz", 1900, 0}, {"300-3300Hz", 300, 3000}} {
		t.Run(tc.name, func(t *testing.T) {
			phase := func(sec float64) float64 { return 2 * math.Pi * sec * (tc.start + 0.5*tc.slope*sec) }
			amp := 32768 * math.Pow(10, -18.0/20)
			r := NewResampler(8000, 48000)
			var src [320]byte
			var dst [1920]byte
			worst := [2]float64{math.Inf(-1), math.Inf(-1)}
			for frame := 0; frame < 50; frame++ {
				for i := range 160 {
					v := int16(math.Round(amp * math.Sin(phase(float64(frame*160+i)/8000))))
					binary.LittleEndian.PutUint16(src[2*i:], uint16(v))
				}
				if r.Convert(dst[:], src[:]) != len(dst) {
					t.Fatal("wrong frame size")
				}
				if frame == 0 {
					continue
				}
				// Project the output onto the delayed ideal tone and both chirping images.
				var bins [3]complex128
				for i := range 960 {
					sec := float64(frame*960+i) / 48000
					p := phase(sec - 31.5/8000)
					carrier := 2 * math.Pi * 8000 * sec
					x := float64(int16(binary.LittleEndian.Uint16(dst[2*i:])))
					w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/960)
					for k, f := range [3]float64{p, carrier - p, carrier + p} {
						bins[k] += cmplx.Rect(x*w, -f)
					}
				}
				base := cmplx.Abs(bins[0])
				if base < 0.95*amp*240 {
					t.Fatalf("weak fundamental at frame %d", frame)
				}
				for k := range worst {
					worst[k] = max(worst[k], 20*math.Log10(cmplx.Abs(bins[k+1])/base))
				}
			}
			t.Logf("worst 8 kHz - f / + f: %.1f / %.1f dBc", worst[0], worst[1])
			if max(worst[0], worst[1]) > -65 {
				t.Error("spectral image too strong")
			}
		})
	}
}
