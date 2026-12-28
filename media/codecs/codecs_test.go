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
		{"patented: h264 hevc mpeg4 h263 aac ac3 eac3 amrnb amrwb\npatented-encoders: amrnb\n", Patented, true},
		{"patented: \npatented-encoders: \n", nil, true},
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

// TestParseEncoders: the second line lists the patented encoders; an
// image's text from before it lists none, and what is not phone-codecs'
// text says nothing.
func TestParseEncoders(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
		ok   bool
	}{
		{"patented: h264 amrnb\npatented-encoders: amrnb\n", []string{"amrnb"}, true},
		{"patented: \npatented-encoders: \n", nil, true},
		{"patented: h264 amrnb\n", nil, true},
		{"patented-encoders: amrnb\n", nil, false},
		{"", nil, false},
	} {
		got, ok := ParseEncoders(c.text)
		if ok != c.ok || !slices.Equal(got, c.want) {
			t.Errorf("ParseEncoders(%q) = %q, %v; want %q, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestEncodes(t *testing.T) {
	for _, c := range []struct {
		codec string
		list  []string
		ok    bool
		want  bool
	}{
		{"amrnb", PatentedEncoders, true, true},
		{"amr_nb", PatentedEncoders, true, true},
		{"amrnb", nil, true, false},
		{"amrnb", nil, false, true},
		{"amrwb", PatentedEncoders, true, false},
		{"aac", []string{"aac"}, true, false},
	} {
		if got := encodes(c.codec, c.list, c.ok); got != c.want {
			t.Errorf("encodes(%s, %q, %v) = %v", c.codec, c.list, c.ok, got)
		}
	}
	undo := PretendEncoders(nil)
	if Encodes(AMRNB) {
		t.Error("an image without the patented encoders records AMR-NB")
	}
	undo()
	defer PretendEncoders(PatentedEncoders)()
	if !Encodes(AMRNB) {
		t.Error("an image with them does not")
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
		{"midi", none, true, true},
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
// FFmpeg, PatentedEncoders the encoders phone-patented installs, the phone
// section has Synthesized's synthesizer, phone-codecs writes the image's
// lists, and the switch empties them with the web view's patented decoders.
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
	if !strings.Contains(section("phone"), `PHONE_IMAGE_PACKAGES += "phone-midi"`) || !slices.Equal(Synthesized, []string{"midi"}) {
		t.Errorf("the phone section has no phone-midi for Synthesized %q", Synthesized)
	}
	patented := section("phone-patented")
	if got := decoders(patented); !slices.Equal(got, Patented) {
		t.Errorf("phone-patented's decoders %q, want Patented %q", got, Patented)
	}
	m := regexp.MustCompile(`(?m)^    PHONE_PATENTED_CODECS = "([^"]*)"$`).FindStringSubmatch(patented)
	if m == nil || !slices.Equal(strings.Fields(m[1]), Patented) {
		t.Errorf("phone-patented's PHONE_PATENTED_CODECS %q, want %q", m, Patented)
	}
	m = regexp.MustCompile(`(?m)^    PHONE_PATENTED_ENCODERS = "([^"]*)"$`).FindStringSubmatch(patented)
	if m == nil || !slices.Equal(strings.Fields(m[1]), PatentedEncoders) {
		t.Errorf("phone-patented's PHONE_PATENTED_ENCODERS %q, want %q", m, PatentedEncoders)
	}
	if !regexp.MustCompile(`(?m)^    PHONE_IMAGE_PACKAGES \+= "phone-amrenc"$`).MatchString(patented) {
		t.Error("phone-patented does not install phone-amrenc, AMR-NB's encoder")
	}
	if regexp.MustCompile(`phone-amrenc|opencore`).MatchString(section("phone")) {
		t.Error("the phone section has AMR-NB's encoder, which the switch does not take out")
	}
	bb := read("yocto/meta-phone/recipes-phone/phone-codecs/phone-codecs_0.1.bb")
	if !strings.Contains(bb, `printf 'patented: %s\npatented-encoders: %s\n' "${PHONE_PATENTED_CODECS}" "${PHONE_PATENTED_ENCODERS}" > ${D}${datadir}/phone/codecs`) || File != "/usr/share/phone/codecs" {
		t.Errorf("phone-codecs does not write %s", File)
	}
	sw := read("yocto/kas/no-patented-codecs.yml")
	for _, s := range []string{"phone-patented", "zz-web-video-patented"} {
		if !regexp.MustCompile(`(?m)^  ` + s + `: ""$`).MatchString(sw) {
			t.Errorf("no-patented-codecs.yml does not empty %s", s)
		}
	}
}
