package mtp

import (
	"slices"
	"testing"
)

// The files of the formats phones play are audio and video to a computer,
// not plain files (11-platform-architecture.md §18.1; before 2026-12-19
// Matroska, 3GP, MPEG-TS, AMR and AC-3 were undefined).
func TestPhoneFormats(t *testing.T) {
	for name, want := range map[string]uint16{
		"a.mkv": FormatUndefinedVideo, "a.mov": FormatUndefinedVideo, "a.mts": FormatUndefinedVideo, "a.m2ts": FormatUndefinedVideo,
		"a.m4v": FormatMP4, "a.3gp": Format3GP, "a.3g2": Format3GP, "Note.3GA": Format3GP,
		"a.amr": FormatUndefinedAudio, "a.awb": FormatUndefinedAudio, "a.ac3": FormatUndefinedAudio, "a.eac3": FormatUndefinedAudio,
		"a.m4b": FormatAAC, "a.webm": FormatUndefinedVideo, "a.mp4": FormatMP4,
	} {
		if got := formatOf(name); got != want {
			t.Errorf("%s: format %#x, want %#x", name, got, want)
		}
		if !slices.Contains(playbackFormats, want) {
			t.Errorf("DeviceInfo does not list %#x (%s)", want, name)
		}
	}
}
