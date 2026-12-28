package shell

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// devAccountAs has the Cores the test starts see the developer account as
// uid, of the test's own group; 0: the image has none.
func devAccountAs(t *testing.T, uid int) {
	t.Helper()
	saved := devAccount
	devAccount = func() (int, int) {
		if uid == 0 {
			return 0, 0
		}
		return uid, os.Getgid()
	}
	t.Cleanup(func() { devAccount = saved })
}

func newDevKey(t *testing.T, comment string) devctl.Key {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return devctl.KeyOf(pub, comment)
}

// devKeyCore is a Shell in developer mode with a trusted computer on the
// cable and the developer account as uid; ended is the uids whose sessions
// it ended (no process is killed).
func devKeyCore(t *testing.T, uid int) (c *Core, ended func() []int) {
	t.Helper()
	devAccountAs(t, uid)
	c = loopCore(t, t.TempDir())
	var mu sync.Mutex
	var got []int
	if err := c.onLoop(func() error {
		c.settings.DeveloperMode, c.usb.trusted, c.keylock = true, true, false
		c.usb.simOn, c.usb.state = true, "configured"
		c.dev.keys.endSessions = func(uid int) {
			mu.Lock()
			got = append(got, uid)
			mu.Unlock()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return c, func() []int {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// offerKey offers key as the cable's computer does; the answer comes on
// the channel.
func offerKey(c *Core, key devctl.Key) chan error {
	got := make(chan error, 1)
	_ = c.onLoop(func() error {
		c.offerDevKey(key, func(err error) { got <- err })
		return nil
	})
	return got
}

func keyAnswer(t *testing.T, got chan error) error {
	t.Helper()
	select {
	case err := <-got:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("no answer for the computer")
		return nil
	}
}

// answerKey answers the question on top of the screen: KeyEnter allows,
// KeyEsc does not.
func answerKey(t *testing.T, c *Core, k string) {
	t.Helper()
	if err := c.onLoop(func() error {
		o := c.dev.keys.ask
		if o == nil || c.topOverlay() != overlay(o) {
			return errors.New("no question about a key on top")
		}
		o.key(c, Named(k))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func asking(c *Core) bool {
	var on bool
	_ = c.onLoop(func() error {
		on = c.dev.keys.ask != nil && c.shown(c.dev.keys.ask)
		return nil
	})
	return on
}

func keysFile(t *testing.T, c *Core) string {
	t.Helper()
	raw, err := os.ReadFile(c.devKeysPath())
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func wantErr(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: %v, want %q", what, err, want)
	}
}

// The developer link's socket is the developer account's too: its group
// is the account's, and it answers the account's uid as the Shell's own,
// no other. Before, only the Shell's user could use it, so kario device's
// tools could not run in the account's session. Without the account it
// stays the Shell's user's alone.
func TestDevLinkAnswersTheDeveloperAccount(t *testing.T) {
	const dev = 54321
	for _, account := range []int{dev, 0} {
		t.Run(fmt.Sprint("account ", account), func(t *testing.T) {
			devAccountAs(t, account)
			c := loopCore(t, t.TempDir())
			st, err := os.Stat(c.DevLinkPath())
			if err != nil {
				t.Fatal(err)
			}
			want := os.FileMode(0o600)
			if account != 0 {
				want = 0o660
			}
			gid := int(st.Sys().(*syscall.Stat_t).Gid)
			if st.Mode().Perm() != want || account != 0 && gid != os.Getgid() {
				t.Fatalf("the socket: %v, gid %d; want %v and the account's group %d", st.Mode().Perm(), gid, want, os.Getgid())
			}
			for uid, want := range map[uint32]bool{uint32(os.Geteuid()): true, dev: account != 0, dev + 1: false} {
				if got := c.devPeer(uid); got != want {
					t.Errorf("uid %d: answered %v, want %v", uid, got, want)
				}
			}
		})
	}
}

// A computer's key is asked about on the phone, with its fingerprint, and
// only the answer there lets it in: allowed, it goes into the file the SSH
// server reads (0644 in a directory of 0755, which the account reads and
// cannot write) and the computer is told; offered again, it already may.
// Not allowed, nothing is written. One question at a time, which no
// injected key answers.
func TestDevKeyAllowedOnThePhone(t *testing.T) {
	c, _ := devKeyCore(t, 54321)
	a, b := newDevKey(t, "carlos@laptop"), newDevKey(t, "someone@desk")
	got := offerKey(c, a)
	var text string
	var trust bool
	_ = c.onLoop(func() error {
		if o := c.dev.keys.ask; o != nil {
			text, trust = o.text, o.trust
		}
		return nil
	})
	if !strings.Contains(text, a.Fingerprint()) || !trust {
		t.Fatalf("the question %q (trust %v): want %s's fingerprint, answered by no injected key", text, trust, a.Comment)
	}
	wantErr(t, "another key while asking", keyAnswer(t, offerKey(c, b)), "answer it first")
	if s := keysFile(t, c); s != "" {
		t.Fatalf("written before the answer: %q", s)
	}
	answerKey(t, c, KeyEnter)
	if err := keyAnswer(t, got); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	if s := keysFile(t, c); s != a.Line()+"\n" {
		t.Fatalf("the file: %q, want %q", s, a.Line()+"\n")
	}
	for path, want := range map[string]os.FileMode{c.devKeysPath(): 0o644, filepath.Dir(c.devKeysPath()): fs.ModeDir | 0o755} {
		if st, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if st.Mode() != want {
			t.Errorf("%s: %v, want %v", path, st.Mode(), want)
		}
	}
	if err := keyAnswer(t, offerKey(c, a)); err != nil || asking(c) {
		t.Fatalf("allowed before: %v, asked again %v", err, asking(c))
	}
	got = offerKey(c, b)
	answerKey(t, c, KeyEsc)
	wantErr(t, "not allowed", keyAnswer(t, got), "did not allow")
	if s := keysFile(t, c); s != a.Line()+"\n" {
		t.Fatalf("after a refusal: %q", s)
	}
}

// The question goes unanswered, and the computer is told why, when the
// cable is pulled, developer mode goes off, the PIN lock closes it (no
// question is asked under any lock) or no one answers in time. Nothing is
// written.
func TestDevKeyQuestionGoesUnanswered(t *testing.T) {
	saved := devKeyWait
	t.Cleanup(func() { devKeyWait = saved })
	for _, s := range []struct {
		name, why string
		end       func(c *Core)
	}{
		{"the cable out", errDevNoCable, func(c *Core) { c.endSharing("the cable is out") }},
		{"developer mode off", "developer mode is off", func(c *Core) { _ = c.settingsSet(ui.SettingDeveloperMode, 0) }},
		{"the lock", errDevKeyLocked, func(c *Core) { c.lock.pin = true; c.lockNow("test") }},
		{"no answer", "no answer on the phone in time", nil},
	} {
		t.Run(s.name, func(t *testing.T) {
			devKeyWait = 2 * time.Minute
			if s.end == nil {
				devKeyWait = 200 * time.Millisecond
			}
			c, _ := devKeyCore(t, 54321)
			got := offerKey(c, newDevKey(t, "carlos@laptop"))
			if !asking(c) {
				t.Fatal("not asked")
			}
			if s.end != nil {
				_ = c.onLoop(func() error { s.end(c); return nil })
			}
			wantErr(t, s.name, keyAnswer(t, got), s.why)
			if asking(c) || keysFile(t, c) != "" {
				t.Fatalf("after %s: still asking %v, the file %q", s.name, asking(c), keysFile(t, c))
			}
		})
	}
	c, _ := devKeyCore(t, 54321)
	_ = c.onLoop(func() error { c.lockNow("test"); return nil })
	wantErr(t, "offered under the lock", keyAnswer(t, offerKey(c, newDevKey(t, "x"))), errDevKeyLocked)
	_ = c.onLoop(func() error { c.unlockNow("test"); c.usb.trusted = false; return nil })
	wantErr(t, "offered from a computer not trusted", keyAnswer(t, offerKey(c, newDevKey(t, "x"))), errDevNoCable)
	_ = c.onLoop(func() error { c.usb.trusted, c.settings.DeveloperMode = true, false; return nil })
	wantErr(t, "offered with developer mode off", keyAnswer(t, offerKey(c, newDevKey(t, "x"))), errDevModeOff)
	if asking(c) {
		t.Fatal("asked")
	}
}

// Revoked in Settings, or developer mode off, every computer is forgotten
// and the account's sessions end; a Shell starting with developer mode off
// forgets them too. Without the account no session is ended.
func TestDevKeysForgotten(t *testing.T) {
	c, ended := devKeyCore(t, 54321)
	keys := []devctl.Key{newDevKey(t, "a@one"), newDevKey(t, "b@two")}
	write := func() {
		t.Helper()
		if err := c.onLoop(func() error { return c.writeDevKeys(keys) }); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if err := c.onLoop(func() error { return c.settingsSet(ui.SettingDevKeysRevoke, 1) }); err != nil {
		t.Fatal(err)
	}
	if s := keysFile(t, c); s != "" || !slices.Equal(ended(), []int{54321}) {
		t.Fatalf("revoked: the file %q, sessions ended for %v", s, ended())
	}
	if err := c.onLoop(func() error { return c.settingsSet(ui.SettingDevKeysRevoke, 1) }); err != nil || len(ended()) != 1 {
		t.Fatalf("revoked with none: %v, sessions ended for %v", err, ended())
	}
	write()
	_ = c.onLoop(func() error { return c.settingsSet(ui.SettingDeveloperMode, 0) })
	if s := keysFile(t, c); s != "" || len(ended()) != 2 {
		t.Fatalf("developer mode off: the file %q, sessions ended for %v", s, ended())
	}
	write()
	_ = c.onLoop(func() error { c.settings.DeveloperMode = true; c.startDevKeys(); return nil })
	if keysFile(t, c) == "" {
		t.Fatal("started in developer mode: forgotten")
	}
	_ = c.onLoop(func() error { c.settings.DeveloperMode = false; c.startDevKeys(); return nil })
	if s := keysFile(t, c); s != "" {
		t.Fatalf("started with developer mode off: %q", s)
	}
	write()
	_ = c.onLoop(func() error { c.dev.uid = 0; c.forgetDevKeys("test"); return nil })
	if s := keysFile(t, c); s != "" || len(ended()) != 3 {
		t.Fatalf("no account: the file %q, sessions ended for %v", s, ended())
	}
}

// The file keeps the latest maxDevKeys computers and nothing but keys
// parsed and written back; Settings lists them, the latest first, where
// the image has the account.
func TestDevKeysListed(t *testing.T) {
	c, _ := devKeyCore(t, 54321)
	var keys []devctl.Key
	for i := range maxDevKeys + 1 {
		keys = append(keys, newDevKey(t, fmt.Sprintf("n%d@host", i)))
	}
	if err := c.onLoop(func() error {
		for _, k := range keys {
			if err := c.allowDevKey(k); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	_ = c.onLoop(func() error {
		got, _ = c.developerView()["computers"].([]map[string]any)
		return nil
	})
	if len(got) != maxDevKeys || got[0]["name"] != keys[maxDevKeys].Comment || got[0]["fingerprint"] != keys[maxDevKeys].Fingerprint() ||
		got[maxDevKeys-1]["name"] != keys[1].Comment {
		t.Fatalf("listed %v", got)
	}
	if strings.Contains(keysFile(t, c), keys[0].Line()) {
		t.Fatal("the oldest is kept beyond the limit")
	}
	if err := os.WriteFile(c.devKeysPath(), []byte(`command="sh" `+keys[1].Line()+"\nnot a key\n"+keys[2].Line()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.onLoop(func() error { return c.allowDevKey(keys[3]) }); err != nil {
		t.Fatal(err)
	}
	if s := keysFile(t, c); s != keys[2].Line()+"\n"+keys[3].Line()+"\n" {
		t.Fatalf("written back: %q", s)
	}
	_ = c.onLoop(func() error { c.dev.uid = 0; return nil })
	var listed bool
	_ = c.onLoop(func() error { _, listed = c.developerView()["computers"]; return nil })
	if listed {
		t.Fatal("listed without the account")
	}
}

// sshRecorder stands in for systemctl: what it was asked, in order.
type sshRecorder struct {
	mu   sync.Mutex
	runs []string
}

func (r *sshRecorder) run(args ...string) error {
	r.mu.Lock()
	r.runs = append(r.runs, strings.Join(args, " "))
	r.mu.Unlock()
	return nil
}

func (r *sshRecorder) wait(t *testing.T, want ...string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		got := slices.Clone(r.runs)
		r.mu.Unlock()
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("systemctl ran %q, want %q", got, want)
		}
	}
}

// devSSHAs gives the Cores the test starts phone-devssh's unit, and a
// systemctl that records.
func devSSHAs(t *testing.T) *sshRecorder {
	t.Helper()
	unit := filepath.Join(t.TempDir(), "phone-devssh@.service")
	if err := os.WriteFile(unit, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &sshRecorder{}
	savedUnit, savedRun := devSSHUnitFile, devSystemctl
	devSSHUnitFile, devSystemctl = unit, r.run
	t.Cleanup(func() { devSSHUnitFile, devSystemctl = savedUnit, savedRun })
	return r
}

// On a user image the developer account's SSH server runs only while the
// cable lets SSH through: started with developer mode on and the computer
// trusted, stopped when either goes, restarted (its sessions ended) when
// the computers are revoked. A Shell starting first stops what one before
// it left running. Before, the user image had no such server.
func TestDevSSHFollowsTheCable(t *testing.T) {
	ssh := devSSHAs(t)
	c, _ := devKeyCore(t, 54321)
	open := func(dev bool) {
		_ = c.onLoop(func() error {
			c.settings.DeveloperMode, c.usb.trusted = dev, true
			c.usb.simOn, c.usb.state = true, "configured"
			c.usbFirewall(true)
			return nil
		})
	}
	open(false)
	runs := []string{"stop phone-devssh@*.service"}
	ssh.wait(t, runs...)
	open(true)
	open(true)
	runs = append(runs, "start phone-devssh@usb0.service")
	ssh.wait(t, runs...)
	k := newDevKey(t, "a@b")
	if err := c.onLoop(func() error {
		if err := c.writeDevKeys([]devctl.Key{k}); err != nil {
			return err
		}
		return c.settingsSet(ui.SettingDevKeysRevoke, 1)
	}); err != nil {
		t.Fatal(err)
	}
	runs = append(runs, "restart phone-devssh@usb0.service")
	ssh.wait(t, runs...)
	_ = c.onLoop(func() error { return c.settingsSet(ui.SettingDeveloperMode, 0) })
	runs = append(runs, "stop phone-devssh@usb0.service")
	ssh.wait(t, runs...)
	open(true)
	_ = c.onLoop(func() error { c.endSharing("the cable is out"); return nil })
	runs = append(runs, "start phone-devssh@usb0.service", "stop phone-devssh@usb0.service")
	ssh.wait(t, runs...)
}

// Where the image has no phone-devssh unit (a development image, whose
// own SSH server listens from boot), the Shell runs no systemctl for it.
func TestDevSSHNotOnADevelopmentImage(t *testing.T) {
	ssh := devSSHAs(t)
	devSSHUnitFile = filepath.Join(t.TempDir(), "none")
	c, _ := devKeyCore(t, 54321)
	_ = c.onLoop(func() error {
		c.usb.simOn, c.usb.state = true, "configured"
		c.usbFirewall(true)
		return nil
	})
	time.Sleep(100 * time.Millisecond)
	ssh.wait(t)
}

// Under the PIN lock a remembered computer's key does not get past the
// PIN: the developer link refuses every request, the cable's port 22
// closes, the SSH server stops and the account's sessions end, the keys
// kept; a trust's firewall under the lock opens nothing, and the unlock
// opens it all again. The keypad lock without a PIN, which anyone undoes,
// closes nothing. Before, the link answered a locked phone as an unlocked
// one, and a key the phone remembered logged in to it.
func TestDevLinkClosedUnderThePINLock(t *testing.T) {
	ssh := devSSHAs(t)
	c, ended := devKeyCore(t, 54321)
	k := newDevKey(t, "a@b")
	look := func() (gate error, port22 bool) {
		_ = c.onLoop(func() error {
			gate, port22 = c.devGate(""), slices.Contains(c.usb.link.TCP, 22)
			return nil
		})
		return gate, port22
	}
	if err := c.onLoop(func() error {
		c.usbFirewall(true)
		return c.writeDevKeys([]devctl.Key{k})
	}); err != nil {
		t.Fatal(err)
	}
	runs := []string{"stop phone-devssh@*.service", "start phone-devssh@usb0.service"}
	ssh.wait(t, runs...)
	if gate, port22 := look(); gate != nil || !port22 {
		t.Fatalf("unlocked: the gate %v, port 22 open %v", gate, port22)
	}

	_ = c.onLoop(func() error { c.lock.pin = true; c.lockNow("test"); return nil })
	runs = append(runs, "stop phone-devssh@usb0.service")
	ssh.wait(t, runs...)
	gate, port22 := look()
	wantErr(t, "the developer link under the PIN lock", gate, errDevKeyLocked)
	if port22 || !slices.Equal(ended(), []int{54321}) || !strings.Contains(keysFile(t, c), k.Line()) {
		t.Fatalf("locked: port 22 open %v, sessions ended for %v, the keys %q", port22, ended(), keysFile(t, c))
	}
	_, err := devCall(c, devctl.Request{Op: devctl.OpKey, Keys: []string{"esc"}}, nil)
	wantErr(t, "a key injected under the PIN lock", err, errDevKeyLocked)
	_ = c.onLoop(func() error { c.usbFirewall(true); return nil })
	time.Sleep(100 * time.Millisecond)
	ssh.wait(t, runs...)
	if _, port22 := look(); port22 {
		t.Fatal("a trust under the PIN lock opened port 22")
	}

	_ = c.onLoop(func() error { c.unlockNow("test"); return nil })
	runs = append(runs, "start phone-devssh@usb0.service")
	ssh.wait(t, runs...)
	if gate, port22 := look(); gate != nil || !port22 || len(ended()) != 1 {
		t.Fatalf("unlocked again: the gate %v, port 22 open %v, sessions ended for %v", gate, port22, ended())
	}
	_ = c.onLoop(func() error { c.lock.pin = false; c.lockNow("keypad"); return nil })
	time.Sleep(100 * time.Millisecond)
	ssh.wait(t, runs...)
	if gate, port22 := look(); gate != nil || !port22 || len(ended()) != 1 {
		t.Fatalf("the keypad lock: the gate %v, port 22 open %v, sessions ended for %v", gate, port22, ended())
	}
}

// A phone started with a PIN is locked before its first unlock, lock.json
// there or not, before any computer comes: in developer mode, a computer's
// key remembered, one plugged in is not asked about, the developer link
// refuses it, and a trust's firewall opens neither port 22 nor the SSH
// server. Before, it was asked about over the lock and, trusted, opened
// the link to the key.
func TestDevLinkClosedBeforeTheFirstUnlock(t *testing.T) {
	ssh := devSSHAs(t)
	devAccountAs(t, 54321)
	root := t.TempDir()
	state := filepath.Join(root, "state")
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ks.SetLockPIN("", "2468"); err != nil || !r.OK {
		t.Fatalf("set PIN: %+v, %v", r, err)
	}
	writeJSONFile(t, filepath.Join(state, "shell", "settings.json"), map[string]bool{"developer_mode": true})
	c, _ := startPhone(t, root)
	if !c.secureLocked() || !c.settings.DeveloperMode {
		t.Fatalf("started: locked with the PIN %v, developer mode %v", c.secureLocked(), c.settings.DeveloperMode)
	}
	if err := c.writeDevKeys([]devctl.Key{newDevKey(t, "a@b")}); err != nil {
		t.Fatal(err)
	}
	if err := c.PlugUSB(true); err != nil {
		t.Fatal(err)
	}
	if c.usb.prompt != nil || c.usb.trusted || !c.usb.waitUnlock {
		t.Fatalf("plugged in: asked %v, trusted %v, waiting for the unlock %v", c.usb.prompt != nil, c.usb.trusted, c.usb.waitUnlock)
	}
	c.usb.trusted = true
	c.usbFirewall(true)
	wantErr(t, "the developer link before the first unlock", c.devGate(""), errDevKeyLocked)
	time.Sleep(100 * time.Millisecond)
	ssh.wait(t, "stop phone-devssh@*.service")
	if slices.Contains(c.usb.link.TCP, 22) {
		t.Fatal("port 22 open before the first unlock")
	}
}

// phone-usbshared's offer reaches the question and waits for its answer;
// a line that is no Ed25519 key is refused before anyone is asked.
func TestDevKeyOfferedThroughTheSharing(t *testing.T) {
	c, _ := devKeyCore(t, 54321)
	lib := usbLibrary{c}
	if err := lib.OfferKey("ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ"); err == nil || asking(c) {
		t.Fatalf("an RSA key: %v, asked %v", err, asking(c))
	}
	key := newDevKey(t, "carlos@laptop")
	got := make(chan error, 1)
	go func() { got <- lib.OfferKey(key.Line()) }()
	for end := time.Now().Add(5 * time.Second); !asking(c); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not asked")
		}
	}
	answerKey(t, c, KeyEnter)
	if err := keyAnswer(t, got); err != nil {
		t.Fatal(err)
	}
	if s := keysFile(t, c); s != key.Line()+"\n" {
		t.Fatalf("the file: %q", s)
	}
}

// In the developer account's directory a pull refuses a file of more than
// one link that is not the account's: a hard link the account made to
// what it could not read would have the Shell read it. Its own files, and
// an app's data, are pulled as before.
func TestDevPullRefusesAnotherOwnersLink(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"own": "mine", "theirs": "secret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(dir, "theirs"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	other := os.Geteuid() + 1
	for _, s := range []struct {
		f  devFile
		ok bool
	}{
		{devFile{dir: dir, name: "own", uid: other, gid: other, home: true}, true},
		{devFile{dir: dir, name: "link", uid: other, gid: other, home: true}, false},
		{devFile{dir: dir, name: "link", uid: os.Geteuid(), gid: os.Getegid(), home: true}, true},
		{devFile{dir: dir, name: "link", uid: -1, gid: -1}, true},
	} {
		file, _, err := openDevFile(s.f)
		if file != nil {
			file.Close()
		}
		if (err == nil) != s.ok {
			t.Errorf("%+v: %v, want allowed %v", s.f, err, s.ok)
		}
	}
}
