package audio

import (
	"math"
	"math/bits"
)

// fft is an in-place radix-2 complex FFT of one power-of-two size.
type fft struct {
	n       int
	twiddle []complex128
	reverse []int
}

func newFFT(n int) *fft {
	f := &fft{n: n, twiddle: make([]complex128, n/2), reverse: make([]int, n)}
	for i := range f.twiddle {
		angle := -2 * math.Pi * float64(i) / float64(n)
		f.twiddle[i] = complex(math.Cos(angle), math.Sin(angle))
	}
	shift := bits.UintSize - bits.Len(uint(n-1))
	for i := range f.reverse {
		f.reverse[i] = int(bits.Reverse(uint(i)) >> shift)
	}
	return f
}

// transform runs the forward transform, or the inverse (scaled by 1/n).
func (f *fft) transform(x []complex128, inverse bool) {
	for i, j := range f.reverse {
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= f.n; size <<= 1 {
		half, step := size/2, f.n/size
		for start := 0; start < f.n; start += size {
			for k := range half {
				w := f.twiddle[k*step]
				if inverse {
					w = complex(real(w), -imag(w))
				}
				a, b := x[start+k], w*x[start+k+half]
				x[start+k], x[start+k+half] = a+b, a-b
			}
		}
	}
	if inverse {
		scale := complex(1/float64(f.n), 0)
		for i := range x {
			x[i] *= scale
		}
	}
}
