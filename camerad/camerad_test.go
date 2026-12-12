package camerad

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sandbox"
)

// The helper's sandbox (24-sku-framework.md §8.4): its own uid and the
// video group, fresh namespaces with an empty network, the camera's device
// nodes and the GPU's render node, no data directory; without root only
// the layers that need none.
func TestPolicy(t *testing.T) {
	c := Config{Program: "/usr/lib/phone/bin/phone-camerad", Launcher: "/usr/lib/phone/bin/phone-sandbox", Root: true, GID: 44}
	p := c.Policy()
	if p.UID != UID || p.GID != 44 || !p.Namespaces || p.Net || !p.Helper || !p.GPU || p.DataDir != "" {
		t.Errorf("policy %+v", p)
	}
	if !slices.Equal(p.Devices, Devices) || !slices.Contains(p.Code, "/usr/lib/phone/bin") {
		t.Errorf("devices %v, code %v", p.Devices, p.Code)
	}
	for _, d := range p.Devices {
		if strings.HasPrefix(d, "/dev/dri") || d == "/dev/null" || strings.HasPrefix(d, "/dev/input") {
			t.Errorf("the helper opens %s", d)
		}
	}
	cmd, err := c.command("--camera", "back")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Args) != 5 || cmd.Args[0] != c.Launcher || cmd.Args[2] != c.Program || cmd.Args[3] != "--camera" {
		t.Fatalf("args %q", cmd.Args)
	}
	var sent sandbox.Policy
	if err := json.Unmarshal([]byte(cmd.Args[1]), &sent); err != nil || sent.UID != UID || sent.GID != 44 || len(sent.Devices) == 0 {
		t.Errorf("the launcher gets %s (%v)", cmd.Args[1], err)
	}
	const fresh = syscall.CLONE_NEWNS | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNET
	if cmd.SysProcAttr.Cloneflags&fresh != fresh || cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Errorf("attributes %+v", cmd.SysProcAttr)
	}
	if !slices.Contains(cmd.Env, "LIBCAMERA_LOG_LEVELS=*:WARN") {
		t.Errorf("environment %q", cmd.Env)
	}

	c.Root = false
	if p := c.Policy(); p.UID != 0 || p.GID != 0 || p.Namespaces {
		t.Errorf("without root: %+v", p)
	}
	if cmd, _ := c.command(); cmd.SysProcAttr.Cloneflags != 0 {
		t.Errorf("without root: clone flags %#x", cmd.SysProcAttr.Cloneflags)
	}
	c.Launcher = ""
	if cmd, _ := c.command("--list"); len(cmd.Args) != 2 || cmd.Args[0] != c.Program {
		t.Errorf("unconfined: args %q", cmd.Args)
	}
}

// cxx23 is a C++ compiler that has C++23's <print> (GCC 14 or newer), as
// the Makefile's CXX23 picks it.
func cxx23(t *testing.T) string {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe.cpp")
	src := "#include <atomic>\n#include <print>\nint main() { int x = 1; std::atomic_ref<int> r(x); std::println(\"{}\", r.load()); }\n"
	if err := os.WriteFile(probe, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{os.Getenv("CXX"), "/opt/rh/gcc-toolset-14/root/usr/bin/g++", "g++-14", "g++", "clang++"} {
		if c == "" {
			continue
		}
		path, err := exec.LookPath(c)
		if err != nil {
			continue
		}
		if exec.Command(path, "-std=c++23", probe, "-o", filepath.Join(dir, "probe")).Run() == nil {
			return path
		}
	}
	t.Skip("no C++23 compiler (GCC 14 or newer)")
	return ""
}

// sources are the helper's files but main.cpp, as CMakeLists.txt lists them.
func sources(t *testing.T) []string {
	raw, err := os.ReadFile("CMakeLists.txt")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`add_library\(camerad STATIC ([^)]*)\)`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("CMakeLists.txt: no camerad library")
	}
	return strings.Fields(string(m[1]))
}

// compile builds out, with the sanitizers where san and the compiler has
// them. They stay out of anything linked to libcamera: UBSan takes its
// shared_ptrs for objects of the wrong type.
func compile(t *testing.T, cxx, out string, san bool, args ...string) {
	t.Helper()
	base := []string{"-std=c++23", "-O1", "-g", "-Wall", "-Wextra", "-Wno-missing-field-initializers", "-Isrc", "-o", out}
	if san {
		flags := append([]string{"-fsanitize=address,undefined", "-fno-sanitize-recover=all"}, base...)
		if o, err := exec.Command(cxx, append(flags, args...)...).CombinedOutput(); err == nil {
			if len(o) > 0 {
				t.Logf("%s", o)
			}
			return
		}
	}
	if o, err := exec.Command(cxx, append(base, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", cxx, err, o)
	} else if len(o) > 0 {
		t.Logf("%s", o)
	}
}

// The parts of the helper that need no camera, tested by
// test/camerad_test.cpp (with AddressSanitizer and UBSan where the compiler
// has them).
func TestHelperUnits(t *testing.T) {
	cxx := cxx23(t)
	bin := filepath.Join(t.TempDir(), "camerad_test")
	compile(t, cxx, bin, true, append([]string{"test/camerad_test.cpp"}, sources(t)...)...)
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// phone-camerad itself, where libcamera 0.8 is installed (pkg-config):
// it builds, lists the cameras and says why it cannot run one it does not
// have. CAMERAD_TEST_STREAM=1 runs the first camera listed too.
func TestHelperProgram(t *testing.T) {
	if exec.Command("pkg-config", "--exists", "libcamera >= 0.8").Run() != nil {
		t.Skip("no libcamera 0.8 or newer (pkg-config)")
	}
	cxx := cxx23(t)
	flags, err := exec.Command("pkg-config", "--cflags", "--libs", "libcamera").Output()
	if err != nil {
		t.Fatal(err)
	}
	libdir, _ := exec.Command("pkg-config", "--variable=libdir", "libcamera").Output()
	bin := filepath.Join(t.TempDir(), Program)
	args := append(append([]string{"src/main.cpp"}, sources(t)...), strings.Fields(string(flags))...)
	compile(t, cxx, bin, false, append(args, "-Wl,-rpath,"+strings.TrimSpace(string(libdir)))...)
	c := Config{Program: bin, Stderr: os.Stderr}
	cams, err := List(c, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cameras: %+v", cams)
	_, err = Start(c, "nowhere", 64, 48, 15, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no nowhere camera") && !strings.Contains(err.Error(), "libcamera did not start") {
		t.Errorf("a camera it does not have: %v", err)
	}
	if len(cams) == 0 || os.Getenv("CAMERAD_TEST_STREAM") == "" {
		return
	}
	h, err := Start(c, cams[0].ID, 320, 240, 15, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	deadline := time.Now().Add(10 * time.Second)
	for h.Seq() < 5 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("hello %+v, %d frames", h.Hello, h.Seq())
	if h.Seq() < 5 {
		t.Errorf("%d frames in 10 s", h.Seq())
	}
}
