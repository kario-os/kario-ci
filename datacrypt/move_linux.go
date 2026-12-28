package datacrypt

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/unix"
)

type fileID struct{ dev, ino uint64 }

// identity is path's file and how many names it has.
func identity(path string) (fileID, uint64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return fileID{}, 0, fmt.Errorf("%s: %w", path, err)
	}
	return fileID{st.Dev, st.Ino}, uint64(st.Nlink), nil
}

// copyAttrs gives dst src's owner, extended attributes, mode and times, in
// that order: a change of owner clears the set-ID bits and file
// capabilities, a read-only mode would refuse the attributes, and each
// change touches the times. A link's own, never what it points to.
func copyAttrs(src, dst string) error {
	var st unix.Stat_t
	if err := unix.Lstat(src, &st); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	if err := unix.Lchown(dst, int(st.Uid), int(st.Gid)); err != nil {
		return fmt.Errorf("the owner of %s: %w", dst, err)
	}
	if err := copyXattrs(src, dst); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFLNK {
		if err := unix.Chmod(dst, st.Mode&0o7777); err != nil {
			return fmt.Errorf("the mode of %s: %w", dst, err)
		}
	}
	ts := []unix.Timespec{st.Atim, st.Mtim}
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, dst, ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("the times of %s: %w", dst, err)
	}
	return nil
}

func copyXattrs(src, dst string) error {
	names, err := listXattrs(src)
	if err != nil {
		return err
	}
	for _, name := range names {
		val, err := getXattr(src, name)
		if err != nil {
			return err
		}
		if err := unix.Lsetxattr(dst, name, val, 0); err != nil {
			return fmt.Errorf("the attribute %s of %s: %w", name, dst, err)
		}
	}
	return nil
}

func listXattrs(path string) ([]string, error) {
	for size := 1024; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Llistxattr(path, buf)
		switch {
		case errors.Is(err, unix.ERANGE):
			continue
		case errors.Is(err, unix.ENOTSUP):
			return nil, nil
		case err != nil:
			return nil, fmt.Errorf("the attributes of %s: %w", path, err)
		}
		var names []string
		for _, b := range bytes.Split(buf[:n], []byte{0}) {
			if len(b) > 0 {
				names = append(names, string(b))
			}
		}
		return names, nil
	}
}

func getXattr(path, name string) ([]byte, error) {
	for size := 256; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Lgetxattr(path, name, buf)
		switch {
		case errors.Is(err, unix.ERANGE):
			continue
		case err != nil:
			return nil, fmt.Errorf("the attribute %s of %s: %w", name, path, err)
		}
		return buf[:n], nil
	}
}

// makeNode makes at dst a node as src: a FIFO or a device.
func makeNode(src, dst string) error {
	var st unix.Stat_t
	if err := unix.Lstat(src, &st); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	if err := unix.Mknod(dst, st.Mode, int(st.Rdev)); err != nil {
		return fmt.Errorf("%s: %w", dst, err)
	}
	return nil
}

func freeRoom(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// fitrim is linux/fs.h's FITRIM, _IOWR('X', 121, struct fstrim_range),
// which golang.org/x/sys/unix lacks.
const fitrim = 0xc0185879

// trimFS discards every free block of path's file system as fstrim does,
// giving the bytes the file system says it discarded.
func trimFS(path string) (int64, error) {
	r := struct{ start, len, minLen uint64 }{0, math.MaxUint64, 0}
	err := ioctl(path, unix.O_DIRECTORY, fitrim, unsafe.Pointer(&r))
	switch {
	case errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY):
		return 0, fmt.Errorf("trimming %s: %w (%w)", path, ErrNoDiscard, err)
	case err != nil:
		return 0, fmt.Errorf("trimming %s: %w", path, err)
	}
	return int64(r.len), nil
}
