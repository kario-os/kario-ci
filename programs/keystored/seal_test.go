package keystored

import (
	"encoding/base64"
	"testing"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// An app's sealed data over keystored.sock, as the Shell asks for it: the
// refusals' texts reach the caller as they are, so apps tell a cleared key
// (an uninstall, unlocking the device) from a value not theirs.
func TestAppSealOverTheSocket(t *testing.T) {
	k := startKeystored(t, t.TempDir(), "")
	const app = "com.example.chat"
	seal := func(id, data string) string {
		t.Helper()
		var r ui.SealRes
		if err := k.call(svc.KeySeal, map[string]string{"app": id, "purpose": "token", "data": base64.StdEncoding.EncodeToString([]byte(data))}, &r); err != nil {
			t.Fatalf("seal: %v\n%s", err, k.log.String())
		}
		return r.Sealed
	}
	unseal := func(id, sealed string) (string, error) {
		t.Helper()
		var r ui.UnsealRes
		if err := k.call(svc.KeyUnseal, map[string]string{"app": id, "purpose": "token", "sealed": sealed}, &r); err != nil {
			return "", err
		}
		plain, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		return string(plain), nil
	}
	refused := func(what, id, sealed, want string) {
		t.Helper()
		if got, err := unseal(id, sealed); err == nil || err.Error() != want {
			t.Fatalf("%s: %q %v, want %q", what, got, err, want)
		}
	}

	sealed := seal(app, "token-1")
	if got, err := unseal(app, sealed); err != nil || got != "token-1" {
		t.Fatalf("unseal: %q %v", got, err)
	}
	refused("another app", "com.example.other", sealed, ui.ErrSealInvalid)
	if err := k.call(svc.KeySeal, map[string]string{"app": app, "purpose": "token", "data": "!!"}, nil); err == nil {
		t.Error("data that is not base64 sealed")
	}
	if err := k.call(svc.KeyForget, map[string]string{"app": app}, nil); err != nil {
		t.Fatal(err)
	}
	refused("after an uninstall", app, sealed, ui.ErrSealGone)
	again := seal(app, "token-2")
	if err := k.call(svc.KeySetUnlocked, map[string]bool{"on": true}, nil); err != nil {
		t.Fatal(err)
	}
	refused("after unlocking the device", app, again, ui.ErrSealGone)
}
