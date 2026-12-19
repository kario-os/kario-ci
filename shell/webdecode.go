package shell

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media/codecs"
)

// webDecoderGroup owns the nodes of the SoC's video decoder, which
// decodes a page's H.264 and HEVC (14-tui-route-and-app-framework.md §5):
// the image's udev rule gives them to it (phone-webview-videodec, in an
// image with the patented formats only: yocto/kas/webview.yml's
// zz-web-video-patented).
// A sandboxed web process gets those nodes and the group, and no other
// device node but the GPU's render nodes (17-app-sandbox.md §5.8).
const webDecoderGroup = "phone-videodec"

// webDecoder is the video decoder as a web process gets it: its nodes and
// the group owning them; none on a phone without the group (an image
// without the patented formats) or without the nodes (no decoder, or its
// driver or firmware not loaded: QEMU).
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

// webVideoPlugins are what every image with the web view's videos has
// there (yocto/kas/webview.yml's zz-web-video): the WebM (Matroska), MP4
// and MPEG-TS demuxers, HLS, the video parsers, libvpx's VP8 and VP9 and
// FFmpeg's decoders (gst-libav: AV1's, libdav1d, and those of the image's
// FFmpeg, the patented ones in an image with them).
var webVideoPlugins = []string{"libgstmatroska.so", "libgstisomp4.so", "libgstmpegtsdemux.so", "libgsthls.so",
	"libgstvideoparsersbad.so", "libgstvpx.so", "libgstlibav.so"}

// webPatentedPlugins are what an image with the patented formats adds
// (zz-web-video-patented): the SoC decoders' plugin, for H.264 and HEVC.
var webPatentedPlugins = []string{"libgstvideo4linux2.so"}

// webVideoState is what the image (its plugins in gst; patented: its
// codecs, package codecs, take in the patented formats) and the phone
// (its decoder) give the web view's videos: "none" without the plugins;
// "royalty-free" with them and without the patented formats
// (yocto/kas/no-patented-codecs.yml: VP8, VP9, AV1 and the sound of no
// patent pool); "software" with those too and no video decoder, FFmpeg
// decoding H.264 and HEVC (QEMU); "decoder" with the SoC's; "partial"
// with some of the plugins only, and then the missing ones.
func webVideoState(gst string, patented bool, dec webDecoder) (string, []string) {
	var missing []string
	for _, p := range webVideoPlugins {
		if _, err := os.Stat(filepath.Join(gst, p)); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) == len(webVideoPlugins) {
		return "none", nil
	}
	if patented {
		for _, p := range webPatentedPlugins {
			if _, err := os.Stat(filepath.Join(gst, p)); err != nil {
				missing = append(missing, p)
			}
		}
	}
	switch {
	case len(missing) > 0:
		return "partial", missing
	case !patented:
		return "royalty-free", nil
	case len(dec.nodes) == 0:
		return "software", nil
	}
	return "decoder", nil
}

// imagePatented: the image decodes the patented formats (its codecs
// file lists them, or it has none: an image from before the switch).
func imagePatented() bool {
	list, ok := codecs.Image()
	return !ok || len(list) > 0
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
