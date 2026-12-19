package keystore

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// No code of the store's outside the software backend makes, reads or
// uses a private key, the device seed, a MAC key (the AuthTokens') or a
// data class's master key: what it would do there, a TEE's store would do
// with keys outside the TEE. The development certifier's roots and the
// factory CA are the certifier's stand-ins, not the device's keys.
func TestNoKeyMaterialOutsideTheBackend(t *testing.T) {
	forbidden := map[string][]string{
		"ed25519":   {"Sign", "NewKeyFromSeed", "GenerateKey"},
		"gm":        {"Sign", "GenerateKey", "NewPrivateKey"},
		"ecdsa":     {"Sign", "SignASN1", "GenerateKey", "ParseRawPrivateKey"},
		"push":      {"KeyFile", "NewKeyFile", "ReadKey", "Open"},
		"ecdh":      nil,
		"aes":       {"NewCipher"},
		"pbkdf2":    {"Key"},
		"hmac":      {"New"},
		"hkdf":      nil,
		"datacrypt": {"KeyIdentifier"},
	}
	funcs := []string{"loadOrCreateKey", "loadOrCreateSM2", "loadOrCreateP256", "loadOrCreateSeed", "signP256", "hashPIN"}
	methods := []string{"Seed", "AddKey", "unwrapData", "dataKEK"}
	standIns := []string{"LoadCA", "SignDeviceCert", "SignDeviceCertSM2", "SignDeviceCertSecurity", "SignDeviceCertSM2Security", "certifyHere", "loadOrCreateKey", "loadOrCreateSM2"}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "software.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && slices.Contains(standIns, fn.Name.Name) {
				continue
			}
			ast.Inspect(d, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if x, ok := n.X.(*ast.Ident); ok {
						if names, ok := forbidden[x.Name]; ok && (names == nil || slices.Contains(names, n.Sel.Name)) {
							t.Errorf("%s: %s.%s outside the backend", fset.Position(n.Pos()), x.Name, n.Sel.Name)
						}
					}
					if slices.Contains(methods, n.Sel.Name) {
						t.Errorf("%s: .%s outside the backend", fset.Position(n.Pos()), n.Sel.Name)
					}
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok && slices.Contains(funcs, id.Name) {
						t.Errorf("%s: %s outside the backend", fset.Position(n.Pos()), id.Name)
					}
				}
				return true
			})
		}
	}
}
