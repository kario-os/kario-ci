package camerad

import (
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/subproc/subproctest"
)

// The helper's sandbox (24-sku-framework.md §8.4): its own uid and the
// video group, fresh namespaces with an empty network (which let it go
// without Landlock on a kernel without), the camera's device nodes and
// the GPU's render node, no data directory; without root only the layers
// that need none, Landlock among them.
func TestPolicy(t *testing.T) {
	c := Config{Program: "/usr/lib/phone/bin/phone-camerad", Launcher: "/usr/lib/phone/bin/phone-sandbox", Root: true, GID: 44}
	p := c.Policy()
	if p.UID != UID || p.GID != 44 || !p.Namespaces || !p.LandlockOptional || p.Net || !p.Helper || !p.GPU || p.DataDir != "" {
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
	if p := c.Policy(); p.UID != 0 || p.GID != 0 || p.Namespaces || p.LandlockOptional {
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

// The hal backend's sandbox: the HAL host's binder as its only device, no
// GPU, and the backend named on the command line.
func TestPolicyHAL(t *testing.T) {
	c := Config{Program: "/usr/lib/phone/bin/phone-camerad", Launcher: "/usr/lib/phone/bin/phone-sandbox", Root: true, GID: 44, Backend: BackendHAL}
	p := c.Policy()
	if !slices.Equal(p.Devices, []string{HALDevice}) || p.GPU || !p.Helper || p.UID != UID || p.Net {
		t.Errorf("policy %+v", p)
	}
	cmd, err := c.command("--camera", "back")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{c.Program, "--backend", "hal", "--camera", "back"}; !slices.Equal(cmd.Args[2:], want) {
		t.Errorf("args %q", cmd.Args)
	}
	c.Backend = BackendLibcamera
	if cmd, _ := c.command("--list"); len(cmd.Args) != 4 || !slices.Equal(c.Policy().Devices, Devices) {
		t.Errorf("libcamera: args %q", cmd.Args)
	}
}

// The helper's group owns its backend's devices: video's the camera's
// nodes, phone-hal's the HAL host's binder (0660), which the video group
// cannot open.
func TestInstalledGroup(t *testing.T) {
	prefix := t.TempDir()
	bin, share := filepath.Join(prefix, "lib", "phone", "bin"), filepath.Join(prefix, "share", "phone")
	for _, d := range []string{bin, share} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{Program, "phone-sandbox"} {
		if err := os.WriteFile(filepath.Join(bin, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	defer func(f func(string) (*user.Group, error)) { lookupGroup = f }(lookupGroup)
	lookupGroup = func(name string) (*user.Group, error) {
		gid, ok := map[string]string{"video": "44", HALGroup: "9811"}[name]
		if !ok {
			return nil, user.UnknownGroupError(name)
		}
		return &user.Group{Gid: gid, Name: name}, nil
	}
	for _, c := range []struct {
		sku, backend string
		gid          uint32
	}{{`{"id":"x"}`, "", 44}, {`{"camera":"hal"}`, BackendHAL, 9811}} {
		if err := os.WriteFile(filepath.Join(share, "sku.json"), []byte(c.sku), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := installed("", prefix)
		if err != nil || got.Backend != c.backend || got.GID != c.gid || got.Launcher != filepath.Join(bin, "phone-sandbox") {
			t.Errorf("%s: %+v, %v", c.sku, got, err)
		}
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

// halhostSrc is where CMakeLists.txt's ${HALHOST_SRC} is.
const halhostSrc = "../halhost/src"

// sources are the helper's files but main.cpp and its glue to libcamera
// and libgbinder, as CMakeLists.txt lists them, and the objects of the HAL
// host's C files it links (halaidl), compiled by cxx as C.
func sources(t *testing.T, cxx string) []string {
	raw, err := os.ReadFile("CMakeLists.txt")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`add_library\(camerad STATIC ([^)]*)\)`).FindSubmatch(raw)
	c := regexp.MustCompile(`add_library\(halaidl STATIC ([^)]*)\)`).FindSubmatch(raw)
	if m == nil || c == nil {
		t.Fatal("CMakeLists.txt: no camerad or halaidl library")
	}
	files := strings.Fields(string(m[1]))
	dir := t.TempDir()
	for _, f := range strings.Fields(string(c[1])) {
		src := strings.ReplaceAll(f, "${HALHOST_SRC}", halhostSrc)
		obj := filepath.Join(dir, strings.TrimSuffix(filepath.Base(src), ".c")+".o")
		args := []string{"-x", "c", "-std=c11", "-O1", "-g", "-Wall", "-Wextra", "-Wno-missing-field-initializers", "-c", src, "-o", obj}
		if o, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", src, err, o)
		} else if len(o) > 0 {
			t.Logf("%s", o)
		}
		files = append(files, obj)
	}
	return files
}

// compile builds out, with the sanitizers where san and the compiler has
// them. They stay out of anything linked to libcamera: UBSan takes its
// shared_ptrs for objects of the wrong type.
func compile(t *testing.T, cxx, out string, san bool, args ...string) {
	t.Helper()
	base := []string{"-std=c++23", "-O1", "-g", "-Wall", "-Wextra", "-Wno-missing-field-initializers", "-Isrc", "-I" + halhostSrc, "-o", out}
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
	compile(t, cxx, bin, true, append([]string{"test/camerad_test.cpp"}, sources(t, cxx)...)...)
	if out, err := diesWithTest(exec.Command(bin)).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// diesWithTest has cmd, a test program built here, killed when the test
// binary ends: its -timeout's panic runs no cleanup, and a unit test hung
// in its threads would run on.
func diesWithTest(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd
}

// The unit tests end with the test binary however it ends: killed, or
// ended by its -timeout while they hang.
func TestUnitTestsDieWithTest(t *testing.T) {
	if subproctest.Child(t) {
		out, err := diesWithTest(exec.Command("camerad_test")).CombinedOutput()
		t.Fatalf("the unit tests ended: %v\n%s", err, out)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "camerad_test"), []byte(subproctest.StandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	if pid := subproctest.Survivor(t, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")); pid != 0 {
		t.Fatalf("the unit tests (pid %d) outlived the test binary", pid)
	}
}

// The hal backend (a vendor's camera provider) but its libgbinder glue,
// tested by test/hal_test.cpp against test/fakeprovider.cpp's provider.
func TestHALUnits(t *testing.T) {
	cxx := cxx23(t)
	bin := filepath.Join(t.TempDir(), "hal_test")
	compile(t, cxx, bin, true, append([]string{"-Itest", "-pthread", "test/hal_test.cpp", "test/fakeprovider.cpp"}, sources(t, cxx)...)...)
	if out, err := diesWithTest(exec.Command(bin)).CombinedOutput(); err != nil {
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
	args := append(append([]string{"src/main.cpp", "src/libcamera.cpp"}, sources(t, cxx)...), strings.Fields(string(flags))...)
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
