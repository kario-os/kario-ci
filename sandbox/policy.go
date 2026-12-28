// Package sandbox confines one app process. The shell decides a Policy per
// launch; phone-sandbox applies it to itself and then execs the app, so every
// restriction is inherited and cannot be undone (no_new_privs).
//
// Layers, outermost first:
//
//	namespaces  private /proc, an empty /run (none of the system's sockets),
//	            an empty /sys where the kernel has no Landlock, own pid
//	            space, no network unless granted, and then the app's own
//	            network namespace where the policy names one
//	uid         one uid per app (the Android model); drops all capabilities
//	rlimits     no core dumps, bounded fds and processes; CPU time and
//	            memory where the policy bounds them; the OOM killer's place
//	Landlock    files: read system code, read+write only the data dir (which
//	            holds the app's TMPDIR; there is no shared /tmp), never
//	            execute anything the app can write (W^X); no TCP listening;
//	            no signals or abstract sockets outside the sandbox. A
//	            helper does not run without it, but with namespaces where
//	            its policy lets it
//	seccomp     kernel attack surface: ptrace, mount, modules, bpf, keyrings,
//	            io_uring, new namespaces … return EPERM
package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// MaxFiles is every app's RLIMIT_NOFILE. It also bounds passing files: the
// kernel refuses to send one (ETOOMANYREFS) while the sender's uid has more
// than its RLIMIT_NOFILE sent on Unix sockets and not yet received.
const MaxFiles = 1024

// AppTasks is the processes and threads an app's uid may run
// (RLIMIT_NPROC) where its policy gives no Tasks.
const AppTasks = 256

