package testmedia

import (
	"embed"
	"fmt"
	"strings"
)

// The album's test photos (pictures/, 40-testing.md §16): HEIC and AVIF
// files as phones write them, which the selftest puts in the album
// (photo-sample). Unlike the clips they are kept in git, a few KB each:
// made once by TestPictures -update from imgfmttest's Quadrants with the
// computer's ffmpeg (libx265, libaom-av1), since no image has an HEVC or
// AV1 encoder to make them.

//go:embed pictures/*.heic pictures/*.avif
var pictures embed.FS

// RGB is a colour of a test photo.
type RGB [3]uint8

// The colours of imgfmttest.Quadrants, clockwise from its top left.
var (
	Red   = RGB{230, 20, 20}
	Green = RGB{20, 200, 20}
	Blue  = RGB{20, 20, 230}
	White = RGB{255, 255, 255}
)

// Picture is a test photo.
type Picture struct {
	// Name is its file's in pictures/.
	Name string
	// Format is what a test says of it.
	Format string
	// Codec is its coded images' as ffprobe names it (hevc, av1): the
	// decoder phone-mediad runs for it, which the image may lack
	// (codecs.Decodes).
	Codec string
	// W and H are its sides upright, as the album takes it.
	W, H int
	// Corners are its colours upright at its quarter points, clockwise
	// from the top left: a photo laid out, turned or mirrored wrong shows.
	Corners [4]RGB
	// Damaged: cut short in its coded data, as a transfer broken off
	// leaves it: the album refuses it.
	Damaged bool
	// Mime is the type a web server gives it.
	Mime string
	// NoWeb: the web view does not show it (HEIC: WPE WebKit has no HEIF
	// decoder), so the web formats page leaves it out.
	NoWeb bool
}

// Pictures are the test photos.
var Pictures = []Picture{
	{Name: "grid.heic", Format: "HEIC: a 3 x 2 grid of 64 x 64 HEVC tiles cropped to 190 x 126 and turned upright by irot, as an iPhone writes",
		Codec: "hevc", W: 126, H: 190, Corners: [4]RGB{Green, Blue, White, Red}, Mime: "image/heic", NoWeb: true},
	{Name: "photo.avif", Format: "AVIF: one AV1 picture of 160 x 120", Codec: "av1", W: 160, H: 120, Corners: [4]RGB{Red, Green, Blue, White},
		Mime: "image/avif"},
	{Name: "damaged.heic", Format: "HEIC: grid.heic cut short in its coded data", Codec: "hevc", Damaged: true, Mime: "image/heic", NoWeb: true},
}

// PictureFile is the file of the test photo name.
func PictureFile(name string) ([]byte, error) { return pictures.ReadFile("pictures/" + name) }

// CornerSlack is how far a channel of a decoded corner may be from the
// colour coded: HEVC and AV1 are lossy, their colour at half resolution.
const CornerSlack = 48

// Quarters are the quarter points of a w × h picture, clockwise from its
// top left: where Shows looks for the corners' colours.
func Quarters(w, h int) [4][2]int {
	return [4][2]int{{w / 4, h / 4}, {3 * w / 4, h / 4}, {3 * w / 4, 3 * h / 4}, {w / 4, 3 * h / 4}}
}

// Shows says whether the w × h picture whose pixel at x, y is at shows p
// turned clockwise by turn quarter turns (the full view's, its middle
// square for a thumbnail): each quarter point its corner's colour.
func (p Picture) Shows(w, h, turn int, at func(x, y int) RGB) error {
	var got [4]RGB
	var bad []string
	for i, pt := range Quarters(w, h) {
		got[i] = at(pt[0], pt[1])
		want := p.Corners[((i-turn)%4+4)%4]
		for c := range want {
			if d := int(got[i][c]) - int(want[c]); d > CornerSlack || d < -CornerSlack {
				bad = append(bad, fmt.Sprintf("(%d, %d) is %v, want %v", pt[0], pt[1], got[i], want))
				break
			}
		}
	}
	switch {
	case len(bad) == 0:
		return nil
	case got[0] == got[1] && got[1] == got[2] && got[2] == got[3]:
		return fmt.Errorf("%s: %d x %d, blank (%v)", p.Name, w, h, got[0])
	}
	return fmt.Errorf("%s: %d x %d: %s", p.Name, w, h, strings.Join(bad, "; "))
}

// PictureByName is the test photo name, false where there is none.
func PictureByName(name string) (Picture, bool) {
	for _, p := range Pictures {
		if p.Name == name {
			return p, true
		}
	}
	return Picture{}, false
}
