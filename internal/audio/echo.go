package audio

import (
	"math"
	"time"
)

// EchoCanceller removes the sound of the speakers from the microphone, so a
// person can talk over speech that plays on speakers (full duplex) without
// the speech model hearing itself.
//
// It is a partitioned-block frequency-domain adaptive filter (the multidelay
// filter of Soo and Pang, as in Speex): the echo path is modelled as a
// filter of Tail length split into blocks, adapted per frequency bin with a
// normalized step. A second, foreground filter keeps the output stable while the person
// talks (the two-path method). A light residual suppressor removes what the filter has not yet learned.
type EchoCanceller struct {
	block      int
	partitions int
	fft        *fft
	// weights[p][k] is partition p of the echo path at bin k.
	weights [][]complex128
	// spectra[p] is the far-end spectrum of p blocks ago.
	spectra   [][]complex128
	power     []float64 // smoothed far-end power per bin
	farPrev   []float64 // the far-end block before the current one
	near, far []float64 // samples waiting for a full block
	out       []int16
	// foreground is the filter that makes the output; weights (the
	// background) adapt and replace it when they do clearly better.
	foreground [][]complex128
	fgLevel    float64
	bgLevel    float64
	better     int // blocks in a row the background did clearly better
	constrain  int // the partition whose gradient is constrained next
	scratch    []complex128
	echo       []complex128
}

// NewEchoCanceller returns a canceller for audio at rate with an echo path of
// up to tail (speaker latency plus the room's reverberation).
func NewEchoCanceller(rate int, tail time.Duration) *EchoCanceller {
	block := 256
	if rate <= 16000 {
		block = 128
	}
	partitions := max(1, (SamplesIn(tail, rate)+block-1)/block)
	n := 2 * block
	e := &EchoCanceller{block: block, partitions: partitions, fft: newFFT(n),
		power: make([]float64, n), farPrev: make([]float64, block), scratch: make([]complex128, n), echo: make([]complex128, n)}
	e.weights = make([][]complex128, partitions)
	e.spectra = make([][]complex128, partitions)
	e.foreground = make([][]complex128, partitions)
	for p := range partitions {
		e.weights[p] = make([]complex128, n)
		e.foreground[p] = make([]complex128, n)
		e.spectra[p] = make([]complex128, n)
	}
	return e
}

// Latency is how long Process holds samples before it returns them: it
// works on whole blocks.
func (e *EchoCanceller) Latency(rate int) time.Duration {
	return time.Duration(e.block) * time.Second / time.Duration(rate)
}

// Process takes microphone samples and the speaker samples that played at
// the same time (equal lengths; silence when nothing played) and returns
// the microphone without the echo. It returns the samples of every block it
// completed, in order, so the output count follows the input count.
func (e *EchoCanceller) Process(near, far []int16) []int16 {
	for i := range near {
		e.near = append(e.near, float64(near[i]))
		f := 0.0
		if i < len(far) {
			f = float64(far[i])
		}
		e.far = append(e.far, f)
	}
	e.out = e.out[:0]
	for len(e.near) >= e.block {
		e.step(e.near[:e.block], e.far[:e.block])
		e.near = append(e.near[:0], e.near[e.block:]...)
		e.far = append(e.far[:0], e.far[e.block:]...)
	}
	return e.out
}

func (e *EchoCanceller) step(near, far []float64) {
	n, b := 2*e.block, e.block
	// Newest far-end spectrum from the previous and the current block.
	last := e.spectra[e.partitions-1]
	copy(e.spectra[1:], e.spectra[:e.partitions-1])
	e.spectra[0] = last
	x := e.spectra[0]
	for i := range b {
		x[i] = complex(e.farPrev[i], 0)
		x[b+i] = complex(far[i], 0)
	}
	copy(e.farPrev, far)
	e.fft.transform(x, false)
	fg, fgEcho := e.residual(e.foreground, near)
	bg, _ := e.residual(e.weights, near)
	fgEnergy, bgEnergy := energyOf(fg), energyOf(bg)
	// The background filter adapts on every block. While its residual is
	// clearly lower it replaces the foreground, which makes the output; while
	// the person talks it may drift, so it falls back to the foreground when
	// its residual grows clearly higher.
	e.fgLevel = 0.7*e.fgLevel + 0.3*fgEnergy
	e.bgLevel = 0.7*e.bgLevel + 0.3*bgEnergy
	switch {
	case e.bgLevel < 0.5*e.fgLevel:
		e.better++
		if e.better >= 3 {
			copyFilter(e.foreground, e.weights)
			e.fgLevel, e.better = e.bgLevel, 0
			fg, fgEcho = e.residual(e.foreground, near)
		}
	case e.bgLevel > 8*e.fgLevel:
		copyFilter(e.weights, e.foreground)
		e.bgLevel, e.better = e.fgLevel, 0
	default:
		e.better = 0
	}
	var farEnergy float64
	for k := range n {
		p := real(x[k])*real(x[k]) + imag(x[k])*imag(x[k])
		e.power[k] = 0.9*e.power[k] + 0.1*p
		farEnergy += p
	}
	if farEnergy > float64(n)*float64(b)*1e4 { // the speakers play audibly
		for i := range b {
			e.scratch[i] = 0
			e.scratch[b+i] = complex(bg[i], 0)
		}
		e.fft.transform(e.scratch, false)
		regular := 1e3 * float64(n)
		for p := range e.partitions {
			for k := range n {
				e.weights[p][k] += complex(0.5, 0) * e.scratch[k] * complex(real(e.spectra[p][k]), -imag(e.spectra[p][k])) / complex(float64(e.partitions)*e.power[k]+regular, 0)
			}
		}
		// Constrain one partition per block to a causal filter of one block.
		w := e.weights[e.constrain]
		copy(e.scratch, w)
		e.fft.transform(e.scratch, true)
		for i := b; i < n; i++ {
			e.scratch[i] = 0
		}
		e.fft.transform(e.scratch, false)
		copy(w, e.scratch)
		e.constrain = (e.constrain + 1) % e.partitions
	}
	// Residual suppression: a residual small against the echo the filter
	// explains is mostly echo it has not learned, so it is turned down. A
	// residual near or above the echo is the person, kept whole.
	gain := 1.0
	if echo := energyOf(fgEcho); echo > 0 && fgEnergy < 0.25*echo {
		gain = math.Max(0.3, 4*fgEnergy/echo)
	}
	for i := range b {
		e.out = append(e.out, clamp16(fg[i]*gain))
	}
}

// residual filters the far-end history with weights and returns near minus
// the echo estimate, and the estimate.
func (e *EchoCanceller) residual(weights [][]complex128, near []float64) (residual, echo []float64) {
	n, b := 2*e.block, e.block
	for k := range n {
		var y complex128
		for p := range e.partitions {
			y += weights[p][k] * e.spectra[p][k]
		}
		e.echo[k] = y
	}
	e.fft.transform(e.echo, true)
	residual, echo = make([]float64, b), make([]float64, b)
	for i := range b {
		echo[i] = real(e.echo[b+i])
		residual[i] = near[i] - echo[i]
	}
	return residual, echo
}

func energyOf(x []float64) float64 {
	var sum float64
	for _, v := range x {
		sum += v * v
	}
	return sum
}

func copyFilter(dst, src [][]complex128) {
	for p := range src {
		copy(dst[p], src[p])
	}
}
