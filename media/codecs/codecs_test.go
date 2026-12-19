package codecs

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
		ok   bool
	}{
		{"patented: h264 hevc mpeg4 h263 aac ac3 eac3 amrnb amrwb\n", Patented, true},
		{"patented: \n", nil, true},
		{"patented:", nil, true},
		{"", nil, false},
		{"h264 aac\n", nil, false},
	} {
		got, ok := Parse(c.text)
		if ok != c.ok || !slices.Equal(got, c.want) {
			t.Errorf("Parse(%q) = %q, %v; want %q, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestDecodes(t *testing.T) {
	all, none := Patented, []string{}
	for _, c := range []struct {
		codec string
		list  []string
		ok    bool
		want  bool
	}{
		{"vp9", none, true, true},
		{"av1", none, true, true},
		{"opus", none, true, true},
		{"mp3", none, true, true},
		{"pcm_u8", none, true, true},
		{"h264", none, true, false},
		{"amr_nb", none, true, false},
		{"aac_latm", none, true, false},
		{"h263p", none, true, false},
		{"theora", all, true, false},
		{"h264", all, true, true},
		{"amr_wb", all, true, true},
		{"hevc", []string{"h264"}, true, false},
		{"hevc", nil, false, true},
		{"theora", nil, false, true},
	} {
		if got := decodes(c.codec, c.list, c.ok); got != c.want {
			t.Errorf("decodes(%s, %q, %v) = %v", c.codec, c.list, c.ok, got)
		}
	}
}

// TestImage: Free and Patented are the decoders the kas files give
// FFmpeg, phone-codecs writes the image's list, and the switch empties
// it with the web view's patented decoders.
func TestImage(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	kas := read("yocto/kas/phone-qemuarm64.yml")
	section := func(name string) string {
		m := regexp.MustCompile(`(?ms)^  ` + name + `: \|\n(.*?)\n  [a-z#]`).FindStringSubmatch(kas)
		if m == nil {
			t.Fatalf("phone-qemuarm64.yml has no section %s", name)
		}
		return m[1]
	}
	decoders := func(text string) []string {
		var out []string
		for _, m := range regexp.MustCompile(`--enable-decoder=([a-z0-9_,]+)`).FindAllStringSubmatch(text, -1) {
			for _, d := range strings.Split(m[1], ",") {
				switch d {
				case "png", "h263p", "aac_latm":
				case "mp3float":
					out = append(out, "mp3")
				case "libdav1d":
					out = append(out, "av1")
				default:
					out = append(out, d)
				}
			}
		}
		return out
	}
	if got := decoders(section("phone")); !slices.Equal(got, Free) {
		t.Errorf("the phone section's decoders %q, want Free %q", got, Free)
	}
	patented := section("phone-patented")
	if got := decoders(patented); !slices.Equal(got, Patented) {
		t.Errorf("phone-patented's decoders %q, want Patented %q", got, Patented)
	}
	m := regexp.MustCompile(`(?m)^    PHONE_PATENTED_CODECS = "([^"]*)"$`).FindStringSubmatch(patented)
	if m == nil || !slices.Equal(strings.Fields(m[1]), Patented) {
		t.Errorf("phone-patented's PHONE_PATENTED_CODECS %q, want %q", m, Patented)
	}
	bb := read("yocto/meta-phone/recipes-phone/phone-codecs/phone-codecs_0.1.bb")
	if !strings.Contains(bb, `echo "patented: ${PHONE_PATENTED_CODECS}" > ${D}${datadir}/phone/codecs`) || File != "/usr/share/phone/codecs" {
		t.Errorf("phone-codecs does not write %s", File)
	}
	sw := read("yocto/kas/no-patented-codecs.yml")
	for _, s := range []string{"phone-patented", "zz-web-video-patented"} {
		if !regexp.MustCompile(`(?m)^  ` + s + `: ""$`).MatchString(sw) {
			t.Errorf("no-patented-codecs.yml does not empty %s", s)
		}
	}
}
