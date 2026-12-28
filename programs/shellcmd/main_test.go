package shellcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// phone-shell --service-call, the emulator's servicepaths test's one call
// as another user: the answer, the service's refusal, a socket that does
// not open, each told apart.
func TestServiceCall(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "x.sock")
	go func() {
		_ = wire.Serve(sock, func(method string, params json.RawMessage) (any, error) {
			if method == "echo" {
				return params, nil
			}
			return nil, errors.New(method + ": refused")
		})
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		sock string
		args []string
		rc   int
		out  string
	}{
		{sock, []string{"echo", `{"app": "phone.pushd"}`}, 0, `{"app":"phone.pushd"}` + "\n"},
		{sock, []string{"echo"}, 0, "null\n"},
		{sock, []string{"sign", `{}`}, 1, "error: sign: refused\n"},
		{filepath.Join(t.TempDir(), "none.sock"), []string{"echo"}, 1, "not connected: "},
		{sock, []string{"echo", "{"}, 2, "not JSON: {\n"},
		{sock, nil, 2, "phone-shell --service-call <socket> <method> [<parameters as JSON>]\n"},
	} {
		var out bytes.Buffer
		if rc := callService(tc.sock, tc.args, &out); rc != tc.rc || !strings.HasPrefix(out.String(), tc.out) {
			t.Errorf("%v: %d %q, want %d %q", tc.args, rc, out.String(), tc.rc, tc.out)
		}
	}
}

// An emulator's PNGs reach the host as console files, every line numbered
// and summed as the image's console-file does it (whose output on the same
// base64 lines this is), so the host can take out a kernel line printed
// inside one and tell a damaged line from a sound one. A flip's outer
// display comes beside its snapshot, as the renderer wrote it; a snapshot
// without one has none.
func TestSnapshotsAreConsoleFiles(t *testing.T) {
	dir := t.TempDir()
	raw := make([]byte, 100)
	for i := range raw {
		raw[i] = byte(i)
	}
	for name, b := range map[string][]byte{"07-x.png": raw, "07-x.outer.pbm": []byte("P4\n2 1\n\x80"), "09-bar.png": raw[:3]} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	printSnapshots(&out, dir, "07-x,08-gone,09-bar")
	want := "PHONE-FILE 07-x.png 1 af171929 AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISIjJCUmJygpKissLS4vMDEyMzQ1Njc4\n" +
		"PHONE-FILE 07-x.png 2 32c4130d OTo7PD0+P0BBQkNERUZHSElKS0xNTk9QUVJTVFVWV1hZWltcXV5fYGFiYw==\n" +
		"PHONE-FILE-END 07-x.png 2 0f782c49 base64\n" +
		"PHONE-FILE 07-x.outer.pbm 1 18fe03d5 UDQKMiAxCoA=\n" +
		"PHONE-FILE-END 07-x.outer.pbm 1 1cdd03df base64\n" +
		"PHONE-PNG-MISSING 08-gone: open " + filepath.Join(dir, "08-gone.png") + ": no such file or directory\n" +
		"PHONE-FILE 09-bar.png 1 0298010b AAEC\n" +
		"PHONE-FILE-END 09-bar.png 1 03ad0115 base64\n"
	if out.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", out.String(), want)
	}
}

// The Shell's own telephonyd drives the phone's modem when the Shell runs a
// phone by itself (the chroot on Nura); scripts and the developer machine
// keep the simulated baseband.
func TestPrivateTelephonyFollowsTheSKU(t *testing.T) {
	phone := shell.SKU{ID: "oneplus-fajita-t9", Modem: "modemmanager"}
	for _, tc := range []struct {
		sku      shell.SKU
		headless bool
		want     string
	}{
		{phone, false, "modemmanager"},
		{phone, true, ""},
		{shell.SKU{Modem: "modemmanager"}, false, ""},
		{shell.SKU{ID: "qemu-t9", Modem: "sim"}, false, "sim"},
		{shell.SKU{}, false, ""},
	} {
		if got := privateModem(tc.sku, tc.headless); got != tc.want {
			t.Errorf("privateModem(%+v, headless %v) = %q, want %q", tc.sku, tc.headless, got, tc.want)
		}
	}
	if got := strings.Join(telephonydArgs("/r", "/s", "modemmanager"), " "); got != "--run-dir /r --state-dir /s --modem modemmanager" {
		t.Errorf("args %q", got)
	}
	if got := strings.Join(telephonydArgs("/r", "/s", ""), " "); got != "--run-dir /r --state-dir /s" {
		t.Errorf("args without a modem %q", got)
	}
}

