package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func granted(p Policy) map[string]uint64 {
	g := map[string]uint64{}
	for _, r := range landlockRules(p) {
		for _, path := range r.paths {
			g[path] |= r.access
		}
	}
	return g
}

// A device helper's nodes, matched when it launches, are read, written and
// controlled (ioctl); it gets no other device. With the GPU, /dev/dri is
// listed, and nothing in it opened but the render nodes.
func TestLandlockDevices(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"video0", "video1", "v4l-subdev3", "other"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := Policy{Helper: true, Code: []string{"/usr"},
		Devices: []string{filepath.Join(dir, "video*"), filepath.Join(dir, "v4l-subdev*"), filepath.Join(dir, "none*")}}
	g := granted(p)
	device := uint64(unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV)
	for _, n := range []string{"video0", "video1", "v4l-subdev3"} {
		if got := g[filepath.Join(dir, n)]; got != device {
			t.Errorf("%s: access %#x, want %#x", n, got, device)
		}
	}
	for _, path := range []string{filepath.Join(dir, "other"), "/dev/null", "/dev/urandom", "/dev/dri"} {
		if g[path] != 0 {
			t.Errorf("%s granted (%#x)", path, g[path])
		}
	}
	for path := range g {
		if strings.HasPrefix(path, "/dev/dri") {
			t.Errorf("%s granted without the GPU", path)
		}
	}
	p.GPU = true
	if got := granted(p)["/dev/dri"]; got != unix.LANDLOCK_ACCESS_FS_READ_DIR {
		t.Errorf("/dev/dri with the GPU: access %#x, want listing only", got)
	}
	if granted(Policy{})["/dev/null"] == 0 {
		t.Error("an app lost /dev/null")
	}
}

// The process runs as GID where the policy names one, else as the group
// numbered as its uid, with the supplementary groups it names (the web
// process's video decoder's) and no other; the launcher reads the fields
// from the policy.
func TestPolicyGID(t *testing.T) {
	if g := (Policy{UID: 9900}).gid(); g != 9900 {
		t.Errorf("gid %d, want the uid's", g)
	}
	if g := (Policy{UID: 9900, GID: 44}).gid(); g != 44 {
		t.Errorf("gid %d, want 44", g)
	}
	raw, err := json.Marshal(Policy{UID: 9900, GID: 44, Groups: []uint32{9820}, Devices: []string{"/dev/video*"}})
	if err != nil {
		t.Fatal(err)
	}
	var back Policy
	if err := json.Unmarshal(raw, &back); err != nil || back.GID != 44 || !slices.Equal(back.Groups, []uint32{9820}) ||
		len(back.Devices) != 1 || back.Devices[0] != "/dev/video*" {
		t.Errorf("%s read back as %+v (%v)", raw, back, err)
	}
	raw, _ = json.Marshal(Policy{UID: 10001})
	for _, field := range []string{"gid", "groups", "devices"} {
		if strings.Contains(string(raw), `"`+field+`"`) {
			t.Errorf("an app's policy names %s: %s", field, raw)
		}
	}
}
