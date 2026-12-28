package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// The video decoder's nodes (webdecode.go): dev's video* of the decoder's
// group, character devices only; the web process's policy has those and
// the group, a policy without them neither; the registry is named after
// the nodes. /dev/null stands in for a node, a character device of its
// own group.
func TestWebDecoderNodes(t *testing.T) {
	var null unix.Stat_t
	if err := unix.Stat("/dev/null", &null); err != nil || null.Mode&unix.S_IFMT != unix.S_IFCHR {
		t.Skipf("no /dev/null character device here (%v)", err)
	}
	dev := t.TempDir()
	for _, n := range []string{"video0", "video3", "media0"} {
		if err := os.Symlink("/dev/null", filepath.Join(dev, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dev, "video1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := webDecoderIn(dev, null.Gid)
	want := []string{filepath.Join(dev, "video0"), filepath.Join(dev, "video3")}
	if !slices.Equal(d.nodes, want) || d.gid != null.Gid {
		t.Fatalf("decoder %+v, want %v of group %d", d, want, null.Gid)
	}
	if o := webDecoderIn(dev, null.Gid+1); len(o.nodes) != 0 || o.gid != 0 {
		t.Errorf("another group's nodes taken: %+v", o)
	}
	if o := webDecoderIn(filepath.Join(dev, "none"), null.Gid); len(o.nodes) != 0 {
		t.Errorf("nodes where there is no directory: %+v", o)
	}
	p := webPolicy("/state/web/a", 512<<20, true, true, d)
	if !slices.Equal(p.Devices, want) || !slices.Equal(p.Groups, []uint32{null.Gid}) || !p.GPU {
		t.Errorf("policy with the decoder: devices %v, groups %v, GPU %v", p.Devices, p.Groups, p.GPU)
	}
	p = webPolicy("/state/web/a", 512<<20, true, true, webDecoder{})
	raw, _ := json.Marshal(p)
	if p.Devices != nil || p.Groups != nil || strings.Contains(string(raw), `"groups"`) || strings.Contains(string(raw), `"devices"`) {
		t.Errorf("policy without a decoder: %s", raw)
	}
	reg := "GST_REGISTRY_1_0=" + filepath.Join("/state/web/a", "cache", "gstreamer-1.0", "registry-video0-video3.bin")
	if got := d.env("/state/web/a"); !slices.Equal(got, []string{reg}) {
		t.Errorf("environment %q, want %q", got, reg)
	}
	if got := (webDecoder{}).env("/state/web/a"); got != nil {
		t.Errorf("environment without a decoder: %q", got)
	}
}

// require-web-video: the image's video plugins, all or none, the
// patented formats' one where the image has them, and the decoder.
func TestWebVideoState(t *testing.T) {
	gst := t.TempDir()
	dec := webDecoder{nodes: []string{"/dev/video0"}, gid: 9820}
	for _, patented := range []bool{true, false} {
		if s, missing := webVideoState(gst, patented, dec); s != "none" || missing != nil {
			t.Errorf("patented %v, no plugins: %q, missing %q", patented, s, missing)
		}
	}
	for i, p := range webVideoPlugins {
		if err := os.WriteFile(filepath.Join(gst, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if s, missing := webVideoState(gst, false, dec); i < len(webVideoPlugins)-1 && (s != "partial" || !slices.Equal(missing, webVideoPlugins[i+1:])) {
			t.Errorf("up to %s: %q, missing %q", p, s, missing)
		}
	}
	if s, missing := webVideoState(gst, false, dec); s != "royalty-free" || missing != nil {
		t.Errorf("the plugins, no patented formats: %q, missing %q", s, missing)
	}
	if s, missing := webVideoState(gst, true, dec); s != "partial" || !slices.Equal(missing, webPatentedPlugins) {
		t.Errorf("patented formats without their plugin: %q, missing %q", s, missing)
	}
	for _, p := range webPatentedPlugins {
		if err := os.WriteFile(filepath.Join(gst, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if s, _ := webVideoState(gst, true, webDecoder{}); s != "software" {
		t.Errorf("the plugins without a decoder: %q", s)
	}
	if s, missing := webVideoState(gst, true, dec); s != "decoder" || missing != nil {
		t.Errorf("the plugins and a decoder: %q, missing %q", s, missing)
	}
}

// web-video says which of the plugins the image lacks; require-web-video
// takes one state of several.
func TestWebVideoSteps(t *testing.T) {
	if st, _ := webVideoState(webGstDir, imagePatented(), findWebDecoder("/dev")); st != "none" {
		t.Skipf("this machine's %s has the web view's video plugins (%s)", webGstDir, st)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== none\nweb-video none\n== skipped\nrequire-web-video software partial\nweb-video none\n== run\nrequire-web-video partial none\nweb-video none\n== software\nweb-video software\n")
	if got := caseLine(r.Cases); got != "none PASS, skipped SKIP, run PASS, software FAIL" {
		t.Fatalf("got %s\n%s", got, out.String())
	}
	if m := r.Cases[3].Message; !strings.Contains(m, "the web view's videos are none, want software") || strings.Contains(m, "lacks") {
		t.Errorf("the failure says %q", m)
	}
}

// web-ended counts the web processes that ended on their own since the
// case began, not those of the cases before it, and a process once.
func TestWebEndedStep(t *testing.T) {
	c := snapCore(t)
	a := &App{M: &Manifest{ID: "com.test.web", Name: "Web"}}
	p := &webProc{app: a, cmd: &exec.Cmd{}}
	c.webProcEnded(p)
	c.webProcEnded(p)
	if n := c.WebProcsEnded(); n != 1 {
		t.Fatalf("%d web processes ended, want 1", n)
	}
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== none in this case\nweb-ended 0\n== one in this case\nweb-ended 1\n")
	if got := caseLine(r.Cases); got != "none in this case PASS, one in this case FAIL" {
		t.Fatalf("got %s\n%s", got, out.String())
	}
	if m := r.Cases[1].Message; !strings.Contains(m, "0 web processes ended without the Shell asking since the case began, want 1") {
		t.Errorf("the failure says %q", m)
	}
}

// openNodesEnv lists the files the test binary, run as the web process
// in its sandbox, opens for reading and writing (a V4L2 node's open),
// printing each with what came of it.
const openNodesEnv = "KARIO_TEST_OPEN_NODES"

func init() {
	list := os.Getenv(openNodesEnv)
	if list == "" {
		return
	}
	for _, path := range strings.Split(list, ",") {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		got := "ok"
		switch {
		case err == nil:
			f.Close()
		case errors.Is(err, unix.EACCES):
			got = "EACCES"
		case errors.Is(err, unix.EPERM):
			got = "EPERM"
		default:
			got = err.Error()
		}
		fmt.Printf("%s=%s\n", path, got)
	}
	os.Exit(0)
}

// The web process opens the video decoder's nodes and no other node in
// /dev but those every app has (17-app-sandbox.md §5.8): webPolicy's
// sandbox through phone-sandbox, as the web uid, with the decoder's group
// and the nodes. Regular files stand in for the nodes (a device node made
// in the container's user namespace opens for nobody): the decoder's of
// its group, mode 0660 as the image's udev rule makes them; the camera's
// of the video group; one of the decoder's group the policy does not
// name. Each layer is needed: without the group the decoder's node is
// refused (its mode), without the nodes in the policy too (Landlock).
func TestWebSandboxVideoDecoderNode(t *testing.T) {
	dir := webSandboxDir(t)
	tmp := t.TempDir()
	data, dev := filepath.Join(tmp, "web", "com.test.web"), filepath.Join(tmp, "dev")
	for _, d := range []string{data, dev} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	uid := takeWebSandboxUID(t)
	if err := chownTree(data, int(uid)); err != nil {
		t.Fatal(err)
	}
	for d := filepath.Dir(data); d != os.TempDir() && d != "/"; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dev, 0o711); err != nil {
		t.Fatal(err)
	}
	const decoderGID, videoGID = 9820, 44
	node := func(name string, gid int) string {
		p := filepath.Join(dev, name)
		if err := os.WriteFile(p, nil, 0o660); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(p, 0, gid); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o660); err != nil {
			t.Fatal(err)
		}
		return p
	}
	decoder, camera, other := node("video0", decoderGID), node("video1", videoGID), node("video2", decoderGID)
	try := []string{decoder, camera, other, "/dev/null", "/dev/full"}
	run := func(t *testing.T, dec webDecoder, groups []uint32) (map[string]string, string) {
		p := webPolicy(data, 512<<20, true, false, dec)
		p.UID, p.Namespaces, p.Code = uid, true, append(p.Code, dir, filepath.Dir(os.Args[0]))
		if groups != nil {
			p.Groups = groups
		}
		raw, _ := json.Marshal(p)
		cmd := exec.Command(filepath.Join(dir, "phone-sandbox"), string(raw), os.Args[0])
		cmd.Env = append(webEnv(data, "en", "UTC"), openNodesEnv+"="+strings.Join(try, ","))
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: webCloneflags(true), Pdeathsig: syscall.SIGKILL}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		got := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(l, "="); ok && slices.Contains(try, k) {
				got[k] = v
			}
		}
		return got, string(raw)
	}
	dec := webDecoder{nodes: []string{decoder}, gid: decoderGID}
	for _, c := range []struct {
		name   string
		dec    webDecoder
		groups []uint32
		want   map[string]string
	}{
		{"the decoder given", dec, nil,
			map[string]string{decoder: "ok", camera: "EACCES", other: "EACCES", "/dev/null": "ok", "/dev/full": "EACCES"}},
		{"its node without its group", dec, []uint32{},
			map[string]string{decoder: "EACCES", camera: "EACCES", other: "EACCES", "/dev/null": "ok", "/dev/full": "EACCES"}},
		{"its group without its node", webDecoder{}, []uint32{decoderGID},
			map[string]string{decoder: "EACCES", camera: "EACCES", other: "EACCES", "/dev/null": "ok", "/dev/full": "EACCES"}},
		{"no decoder", webDecoder{}, nil,
			map[string]string{decoder: "EACCES", camera: "EACCES", other: "EACCES", "/dev/null": "ok", "/dev/full": "EACCES"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, policy := run(t, c.dec, c.groups)
			for _, path := range try {
				if got[path] != c.want[path] {
					t.Errorf("%s: %q, want %q (policy %s)", path, got[path], c.want[path], policy)
				}
			}
		})
	}
}
