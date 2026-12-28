package avb

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// The stored minimum is one line in the state area (the state partition,
// beside the slots' descriptors): rollback_index=<n>. A phone that never
// recorded one has no file, and the minimum is 0.
var rollbackLine = regexp.MustCompile(`^rollback_index=([0-9]{1,20})\n$`)

// ReadRollback is the stored minimum rollback index in the file. A file
// that is there but not one such line is an error, never 0: the caller
// refuses the slot rather than take a minimum it cannot read.
func ReadRollback(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	m := rollbackLine.FindSubmatch(b)
	if m == nil {
		return 0, fmt.Errorf("%s: not one line rollback_index=<n>", path)
	}
	n, err := strconv.ParseUint(string(m[1]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %v", path, err)
	}
	return n, nil
}

// WriteRollback stores n as the minimum, whole or not at all: a power cut
// leaves the old file or the new one.
func WriteRollback(path string, n uint64) error {
	tmp := path + ".new"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "rollback_index=%d\n", n); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
