package audio

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// speechLike is noise shaped into syllables, so it has gaps and changing
// spectra like speech.
func speechLike(r *rand.Rand, n, rate int, level float64) []float64 {
	out := make([]float64, n)
	var lp float64
	for i := range out {
		envelope := math.Max(0, math.Sin(2*math.Pi*3.3*float64(i)/float64(rate)))
		lp = 0.7*lp + 0.3*r.NormFloat64()
		out[i] = level * envelope * lp
	}
	return out
}

func energy(x []float64) float64 {
	var e float64
	for _, v := range x {
		e += v * v
	}
	return e
}

func TestEchoCancellerRemovesEcho(t *testing.T) {
	const rate = LinkRate
	r := rand.New(rand.NewPCG(1, 2))
	n := 8 * rate
	far := speechLike(r, n, rate, 6000)
	// Room: 40 ms delay, then a decaying random tail of 60 ms.
	delay := SamplesIn(40*time.Millisecond, rate)
	path := make([]float64, SamplesIn(60*time.Millisecond, rate))
	for i := range path {
		path[i] = 0.6 * r.NormFloat64() * math.Exp(-float64(i)/float64(len(path)/5))
	}
	echo := make([]float64, n)
	for i := range echo {
		for j, h := range path {
			if k := i - delay - j; k >= 0 {
				echo[i] += h * far[k]
			}
		}
	}
	e := NewEchoCanceller(rate, 200*time.Millisecond)
	nearIn, farIn := make([]int16, n), make([]int16, n)
	for i := range n {
		nearIn[i], farIn[i] = clamp16(echo[i]), clamp16(far[i])
	}
	var out []int16
	for i := 0; i < n; i += FrameSamples {
		out = append(out, e.Process(nearIn[i:i+FrameSamples], farIn[i:i+FrameSamples])...)
	}
	// Compare the last two seconds, after convergence (out lags one block).
	lag := 0
	tail := 2 * rate
	residual := make([]float64, tail)
	original := make([]float64, tail)
	for i := range tail {
		residual[i] = float64(out[len(out)-tail+i])
		original[i] = echo[len(out)-tail+i-lag]
	}
	erle := 10 * math.Log10(energy(original)/energy(residual))
	if erle < 20 {
		t.Fatalf("echo return loss enhancement = %.1f dB, want at least 20", erle)
	}
}

func TestEchoCancellerKeepsTheNearTalker(t *testing.T) {
	const rate = LinkRate
	r := rand.New(rand.NewPCG(3, 4))
	n := 4 * rate
	near := speechLike(r, n, rate, 5000)
	e := NewEchoCanceller(rate, 200*time.Millisecond)
	in, silence := make([]int16, n), make([]int16, n)
	for i := range n {
		in[i] = clamp16(near[i])
	}
	var out []int16
	for i := 0; i < n; i += FrameSamples {
		out = append(out, e.Process(in[i:i+FrameSamples], silence[i:i+FrameSamples])...)
	}
	lag := 0
	var diff, total float64
	for i := lag; i < len(out); i++ {
		d := float64(out[i]) - near[i-lag]
		diff += d * d
		total += near[i-lag] * near[i-lag]
	}
	if diff > 0.01*total {
		t.Fatalf("near speech changed by %.1f%% with nothing playing", 100*diff/total)
	}
}

func TestEchoCancellerDoubleTalk(t *testing.T) {
	const rate = LinkRate
	r := rand.New(rand.NewPCG(5, 6))
	n := 10 * rate
	far := speechLike(r, n, rate, 6000)
	near := make([]float64, n)
	talk := 6 * rate // the person starts talking after six seconds
	copy(near[talk:], speechLike(r, n-talk, rate, 4000))
	delay := SamplesIn(30*time.Millisecond, rate)
	mic, farIn := make([]int16, n), make([]int16, n)
	echo := make([]float64, n)
	for i := range n {
		if i >= delay {
			echo[i] = 0.5*far[i-delay] + 0.2*far[max(0, i-delay-37)]
		}
		mic[i], farIn[i] = clamp16(echo[i]+near[i]), clamp16(far[i])
	}
	e := NewEchoCanceller(rate, 200*time.Millisecond)
	var out []int16
	for i := 0; i < n; i += FrameSamples {
		out = append(out, e.Process(mic[i:i+FrameSamples], farIn[i:i+FrameSamples])...)
	}
	// During double talk the output must stay close to the person.
	var diff, total, echoLeft float64
	for i := talk + rate; i < len(out); i++ {
		d := float64(out[i]) - near[i]
		diff += d * d
		total += near[i] * near[i]
		echoLeft += echo[i] * echo[i]
	}
	if diff > 0.25*total {
		t.Fatalf("double talk: output differs from the person by %.0f%% of their energy", 100*diff/total)
	}
	if diff > 0.1*echoLeft {
		t.Fatalf("double talk: residual is %.1f dB below the echo, want at least 10", 10*math.Log10(echoLeft/diff))
	}
}