type Policy struct {
	UID uint32 `json:"uid,omitempty"` // 0 keeps the caller's uid (developer machine)
	// GID is the group with UID, which owns the device nodes the process
	// opens (video for a camera); 0 is the group numbered as UID.
	GID uint32 `json:"gid,omitempty"`
	// Groups are supplementary groups the process keeps, for the device
	// nodes Devices names that another group owns: the web process's video
	// decoder's (phone-videodec, 17-app-sandbox.md §5.8). None otherwise.
	Groups     []uint32 `json:"groups,omitempty"`
	Namespaces bool     `json:"namespaces"` // the shell created mount/pid/ipc/uts namespaces
	DataDir    string   `json:"data_dir"`
	Code       []string `json:"code"`      // readable and executable
	ReadOnly   []string `json:"read_only"` // readable
	ReadFiles  []string `json:"read_files"`
	Net        bool     `json:"net"`
	// NetNS is the network namespace the process joins, a file holding one
	// (package appnet's, as ip-netns(8) keeps them); "" the one it started
	// in. Only with Namespaces and Net: an app (a web view) that may use
	// the network, in a namespace of its own (17-app-sandbox.md §4.1). A
	// launcher that does not know the field leaves the process where it
	// started.
	NetNS string `json:"netns,omitempty"`
	// DNS is the resolver the process asks in its namespace (NetNS): the
	// phone's for apps, where systemd-resolved answers too
	// (svc.ServiceAddr). Its ResolvConf names this address alone: a file
	// of its own where the image's lies, under the empty /run, in place
	// of the system's (whose 127.0.0.53 is the phone's loopback, not the
	// namespace's). Only with NetNS; "" leaves the system's.
	DNS string `json:"dns,omitempty"`
	// Listen leaves listening on TCP ports to the process (Landlock
	// otherwise forbids it): the store's runtime review's headless Shell,
	// whose simulated servers listen in the review's own network namespace
	// (package appreview). Never an app's.
	Listen bool `json:"listen,omitempty"`
	// GPU opens the GPU's render nodes (/dev/dri/renderD*): rendering and
	// buffer sharing only, never the display (the renderer owns that). It
	// lists /dev/dri too, where Mesa looks for them.
	GPU bool `json:"gpu,omitempty"`
	// Survive: the app outlives the Shell (its connection waits in systemd's
	// fd store for the next one), so no parent-death signal.
	Survive bool `json:"survive,omitempty"`
	// Helper is a system helper that works only on what it was handed
	// (phone-usbshared, its descriptors): Landlock lets it read and run
	// Code and nothing else, no data directory, no device but Devices.
	// Apply refuses it on a kernel without Landlock but where
	// LandlockOptional says it may go without.
	Helper bool `json:"helper,omitempty"`
	// LandlockOptional lets a helper run where the kernel has no Landlock
	// (Nura's, 41-design-gaps.md §11): only with Namespaces, whose private
	// /proc, empty /run and empty /sys then stand in for it, and the uid of
	// its own a root launcher gives it.
	LandlockOptional bool `json:"landlock_optional,omitempty"`
	// OOMScore is the process's place for the kernel's OOM killer
	// (oom_score_adj, up to 1000, the first taken); 0 keeps the caller's.
	// Written before the uid changes: from a launcher with
	// CAP_SYS_RESOURCE (root's) it is also the lowest the process may set
	// itself back to.
	OOMScore int `json:"oom_score,omitempty"`
	// Devices are device nodes (patterns, as filepath.Glob takes them, at
	// launch) the process reads, writes and controls (ioctl): a device
	// helper's (phone-camerad: the camera's media and V4L2 nodes), a web
	// process's video decoder's.
	Devices []string `json:"devices,omitempty"`
	// CPU and Memory bound the process, 0 not: the CPU time it may use in
	// seconds (RLIMIT_CPU; at it the kernel kills the process) and the
	// private writable memory it may map in bytes (RLIMIT_DATA: its heap
	// and its threads' stacks; past it a mapping fails with ENOMEM).
	CPU    uint64 `json:"cpu,omitempty"`
	Memory uint64 `json:"memory,omitempty"`
	// Tasks is the processes and threads UID may run (RLIMIT_NPROC, which
	// counts every thread of the uid's, set once the process is that uid);
	// 0 is AppTasks. A web process tree's is more: its uid runs nothing
	// else, and each of its views is a web process of WebKit's of 35 to 50
	// threads. A launcher that does not know the field gives AppTasks.
	Tasks uint64 `json:"tasks,omitempty"`
	// NoSockets: socket(2) and socketpair(2) fail with EPERM, whatever the
	// family. For a helper that reads only what it was handed (FFmpeg's
	// decoders, package media/decoder): no service under /run, no network.
	NoSockets bool `json:"no_sockets,omitempty"`
	// A debug run's only (the Shell's PHONE_WEBVIEW_DEBUG, 17-app-sandbox.md
	// §2.1), never a launch's by default: Core lets the process dump core
	// into its working directory; Skip leaves out the layers it names
	// (SkipLandlock, SkipSeccomp), to find the one a crash needs.
	Core bool     `json:"core,omitempty"`
	Skip []string `json:"skip,omitempty"`
	// TestCA is a CA bundle bound, read-only, over the system's (SystemCAs)
	// in the process's own mount namespace: the selftest's authority for
	// one app (the Shell's fetch-trust), where the root file system may be
	// read-only (an A/B phone's). Apply refuses it without Namespaces, and
	// on an image that does not allow it (AllowsTestCA).
	TestCA string `json:"test_ca,omitempty"`
}

// NetNSLink is the one link but lo a process has in a network namespace
// of its own (Policy.NetNS): its end of the veth pair package appnet
// makes.
const NetNSLink = "eth0"

// fallbackTunnels are the links the kernel makes in every network
// namespace while their tunnel's module is in (sysctl
// net.core.fb_tunnels_only_for_init_net 0): down, no address, nothing of
// the phone's.
var fallbackTunnels = []string{"sit0", "tunl0", "ip6tnl0", "gre0", "gretap0", "erspan0", "ip6gre0", "ip_vti0", "ip6_vti0"}