// The Shell's own audiod plays to the PCM the image's SKU names (the 6T's
// speaker, whose path its UCM profile routes) and sets the card up as the
// whole phone's audiod does, from the same board values (sku.json's audio,
// not a chroot's set-up): for media always, for calls only with the SKU's
// own modem (not the scripts' simulated baseband); without a PCM, or a SKU
// simulated on the developer machine, it finds the card itself. Before,
// it only played to the PCM and the card stayed as something else left it.
func TestPrivateAudioFollowsTheSKU(t *testing.T) {
	audio := shell.SKUAudio{PCM: "plughw:0,2", Card: "hw:0", Verb: "HiFi", Device: "Speaker", CallVerb: "Voice Call",
		Earpiece: "Earpiece", EarpiecePCM: "plughw:0,0", CallSpeaker: "Speaker1", CallSpeakerPCM: "plughw:0,2", CallMic: "Mic"}
	phone := shell.SKU{ID: "oneplus-fajita-t9", Modem: "modemmanager", Audio: audio}
	media := "--sink alsa:plughw:0,2 --ucm-card hw:0 --ucm-verb HiFi --ucm-device Speaker"
	calls := media + " --ucm-call-verb Voice Call --ucm-earpiece Earpiece --ucm-earpiece-pcm plughw:0,0" +
		" --ucm-speaker Speaker1 --ucm-speaker-pcm plughw:0,2 --ucm-mic Mic"
	noUCM := phone
	noUCM.Audio = shell.SKUAudio{PCM: "plughw:0,2"}
	for _, tc := range []struct {
		sku      shell.SKU
		headless bool
		want     string
	}{
		{phone, false, calls},
		{phone, true, media + " --sim-outputs --sim-mic --sim-speech"},
		{shell.SKU{ID: phone.ID, Audio: audio}, false, media},
		{noUCM, false, "--sink alsa:plughw:0,2"},
		{shell.SKU{Audio: audio}, false, "--sink auto"},
		{shell.SKU{ID: "qemu-t9"}, false, "--sink auto"},
		{shell.SKU{}, true, "--sink auto --sim-outputs --sim-mic --sim-speech"},
	} {
		if got := strings.Join(privateAudio(tc.sku, tc.headless), " "); got != tc.want {
			t.Errorf("privateAudio(%+v, headless %v) = %q, want %q", tc.sku, tc.headless, got, tc.want)
		}
	}
	raw := `{"id": "oneplus-fajita-t9", "device": "bar-t9", "audio": {"pcm": "plughw:0,2", "card": "hw:0", "verb": "HiFi", "device": "Speaker", "call_mic": "Mic"}}`
	path := filepath.Join(t.TempDir(), "sku.json")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	sku, err := shell.LoadSKUFile(path)
	if err != nil || sku.Audio != (shell.SKUAudio{PCM: "plughw:0,2", Card: "hw:0", Verb: "HiFi", Device: "Speaker", CallMic: "Mic"}) {
		t.Fatalf("%+v %v", sku.Audio, err)
	}
}

// A selftest that compares snapshots seeds what apps draw at random and
// takes the same photo every time; other runs do neither.
func TestComparedRunHoldsStill(t *testing.T) {
	seed := ui.EnvTestSeed + "=" + strconv.Itoa(ui.TestSeed)
	if env := appEnv(t.TempDir(), 1, true); !slices.Contains(env, seed) {
		t.Errorf("compared run's apps get %q", env)
	}
	if env := strings.Join(appEnv(t.TempDir(), 1, false), " "); strings.Contains(env, ui.EnvTestSeed) {
		t.Errorf("other runs' apps get %q", env)
	}
	if got := strings.Join(mediadArgs("/r", true, 1), " "); got != "--run-dir /r --test-codes --test-stills" {
		t.Errorf("compared run's mediad %q", got)
	}
	if got := strings.Join(mediadArgs("/r", false, 1), " "); got != "--run-dir /r --test-codes" {
		t.Errorf("other runs' mediad %q", got)
	}
	if got := strings.Join(mediadArgs("/r", false, 3), " "); got != "--run-dir /r --test-codes --timeout-scale 3" {
		t.Errorf("a scaled run's mediad %q", got)
	}
}

// The Shell loads app manifests beside the system's from the compatibility
// probe's directory in a --cts run and from each --extra-apps directory
// (the device's switching run, its sample sites), in that order.
func TestAppsDirs(t *testing.T) {
	if got := appsDirs("", "/usr", nil); len(got) != 0 {
		t.Errorf("no --cts, no --extra-apps: %q", got)
	}
	if got := appsDirs("", "/usr", []string{"/usr/share/phone/examples/websites"}); !slices.Equal(got, []string{"/usr/share/phone/examples/websites"}) {
		t.Errorf("--extra-apps: %q", got)
	}
	want := []string{"/usr/share/phone/cts", "/a", "/b"}
	if got := appsDirs("/tmp/cts.json", "/usr", []string{"/a", "/b"}); !slices.Equal(got, want) {
		t.Errorf("--cts and two --extra-apps: %q, want %q", got, want)
	}
}

