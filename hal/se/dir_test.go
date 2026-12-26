package se

import (
	"bytes"
	"slices"
	"testing"
)

func TestDirAIDsAreThePackages(t *testing.T) {
	if !bytes.HasPrefix(ciaApp, ciaAID) {
		t.Fatal("the tests' ISO/IEC 7816-15 AID is not one by the package")
	}
}

// EF_DIR's records give their templates' AIDs in order, whatever else a
// template holds and whatever fills a record, and a PKCS#15
// application's path from the MF (the MF's file ID put first when it
// lacks it); another application's path is let be. A record that does
// not read is refused, not read in part.
func TestDirAIDs(t *testing.T) {
	fill := bytes.Repeat([]byte{0xFF}, 8)
	records := [][]byte{
		append(der([]byte{0x61}, der([]byte{0x4F}, usimApp), der([]byte{0x50}, []byte("USIM")), der([]byte{0x51}, []byte{0x7F})), fill...),
		bytes.Repeat([]byte{0xFF}, 32),
		slices.Concat([]byte{0x00, 0x00}, der([]byte{0x61}, der([]byte{0x4F}, ciaApp), der([]byte{0x50}, []byte("PKCS#15")),
			der([]byte{0x51}, []byte{0x3F, 0x00, 0x50, 0x15}), der([]byte{0x73}, der([]byte{0x30}))), []byte{0xFF},
			der([]byte{0x61}, der([]byte{0x5F, 0x50}, []byte("http://kario.example")), der([]byte{0x4F}, PKCS15AID)), fill),
		{},
		dirTemplateAt(gpacApp, "", []byte{0x7F, 0x10, 0x50, 0x15}),
	}
	apps, err := dirApps(records)
	want := []dirApp{{aid: usimApp}, {aid: ciaApp, df: []byte{0x3F, 0x00, 0x50, 0x15}}, {aid: PKCS15AID}, {aid: gpacApp, df: []byte{0x3F, 0x00, 0x7F, 0x10, 0x50, 0x15}}}
	if err != nil || !slices.EqualFunc(apps, want, func(a, b dirApp) bool { return bytes.Equal(a.aid, b.aid) && bytes.Equal(a.df, b.df) }) {
		t.Fatalf("EF_DIR's applications: %X, %v", apps, err)
	}
	for name, r := range map[string][]byte{
		"no AID":                     der([]byte{0x61}, der([]byte{0x50}, []byte("USIM"))),
		"two AIDs":                   der([]byte{0x61}, der([]byte{0x4F}, usimApp), der([]byte{0x4F}, ciaApp)),
		"an AID of 4 bytes":          dirTemplate(usimApp[:4], ""),
		"an AID of 17 bytes":         dirTemplate(make([]byte, 17), ""),
		"cut short":                  dirTemplate(usimApp, "USIM")[:10],
		"a label cut short":          der([]byte{0x61}, der([]byte{0x4F}, usimApp), []byte{0x50, 0x05, 'U'}),
		"not a template":             der([]byte{0x62}, der([]byte{0x4F}, usimApp)),
		"a byte 80 between them":     slices.Concat(dirTemplate(usimApp, ""), []byte{0x80}, dirTemplate(ciaApp, "")),
		"a template after U+FFFD":    slices.Concat([]byte{0xEF, 0xBF, 0xBD}, dirTemplate(ciaApp, "")),
		"a length past the template": {0x61, 0x81},
		"a path without an AID":      der([]byte{0x61}, der([]byte{0x51}, []byte{0x3F, 0x00, 0x50, 0x15})),
		"a path of 3 bytes":          dirTemplateAt(PKCS15AID, "", []byte{0x3F, 0x00, 0x50}),
		"an empty path":              dirTemplateAt(PKCS15AID, "", nil),
		"a path of 10 bytes":         dirTemplateAt(ciaApp, "", []byte{0x3F, 0x00, 0x50, 0x15, 1, 2, 3, 4, 5, 6}),
		"two paths":                  der([]byte{0x61}, der([]byte{0x4F}, PKCS15AID), der([]byte{0x51}, []byte{0x50, 0x15}), der([]byte{0x51}, []byte{0x50, 0x15})),
	} {
		if apps, err := dirApps([][]byte{dirTemplate(ciaApp, ""), r}); err == nil {
			t.Fatalf("%s: % X read as %X", name, r, apps)
		}
	}
}
