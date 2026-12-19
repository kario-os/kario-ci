package videopages

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func get(t *testing.T, h http.Handler, url string, header ...string) (*http.Response, []byte) {
	t.Helper()
	r := httptest.NewRequest("GET", url, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	res := w.Result()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func clip(t *testing.T, name string) []byte {
	t.Helper()
	b, err := clips.ReadFile("clips/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPages(t *testing.T) {
	h := Handler()
	res, b := get(t, h, "/")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("/: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	ref := regexp.MustCompile(`\.\./clip/([\w.-]+)`)
	for p, kind := range map[string]string{"bilibili": "MP4", "dash": "MSE", "hls": "HLS"} {
		if !bytes.Contains(b, []byte(`<a href="`+p+`/">`)) {
			t.Errorf("the index has no link to %s/", p)
		}
		res, page := get(t, h, "/"+p+"/")
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("/%s/: %d %s", p, res.StatusCode, res.Header.Get("Content-Type"))
		}
		// The title the tests wait for comes from the script, not the
		// page as it loads: "<kind> ready" before it can play is a tap
		// too early.
		if !bytes.Contains(page, []byte("<title>"+kind+" page</title>")) || !bytes.Contains(page, []byte(`document.title = "`+kind+` "`)) {
			t.Errorf("/%s/ is not titled %q", p, kind)
		}
		if bytes.Contains(page, []byte("{{")) {
			t.Errorf("/%s/ has a placeholder left", p)
		}
		for _, m := range ref.FindAllSubmatch(page, -1) {
			if res, _ := get(t, h, path.Join("/"+p, string(m[0]))); res.StatusCode != 200 {
				t.Errorf("/%s/ refers to %s: %d", p, m[0], res.StatusCode)
			}
		}
	}
	for _, url := range []string{"/other/", "/clip/make.sh", "/clip/none.mp4", "/clip/"} {
		if res, _ := get(t, h, url); res.StatusCode != 404 {
			t.Errorf("%s: %d, want 404", url, res.StatusCode)
		}
	}
}

func TestClips(t *testing.T) {
	h := Handler()
	files, err := clips.ReadDir("clips")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 9 {
		t.Fatalf("%d clips", len(files))
	}
	for _, f := range files {
		b := clip(t, f.Name())
		// scripts/binary-check.py's limit for a committed file.
		if len(b) >= 512<<10 {
			t.Errorf("%s: %d bytes", f.Name(), len(b))
		}
		res, got := get(t, h, "/clip/"+f.Name())
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != types[path.Ext(f.Name())] || !bytes.Equal(got, b) {
			t.Errorf("%s: %d %q, %d bytes", f.Name(), res.StatusCode, res.Header.Get("Content-Type"), len(got))
		}
		res, got = get(t, h, "/clip/"+f.Name(), "Range", "bytes=1-")
		if res.StatusCode != 206 || !bytes.Equal(got, b[1:]) || res.Header.Get("Content-Range") != "bytes 1-"+strconv.Itoa(len(b)-1)+"/"+strconv.Itoa(len(b)) {
			t.Errorf("%s from byte 1: %d %q", f.Name(), res.StatusCode, res.Header.Get("Content-Range"))
		}
	}
}

// box is the content of the first box named name in b: the clips' index
// is at their start (faststart, or the DASH files' initialization), before
// any coded data that could hold the name by chance.
func box(t *testing.T, b []byte, name string) []byte {
	t.Helper()
	i := bytes.Index(b, []byte(name))
	if i < 4 {
		t.Fatalf("no %s box", name)
	}
	n := int(binary.BigEndian.Uint32(b[i-4:]))
	if n < 8 || i-4+n > len(b) {
		t.Fatalf("%s box of %d bytes", name, n)
	}
	return b[i+4 : i-4+n]
}

// aacObjectType is the audio object type of the AudioSpecificConfig in an
// esds box (ISO/IEC 14496-1's descriptors: ES, DecoderConfig,
// DecoderSpecificInfo); 2 is AAC-LC.
func aacObjectType(t *testing.T, esds []byte) int {
	t.Helper()
	d := esds[4:]
	for len(d) > 2 {
		tag, n, i := d[0], 0, 1
		for ; i < len(d); i++ {
			n = n<<7 | int(d[i]&0x7f)
			if d[i]&0x80 == 0 {
				break
			}
		}
		body := d[i+1:]
		switch tag {
		case 3: // ES_ID, flags (no optional fields in FFmpeg's)
			d = body[3:]
		case 4: // object type, stream type, buffer size, bitrates
			if body[0] != 0x40 {
				t.Fatalf("object type %#x, not MPEG-4 audio", body[0])
			}
			d = body[13:]
		case 5:
			return int(body[0] >> 3)
		default:
			d = body[n:]
		}
	}
	t.Fatal("no AudioSpecificConfig")
	return 0
}

func TestCodecs(t *testing.T) {
	avc := func(name string, profile byte) {
		if c := box(t, clip(t, name), "avcC"); c[1] != profile {
			t.Errorf("%s: H.264 profile %d, want %d", name, c[1], profile)
		}
	}
	aac := func(name string) {
		if ot := aacObjectType(t, box(t, clip(t, name), "esds")); ot != 2 {
			t.Errorf("%s: AAC object type %d, want 2 (LC)", name, ot)
		}
	}
	// The pages ask the browser for their clips' codecs: the H.264's
	// profile, constraints and level (its SPS's first bytes, which avcC
	// repeats) with AAC-LC.
	asks := func(page, name string, sps []byte) {
		codecs := fmt.Sprintf(`codecs="avc1.%02X%02X%02X, mp4a.40.2"`, sps[0], sps[1], sps[2])
		if !strings.Contains(page, codecs) {
			t.Errorf("the page of %s does not ask for %s", name, codecs)
		}
	}
	// bilibili's: H.264 High and AAC-LC.
	avc("bilibili-1-16.mp4", 100)
	aac("bilibili-1-16.mp4")
	aac("tone660.m4a")
	asks(bilibili, "bilibili-1-16.mp4", box(t, clip(t, "bilibili-1-16.mp4"), "avcC")[1:4])
	// HLS: H.264 Main in its segments' SPS.
	for _, name := range hlsSegments(t) {
		b := clip(t, name)
		i := bytes.Index(b, []byte{0, 0, 1, 0x67})
		if i < 0 || b[i+4] != 77 {
			t.Errorf("%s: no SPS of H.264 Main", name)
			continue
		}
		asks(hls, name, b[i+4:i+7])
	}
	codecs := map[string]bool{}
	for _, r := range dashReps(t) {
		codecs[r.codecs[:4]] = true
		b := clip(t, r.file)
		switch r.codecs[:4] {
		case "hvc1":
			if c := box(t, b, "hvcC"); c[1]&0x1f != 1 {
				t.Errorf("%s: HEVC profile %d, want 1 (Main)", r.file, c[1]&0x1f)
			}
		case "avc1":
			avc(r.file, 100)
		case "mp4a":
			aac(r.file)
		}
	}
	if len(codecs) != 3 || !codecs["hvc1"] || !codecs["avc1"] || !codecs["mp4a"] {
		t.Errorf("the MPD's codecs: %v", codecs)
	}
}

type dashRep struct {
	mime, codecs, file string
	initEnd            int
}

// dashReps reads dash.mpd as the DASH page does: each representation's
// type (its own or its set's), its file and its initialization's range.
func dashReps(t *testing.T) []dashRep {
	t.Helper()
	var mpd struct {
		Sets []struct {
			Mime   string `xml:"mimeType,attr"`
			Codecs string `xml:"codecs,attr"`
			Reps   []struct {
				Mime    string `xml:"mimeType,attr"`
				Codecs  string `xml:"codecs,attr"`
				BaseURL string `xml:"BaseURL"`
				Init    []struct {
					Range string `xml:"range,attr"`
				} `xml:"SegmentList>Initialization"`
			} `xml:"Representation"`
		} `xml:"Period>AdaptationSet"`
	}
	if err := xml.Unmarshal(clip(t, "dash.mpd"), &mpd); err != nil {
		t.Fatal(err)
	}
	var reps []dashRep
	for _, s := range mpd.Sets {
		for _, r := range s.Reps {
			d := dashRep{mime: r.Mime, codecs: r.Codecs, file: r.BaseURL}
			if d.mime == "" {
				d.mime = s.Mime
			}
			if d.codecs == "" {
				d.codecs = s.Codecs
			}
			if len(r.Init) != 1 || !strings.HasPrefix(r.Init[0].Range, "0-") {
				t.Fatalf("%s: initialization %v", d.file, r.Init)
			}
			d.initEnd, _ = strconv.Atoi(strings.TrimPrefix(r.Init[0].Range, "0-"))
			reps = append(reps, d)
		}
	}
	if len(mpd.Sets) != 2 || len(reps) != 3 {
		t.Fatalf("%d adaptation sets, %d representations", len(mpd.Sets), len(reps))
	}
	return reps
}

// TestDASH: the DASH page appends each file's initialization and then the
// rest, so the initialization must end where the boxes after the movie's
// (moov) begin, and the rest be fragments.
func TestDASH(t *testing.T) {
	for _, r := range dashReps(t) {
		b := clip(t, r.file)
		if !strings.HasPrefix(r.mime, "video/mp4") && !strings.HasPrefix(r.mime, "audio/mp4") || len(r.codecs) < 4 {
			t.Errorf("%s: %s; codecs=%q", r.file, r.mime, r.codecs)
		}
		var names []string
		at, initEnd := 0, -1
		for at+8 <= len(b) {
			n := int(binary.BigEndian.Uint32(b[at:]))
			if n < 8 || at+n > len(b) {
				t.Fatalf("%s: a box of %d bytes at %d", r.file, n, at)
			}
			names = append(names, string(b[at+4:at+8]))
			if string(b[at+4:at+8]) == "moov" {
				initEnd = at + n - 1
			}
			at += n
		}
		if at != len(b) || r.initEnd != initEnd {
			t.Errorf("%s: the initialization ends at %d, the movie's box at %d (%d of %d bytes in boxes)", r.file, r.initEnd, initEnd, at, len(b))
		}
		if s := strings.Join(names, " "); !strings.HasPrefix(s, "ftyp moov ") || !strings.Contains(s, "moof mdat") {
			t.Errorf("%s: boxes %s", r.file, s)
		}
	}
}

// hlsSegments are hls.m3u8's segments, a whole playlist's.
func hlsSegments(t *testing.T) []string {
	t.Helper()
	m := string(clip(t, "hls.m3u8"))
	if !strings.HasPrefix(m, "#EXTM3U\n") || !strings.Contains(m, "#EXT-X-ENDLIST") {
		t.Fatalf("hls.m3u8:\n%s", m)
	}
	var segs []string
	for _, l := range strings.Split(m, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			segs = append(segs, l)
		}
	}
	if len(segs) < 2 {
		t.Fatalf("%d segments", len(segs))
	}
	return segs
}

// TestHLS: the segments are .m2ts (the repository's checks read .ts as
// TypeScript) and MPEG-TS, 188-byte packets each with its sync byte.
func TestHLS(t *testing.T) {
	for _, s := range hlsSegments(t) {
		if path.Ext(s) != ".m2ts" {
			t.Errorf("segment %s", s)
			continue
		}
		b := clip(t, s)
		if len(b) == 0 || len(b)%188 != 0 {
			t.Errorf("%s: %d bytes", s, len(b))
		}
		for i := 0; i < len(b); i += 188 {
			if b[i] != 0x47 {
				t.Errorf("%s: no sync byte at %d", s, i)
				break
			}
		}
	}
}
