// Package audio holds the sample formats, conversions, resampling, voice
// activity detection and container codecs that Crude's voice features share.
// It has no product rules: callers choose services, devices and lifetimes.
//
// Crude moves sound as 16-bit signed little-endian mono PCM. Rate is the
// sample rate in hertz. Between a shell and its core the rate is always
// LinkRate, so neither side guesses the other's format.
package audio
