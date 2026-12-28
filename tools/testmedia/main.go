// Command testmedia makes the media cases' clips (media/testmedia) with
// the computer's ffmpeg, into a directory or as the tar that is the QEMU
// selftest's disk of them (make testmedia, yocto/qemu-selftest.sh). With
// no ffmpeg it says so, makes nothing and removes the tar: the cases
// then skip.
//
//	testmedia [-dir DIR] [-tar FILE]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kario-os/kario/media/testmedia"
)

func main() {
	dir := flag.String("dir", "", "where the clips go (default: a temporary directory, gone after -tar)")
	tarPath := flag.String("tar", "", "the tar of the clips to write")
	flag.Parse()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testmedia: no ffmpeg here, so no clips: the media cases skip")
		if *tarPath != "" {
			os.Remove(*tarPath)
		}
		return
	}
	d := *dir
	if d == "" {
		if d, err = os.MkdirTemp("", "testmedia"); err != nil {
			fail(err)
		}
		defer os.RemoveAll(d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	clips, skipped, err := testmedia.Make(ctx, ff, d)
	if err != nil {
		fail(err)
	}
	for _, s := range skipped {
		fmt.Fprintln(os.Stderr, "testmedia:", s)
	}
	if *tarPath != "" {
		tmp := *tarPath + ".tmp"
		if err := os.MkdirAll(filepath.Dir(tmp), 0o755); err != nil {
			fail(err)
		}
		f, err := os.Create(tmp)
		if err != nil {
			fail(err)
		}
		err = testmedia.WriteTar(f, d, clips)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp, *tarPath)
		}
		if err != nil {
			os.Remove(tmp)
			fail(err)
		}
	}
	fmt.Printf("testmedia: %d of %d clips\n", len(clips), len(testmedia.Clips()))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "testmedia:", err)
	os.Exit(1)
}
