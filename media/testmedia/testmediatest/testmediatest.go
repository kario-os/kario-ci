// Package testmediatest makes the media tests' clips (package testmedia)
// for a Go test.
package testmediatest

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/kario-os/kario/media/testmedia"
)

// For makes the clips for test t in its temporary directory with the
// computer's ffmpeg (t skips without one) and returns where.
func For(t testing.TB) (string, []testmedia.Clip) {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg here to make the test's clips")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	clips, skipped, err := testmedia.Make(ctx, ff, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range skipped {
		t.Log(s)
	}
	return dir, clips
}
