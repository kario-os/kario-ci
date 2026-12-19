package shell

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// webDecoderGroup owns the nodes of the SoC's video decoder, which
// decodes a page's H.264 and HEVC (14-tui-route-and-app-framework.md §5):
// the image's udev rule gives them to it (phone-webview-videodec, in an
// image with MP4 pages only: yocto/kas/webview.yml's zz-web-video-mp4).
// A sandboxed web process gets those nodes and the group, and no other
// device node but the GPU's render nodes (17-app-sandbox.md §5.8).
const webDecoderGroup = "phone-videodec"

// webDecoder is the video decoder as a web process gets it: its nodes and
// the group owning them; none on a phone without the group (an image
// without MP4 pages) or without the nodes (no decoder, or its driver or
// firmware not loaded: QEMU).
type webDecoder struct {
	nodes []string
	gid   uint32
}

// findWebDecoder looks the decoder up: the group's nodes among dir's
// video* (dir is /dev).
func findWebDecoder(dir string) webDecoder {
	g, err := user.LookupGroup(webDecoderGroup)
	if err != nil {
		return webDecoder{}
	}
	gid, err := strconv.ParseUint(g.Gid, 10, 32)
	if err != nil {
		return webDecoder{}
	}
	return webDecoderIn(dir, uint32(gid))
}

// webDecoderIn is dir's video* that are character devices of group gid.
func webDecoderIn(dir string, gid uint32) webDecoder {
	paths, _ := filepath.Glob(filepath.Join(dir, "video*"))
	var d webDecoder
	for _, p := range paths {
		var st unix.Stat_t
		if unix.Stat(p, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFCHR && st.Gid == gid {
			d.nodes = append(d.nodes, p)
		}
	}
	if len(d.nodes) > 0 {
		d.gid = gid
	}
	return d
}

// webGstDir holds the image's GStreamer plugins.
const webGstDir = "/usr/lib/gstreamer-1.0"

// webMP4Plugins are what an image with MP4 pages has there and one
// without lacks: the MP4 and MPEG-TS demuxers, HLS, the H.264 and H.265
// parsers, the V4L2 decoders' plugin and FFmpeg's AAC decoder.
var webMP4Plugins = []string{"libgstisomp4.so", "libgstmpegtsdemux.so", "libgsthls.so",
	"libgstvideoparsersbad.so", "libgstvideo4linux2.so", "libgstlibav.so"}

// webMP4State is what the image (its plugins in gst) and the phone (its
// decoder) give a web view's MP4 pages: "none" without the plugins,
// "no-decoder" with them but no video decoder (QEMU), "decoder" with both;
// "partial" with some of the plugins only, and then the missing ones.
func webMP4State(gst string, dec webDecoder) (string, []string) {
	var missing []string
	for _, p := range webMP4Plugins {
		if _, err := os.Stat(filepath.Join(gst, p)); err != nil {
			missing = append(missing, p)
		}
	}
	switch {
	case len(missing) == len(webMP4Plugins):
		return "none", nil
	case len(missing) > 0:
		return "partial", missing
	case len(dec.nodes) == 0:
		return "no-decoder", nil
	}
	return "decoder", nil
}

// env is what the web process takes with the decoder: GStreamer's registry
// named after the nodes. GStreamer finds the decoder by opening the nodes
// when it scans its plugins, and scans them again when a plugin changes or
// what /dev lists does, which the sandbox does not let it list: a registry
// of its own for each set of nodes is scanned with them, the one without
// the decoder (the default) without.
func (d webDecoder) env(data string) []string {
	if len(d.nodes) == 0 {
		return nil
	}
	names := make([]string, len(d.nodes))
	for i, n := range d.nodes {
		names[i] = filepath.Base(n)
	}
	return []string{"GST_REGISTRY_1_0=" + filepath.Join(data, "cache", "gstreamer-1.0", "registry-"+strings.Join(names, "-")+".bin")}
}
