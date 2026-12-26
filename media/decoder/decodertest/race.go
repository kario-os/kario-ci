//go:build race

package decodertest

// race: the launcher is the test binary, here built with the race
// detector, whose shadow memory alone is past the decoders' memory bound
// (decoder.Memory, RLIMIT_DATA): it could not go on to run the decoder.
const race = true