// FallbackTunnel reports whether link name, with addrs addresses, is one
// of the kernel's fallback tunnels as the kernel makes them: one given an
// address is someone's.
func FallbackTunnel(name string, addrs int) bool {
	return addrs == 0 && slices.Contains(fallbackTunnels, name)
}

// PhoneLinks are the links of links (each one's addresses by its name)
// that a process in a network namespace of its own does not have: all but
// lo, NetNSLink and the kernel's fallback tunnels; sorted.
func PhoneLinks(links map[string][]string) []string {
	var out []string
	for name, addrs := range links {
		if name != "lo" && name != NetNSLink && !FallbackTunnel(name, len(addrs)) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// SystemCAs is the system's CA bundle (ca-certificates): libcurl's, which
// an app's fetch and WebSocket under kario-jsrt read.
const SystemCAs = "/etc/ssl/certs/ca-certificates.crt"

// testCAMark is the file only a development image has: phone-fw-testca's,
// which phone-fw only recommends, yocto/kas/product.yml leaves out and
// tools/productcheck.py refuses in a user image.
var testCAMark = "/usr/lib/phone/sandbox-test-ca"

// AllowsTestCA says why this image binds no policy's TestCA, nil where it
// does.
func AllowsTestCA() error {
	if _, err := os.Lstat(testCAMark); err != nil {
		return fmt.Errorf("a test CA only on a development image: %w", err)
	}
	return nil
}

// The layers a debug run may leave out (Policy.Skip).
const (
	SkipLandlock = "landlock"
	SkipSeccomp  = "seccomp"
)

// gid is the group the process runs as.
func (p Policy) gid() uint32 {
	if p.GID != 0 {
		return p.GID
	}
	return p.UID
}

// Env is the variable the launcher sets for the app, listing what was applied
// ("net" too, when the app keeps the network).
const Env = "PHONE_SANDBOX"

// ResolvConf is the resolver's configuration. On the image it links into
// systemd-resolved's directory under /run (NetReadOnly).
const ResolvConf = "/etc/resolv.conf"

// MediaDir is where the Shell mounts USB storage (27-usb-typec.md §2.1). A
// process reaches a stick's files only as the Shell hands them over, one
// by one: Apply lets a new mount namespace's copy go.
const MediaDir = "/run/media"

// NetReadOnly is what a process with the network reads besides /etc: the
// directory resolvConf links into, if outside /etc. The rule is on the
// directory because systemd-resolved replaces the file as the network
// changes; without it the resolver cannot read its configuration and asks
// 127.0.0.1:53, where nothing answers. It must be in the policy's
// ReadOnly: the process's /run is empty but for what of that lies there.
func NetReadOnly(resolvConf string) []string {
	p := resolvTarget(resolvConf)
	if dir := filepath.Dir(p); p != resolvConf && dir != "/etc" && !strings.HasPrefix(dir, "/etc/") {
		return []string{dir}
	}
	return nil
}

// resolvTarget is the file resolvConf links to, through at most 8 links;
// it need not be there.
func resolvTarget(resolvConf string) string {
	p := resolvConf
	for i := 0; i < 8; i++ {
		t, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(p), t)
		}
		p = filepath.Clean(t)
	}
	return p
}

// resolvFor is a resolver configuration that names nameserver alone.
func resolvFor(nameserver string) []byte {
	return []byte("nameserver " + nameserver + "\noptions edns0 trust-ad\nsearch .\n")
}

// Applied parses the PHONE_SANDBOX value.
type Applied map[string]bool

func ParseApplied(s string) Applied {
	a := Applied{}
	for _, f := range strings.Split(s, ",") {
		if f != "" {
			a[f] = true
		}
	}
	return a
}

// LandlockABI is the Landlock ABI the launcher applied ("landlock-v<n>"),
// 0 without Landlock.
func (a Applied) LandlockABI() int {
	abi := 0
	for f := range a {
		if v, ok := strings.CutPrefix(f, "landlock-v"); ok {
			if n, err := strconv.Atoi(v); err == nil {
				abi = max(abi, n)
			}
		}
	}
	return abi
}
