package audio

import "github.com/GetStream/goaec3"

// AEC3 works in 64-sample blocks and holds two blocks of capture audio.
// Its single-band API consumes 160 samples per call. Three calls cover a
// link frame exactly, even when the device callbacks are a different size.
const (
	echoFrame = 160
	// Give even a direct loopback two blocks of delay for alignment.
	echoHeadroom = 128
	// EchoDelay is the number of capture samples held inside the filter.
	EchoDelay  = 128 + echoHeadroom
	echoStride = 4
)

// EchoCanceller tracks the delay between the speakers and microphone and
// suppresses residual echo even before the adaptive filter has converged.
type EchoCanceller struct {
	filter    *goaec3.EchoCanceller
	near, far [echoFrame]float32
	used      int
	out       []int16
	capture   [(EchoDelay + echoFrame) / echoStride]float32
	render    [(LinkRate/2 + EchoDelay + echoFrame) / echoStride]float32
}

// NewEchoCanceller prepares one mono pair at LinkRate.
func NewEchoCanceller() *EchoCanceller {
	// Use the single-band kernel on the original samples. Both streams
	// advance together at 24 kHz, 1.5 times its nominal 16 kHz clock.
	// Avoid a lossy trip through a lower sample rate or a filter bank.
	// Eight delay filters of 1536 samples cover about half a second.
	cfg := goaec3.DefaultConfig()
	cfg.Delay.NumFilters = 8
	cfg.Delay.FixedCaptureDelaySamples = echoHeadroom
	// Until the delay locks, consider up to 100 older blocks (267 ms)
	// when estimating residual echo. The default one block misses the
	// first syllables when the speaker or capture device buffers audio.
	cfg.EchoModel.RenderPostWindowSize = 100
	filter, err := goaec3.New(cfg, 16000, 1, 1)
	if err != nil {
		panic(err) // fixed configuration, no device or caller inputs
	}
	return &EchoCanceller{filter: filter}
}

// Process pairs microphone and speaker samples in playback order. Missing
// speaker samples mean silence. The result is valid until the next call.
func (e *EchoCanceller) Process(near, far []int16) []int16 {
	e.out = e.out[:0]
	for i, sample := range near {
		e.near[e.used] = float32(sample) / 32768
		e.far[e.used] = 0
		if i < len(far) {
			e.far[e.used] = float32(far[i]) / 32768
		}
		e.used++
		if e.used != echoFrame {
			continue
		}
		e.used = 0
		const n = echoFrame / echoStride
		copy(e.render[:], e.render[n:])
		decimate(e.render[len(e.render)-n:], &e.far)
		copy(e.capture[:], e.capture[n:])
		decimate(e.capture[len(e.capture)-n:], &e.near)
		// Never forward unfiltered audio on a frame error, or AEC3's
		// comfort noise when the microphone is disconnected.
		if e.filter.AnalyzeRender([][]float32{e.far[:]}) != nil ||
			e.filter.ProcessCapture([][]float32{e.near[:]}) != nil ||
			e.playbackCopy() {
			clear(e.near[:])
		}
		for _, v := range e.near {
			e.out = append(e.out, clamp16(float64(v)*32768))
		}
	}
	return e.out
}

// A short cue or first syllable can return later than the initial echo
// window. Look for an almost exact loopback in the original capture, or
// a strong match in what remains after cancellation. A loud echo in a
// mixture is not by itself a reason to drop the person's voice.
func (e *EchoCanceller) playbackCopy() bool {
	mic := e.capture[:echoFrame/echoStride] // aligned to AEC3 output
	var residual [echoFrame / echoStride]float32
	decimate(residual[:], &e.near)
	var micPower, residualPower float32
	for i, v := range mic {
		micPower += v * v
		residualPower += residual[i] * residual[i]
	}
	if micPower == 0 {
		return true // no microphone signal, not even room noise
	}
	// Skip the search for inaudible residuals (below -60 dBFS).
	var fullPower float32
	for _, v := range e.near {
		fullPower += v * v
	}
	if fullPower < 1e-6*echoFrame {
		return false
	}
	// Squared normalized correlation also detects an inverted signal.
	for i := len(e.render) - len(e.capture); i >= 0; i-- {
		var raw, clean, power float32
		for j, v := range e.render[i : i+len(mic)] {
			raw += v * mic[j]
			clean += v * residual[j]
			power += v * v
		}
		if raw*raw > .99*.99*power*micPower || clean*clean > .9*.9*power*residualPower {
			return true
		}
	}
	return false
}

// Four-sample sums keep the half-second correlation search small.
func decimate(dst []float32, src *[echoFrame]float32) {
	for i := range dst {
		j := i * echoStride
		dst[i] = src[j] + src[j+1] + src[j+2] + src[j+3]
	}
}