// A failed selftest on the emulator hands its logs to the host over the
// console: the end of each in whole lines, the Shell's first and longest,
// then the latest written, until the total.
func TestKeepLogs(t *testing.T) {
	run, out := t.TempDir(), t.TempDir()
	lines := func(prefix string, size int) []byte {
		var b []byte
		for i := 0; len(b) < size; i++ {
			b = append(b, fmt.Sprintf("%s line %d %s\n", prefix, i, strings.Repeat("x", 60))...)
		}
		return b
	}
	write := func(name string, raw []byte, age time.Duration) {
		p := filepath.Join(run, name)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	shellLog := lines("shell", 3*keepShellLog)
	write("shell.log", shellLog, time.Hour)
	write("phone-chatsrv.log", lines("chatsrv", 100), time.Minute)
	write("com.example.chat.log", lines("chat", 2*keepLog), time.Second)
	write("empty.log", nil, 0)
	write("notes.txt", []byte("not a log\n"), 0)
	for i := range 20 {
		write(fmt.Sprintf("old-%02d.log", i), lines("old", keepLog), time.Duration(i+2)*time.Hour)
	}
	if err := keepLogs(run, filepath.Join(out, "logs")); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join(out, "logs", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	got := read("shell.log")
	if len(got) > keepShellLog || len(got) < keepShellLog-100 || !bytes.HasSuffix(shellLog, got) || !bytes.HasPrefix(got, []byte("shell line ")) {
		t.Errorf("shell.log kept %d bytes from %.20q: want the end of it, whole lines, at most %d", len(got), got, keepShellLog)
	}
	if got := read("phone-chatsrv.log"); !bytes.Equal(got, lines("chatsrv", 100)) {
		t.Errorf("a short log is kept whole: %q", got)
	}
	if got := read("com.example.chat.log"); len(got) > keepLog || !bytes.HasPrefix(got, []byte("chat line ")) {
		t.Errorf("com.example.chat.log kept %d bytes from %.20q, want at most %d, whole lines", len(got), got, keepLog)
	}
	kept, _ := filepath.Glob(filepath.Join(out, "logs", "*"))
	total := 0
	var names []string
	for _, p := range kept {
		st, _ := os.Stat(p)
		total += int(st.Size())
		names = append(names, filepath.Base(p))
	}
	if total > keepLogsMax {
		t.Errorf("%d bytes kept in all, want at most %d", total, keepLogsMax)
	}
	for _, name := range []string{"empty.log", "notes.txt", "old-19.log"} {
		if slices.Contains(names, name) {
			t.Errorf("%s kept: %v", name, names)
		}
	}
	if !slices.Contains(names, "old-00.log") {
		t.Errorf("the latest written of the others go first: %v", names)
	}
}

// Apps learn the payment app's server as they learn the chat sample's: the
// address the Shell's own phone-paysrv wrote, else the Shell's environment
// (an image's services.env), else nothing (the app has its own default).
func TestAppsGetThePayServer(t *testing.T) {
	run := t.TempDir()
	t.Setenv(ui.EnvPayServer, "")
	if env := strings.Join(appEnv(run, 1, false), " "); strings.Contains(env, ui.EnvPayServer) {
		t.Errorf("without a server apps get %q", env)
	}
	t.Setenv(ui.EnvPayServer, "https://pay.example.cn")
	if env := appEnv(run, 1, false); !slices.Contains(env, ui.EnvPayServer+"=https://pay.example.cn") {
		t.Errorf("with the system's server apps get %q", env)
	}
	if err := os.WriteFile(filepath.Join(run, svc.PaysrvAddr), []byte("http://127.0.0.1:40123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if env := appEnv(run, 1, false); !slices.Contains(env, ui.EnvPayServer+"=http://127.0.0.1:40123") {
		t.Errorf("with the Shell's own server apps get %q", env)
	}
}

// A messaging app's own server is the product's (an image's services.env,
// through the Shell's environment), never the chat sample's: without one
// the variable is unset, both beside the image's phone-chatsrv and beside
// the Shell's own, and the app takes the chat sample's server.
func TestAppsGetTheMessagingServer(t *testing.T) {
	run := t.TempDir()
	want := func(chat, messaging string) {
		t.Helper()
		var got []string
		for _, kv := range appEnv(run, 1, false) {
			if strings.HasPrefix(kv, ui.EnvChatServer+"=") || strings.HasPrefix(kv, ui.EnvMessagingServer+"=") {
				got = append(got, kv)
			}
		}
		slices.Sort(got)
		w := []string{ui.EnvChatServer + "=" + chat}
		if messaging != "" {
			w = append(w, ui.EnvMessagingServer+"="+messaging)
		}
		if !slices.Equal(got, w) {
			t.Errorf("apps get %q, want %q", got, w)
		}
	}
	t.Setenv(ui.EnvChatServer, "http://127.0.0.1:8791")
	t.Setenv(ui.EnvMessagingServer, "")
	want("http://127.0.0.1:8791", "")
	t.Setenv(ui.EnvMessagingServer, "https://im.example.cn")
	want("http://127.0.0.1:8791", "https://im.example.cn")
	if err := os.WriteFile(filepath.Join(run, svc.ChatsrvAddr), []byte("http://127.0.0.1:40121\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want("http://127.0.0.1:40121", "https://im.example.cn")
	t.Setenv(ui.EnvMessagingServer, "")
	want("http://127.0.0.1:40121", "")
}

// The merchant server mini-programs reach is the image's (services.env,
// through the Shell's environment), and where the Shell runs its own chat
// server, that server: the demo merchant. Without either it is unset.
func TestAppsGetTheMerchantServer(t *testing.T) {
	run := t.TempDir()
	merchant := func() string {
		for _, kv := range appEnv(run, 1, false) {
			if v, ok := strings.CutPrefix(kv, ui.EnvMerchantServer+"="); ok {
				return v
			}
		}
		return ""
	}
	t.Setenv(ui.EnvMerchantServer, "")
	if got := merchant(); got != "" {
		t.Errorf("without a server apps get %q", got)
	}
	t.Setenv(ui.EnvMerchantServer, "https://shop.example.cn")
	if got := merchant(); got != "https://shop.example.cn" {
		t.Errorf("with the image's server apps get %q", got)
	}
	if err := os.WriteFile(filepath.Join(run, svc.ChatsrvAddr), []byte("http://127.0.0.1:40121\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := merchant(); got != "http://127.0.0.1:40121" {
		t.Errorf("beside the Shell's own chat server apps get %q", got)
	}
}

// With the apps in network namespaces of their own (PHONE_APP_NETNS=1 on
// the device) the servers on the phone's loopback they get are at the
// service address, the same port: the image's (services.env, the
// Shell's environment) and the Shell's own stand-ins'; a server elsewhere
// is as it was. With the switch off every address is as it was.
func TestAppsGetTheServiceAddress(t *testing.T) {
	run := t.TempDir()
	t.Setenv(ui.EnvStoreServer, "http://127.0.0.1:8793")
	t.Setenv(ui.EnvMerchantServer, "")
	t.Setenv(ui.EnvPayServer, "https://pay.example.cn")
	t.Setenv(ui.EnvMessagingServer, "http://localhost:8795")
	if err := os.WriteFile(filepath.Join(run, svc.ChatsrvAddr), []byte("http://127.0.0.1:40121\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := appNets
	t.Cleanup(func() { appNets = old })
	for on, want := range map[bool][]string{
		false: {ui.EnvChatServer + "=http://127.0.0.1:40121", ui.EnvMerchantServer + "=http://127.0.0.1:40121", ui.EnvMessagingServer + "=http://localhost:8795",
			ui.EnvPayServer + "=https://pay.example.cn", ui.EnvStoreServer + "=http://127.0.0.1:8793"},
		true: {ui.EnvChatServer + "=http://100.115.91.1:40121", ui.EnvMerchantServer + "=http://100.115.91.1:40121", ui.EnvMessagingServer + "=http://100.115.91.1:8795",
			ui.EnvPayServer + "=https://pay.example.cn", ui.EnvStoreServer + "=http://100.115.91.1:8793"},
	} {
		appNets = func() bool { return on }
		var got []string
		for _, kv := range appEnv(run, 1, false) {
			if strings.HasPrefix(kv, "PHONE_") && strings.Contains(kv, "_SERVER=") {
				got = append(got, kv)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("the switch on %v: apps get %q, want %q", on, got, want)
		}
	}
}

// Apps get the Shell's GOCOVERDIR (a coverage build's, make coverage) and
// nothing in its place without one.
func TestAppsGetTheCoverageDirectory(t *testing.T) {
	t.Setenv("GOCOVERDIR", "/build/coverage/e2e")
	if env := appEnv(t.TempDir(), 1, false); !slices.Contains(env, "GOCOVERDIR=/build/coverage/e2e") {
		t.Errorf("apps get %q", env)
	}
	t.Setenv("GOCOVERDIR", "")
	if env := strings.Join(appEnv(t.TempDir(), 1, false), " "); strings.Contains(env, "GOCOVERDIR") {
		t.Errorf("without one apps get %q", env)
	}
}
