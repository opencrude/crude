package audio

import "math"

// Resampler converts a stream of 16-bit samples between two rates with a
// Kaiser-windowed sinc filter, the band-limited interpolation that Smith's
// "Digital Audio Resampling" describes and libsamplerate and soxr use. The
// filter is read from a finely sampled table with linear interpolation, so
// any rational or irrational ratio costs the same. A Resampler keeps its
// filter history between calls; it is not safe for concurrent use.
type Resampler struct {
	from, to int
	step     float64 // input samples per output sample
	scale    float64 // filter scale: below one when the rate goes down
	reach    int     // input samples on each side of the filter centre
	pending  []float64
	position float64 // next output time, in input samples from pending[0]
	flushed  bool
}

const (
	sincZeros      = 16  // zero crossings on each side of the filter centre
	sincResolution = 256 // table entries per zero crossing
	kaiserBeta     = 8.6 // about 80 dB stopband attenuation
	passband       = 0.95
)

var sincTable = buildSincTable()

func buildSincTable() []float64 {
	n := sincZeros*sincResolution + 2
	table := make([]float64, n)
	denominator := besselI0(kaiserBeta)
	for i := range table {
		x := float64(i) / sincResolution
		if x > sincZeros {
			continue
		}
		ratio := x / sincZeros
		window := besselI0(kaiserBeta*math.Sqrt(1-ratio*ratio)) / denominator
		table[i] = sinc(x) * window
	}
	return table
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

// besselI0 is the zeroth-order modified Bessel function of the first kind,
// by its power series, which converges quickly for the window's arguments.
func besselI0(x float64) float64 {
	sum, term := 1.0, 1.0
	half := x / 2
	for k := 1; k < 64; k++ {
		term *= half / float64(k)
		sum += term * term
		if term*term < sum*1e-16 {
			break
		}
	}
	return sum
}

// NewResampler converts from one positive rate to another. Equal rates
// return a Resampler that copies its input.
func NewResampler(from, to int) *Resampler {
	r := &Resampler{from: from, to: to}
	if from <= 0 || to <= 0 {
		r.from, r.to = 1, 1
	}
	r.step = float64(r.from) / float64(r.to)
	r.scale = min(1, float64(r.to)/float64(r.from)) * passband
	r.reach = int(math.Ceil(sincZeros/r.scale)) + 1
	// Prime the history so the first output sample is centred on the first
	// input sample instead of waiting for reach samples of past input.
	r.pending = make([]float64, r.reach)
	r.position = float64(r.reach)
	return r
}

// Process converts the next block of input and returns the output that the
// input so far determines. The filter holds back about reach input samples
// until later input or Flush arrives.
func (r *Resampler) Process(in []int16) []int16 {
	if r.from == r.to {
		return append([]int16(nil), in...)
	}
	for _, s := range in {
		r.pending = append(r.pending, float64(s))
	}
	return r.drain()
}

// Flush returns the output that the held-back input determines, as if the
// stream ended with silence. The Resampler then starts a new stream.
func (r *Resampler) Flush() []int16 {
	if r.from == r.to {
		return nil
	}
	r.pending = append(r.pending, make([]float64, r.reach)...)
	out := r.drain()
	*r = *NewResampler(r.from, r.to)
	return out
}

func (r *Resampler) drain() []int16 {
	var out []int16
	limit := float64(len(r.pending) - r.reach)
	for r.position < limit {
		out = append(out, clamp16(r.sample(r.position)))
		r.position += r.step
	}
	// Drop input that no later output sample can reach.
	keep := int(r.position) - r.reach
	if keep > 0 {
		r.pending = append(r.pending[:0], r.pending[keep:]...)
		r.position -= float64(keep)
	}
	return out
}

func (r *Resampler) sample(t float64) float64 {
	centre := int(t)
	frac := t - float64(centre)
	var sum float64
	for k := centre - r.reach + 1; k <= centre+r.reach; k++ {
		if k < 0 || k >= len(r.pending) {
			continue
		}
		distance := math.Abs(float64(k)-float64(centre)-frac) * r.scale
		if distance >= sincZeros {
			continue
		}
		index := distance * sincResolution
		i := int(index)
		weight := sincTable[i] + (sincTable[i+1]-sincTable[i])*(index-float64(i))
		sum += r.pending[k] * weight
	}
	return sum * r.scale
}

// Resample converts a whole clip at once.
func Resample(in []int16, from, to int) []int16 {
	if from == to {
		return append([]int16(nil), in...)
	}
	r := NewResampler(from, to)
	return append(r.Process(in), r.Flush()...)
}
