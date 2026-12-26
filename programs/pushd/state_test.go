package pushd

import (
	"bytes"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

const (
	topIdentity  = `{"device": "dev-top", "secret": "0123456789abcdef"}`
	topRevokes   = `["com.example.gone"]`
	topHeartbeat = `{"cur": 120000000000, "good": 120000000000, "ceil": 1681000000000}`
	topTemp      = ".push-identity.json.123.tmp"
)

var topNames = []string{"push-identity.json", "push-revoke.json", "push-heartbeat.json"}

// topState writes into state pushd's files at its top as an older pushd
// left them, the revokes owed being revokes, with a temporary file of a
// writer killed in mid-write.
func topState(t *testing.T, state, revokes string) {
	t.Helper()
	for name, data := range map[string]string{"push-identity.json": topIdentity, "push-revoke.json": revokes,
		"push-heartbeat.json": topHeartbeat} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	statefiletest.LeaveOld(t, filepath.Join(state, topTemp), []byte("{"))
}

// startState is pushd's start on the state directory state as Main has
// it, up to its connection, with what it logged.
func startState(t *testing.T, state string) (*daemon, string) {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	moveState(time.Now(), state)
	id, err := loadIdentity(state)
	if err != nil {
		t.Fatalf("the identity: %v\n%s", err, logged.String())
	}
	d := &daemon{stateDir: state, id: id, tokens: map[string]string{}}
	d.loadHeartbeat()
	d.loadRevokes()
	return d, logged.String()
}

// stateRead fails t unless d started from topState's files.
func stateRead(t *testing.T, d *daemon) {
	t.Helper()
	if d.id.Device != "dev-top" || !slices.Equal(d.revokes, []string{"com.example.gone"}) || d.hb.Cur != 2*time.Minute {
		t.Fatalf("started from identity %+v, revokes %v, heartbeat %+v", d.id, d.revokes, d.hb)
	}
}

func fileIs(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s: %q, %v; want %q", path, got, err, want)
	}
}

func noFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is there: %v", path, err)
	}
}

// movedIn fails t unless d, started on state, has its files from topState
// in pushd/, read and written there, with the top keeping none of them nor
// a temporary file of theirs, and logged each move.
func movedIn(t *testing.T, state string, d *daemon, logged string) {
	t.Helper()
	dir := filepath.Join(state, "pushd")
	stateRead(t, d)
	fileIs(t, filepath.Join(dir, "push-identity.json"), topIdentity)
	for _, name := range append(slices.Clone(topNames), topTemp) {
		noFile(t, filepath.Join(state, name))
	}
	for _, name := range topNames {
		if want := "state: moved " + filepath.Join(state, name) + " into " + dir; !strings.Contains(logged, want) {
			t.Errorf("the log does not say %q:\n%s", want, logged)
		}
	}
	d.hb.Cur = 4 * time.Minute
	d.saveHeartbeat()
	if raw, _ := os.ReadFile(filepath.Join(dir, "push-heartbeat.json")); !strings.Contains(string(raw), `"cur":240000000000`) {
		t.Errorf("the heartbeat was not written in pushd/: %s", raw)
	}
	noFile(t, filepath.Join(state, "push-heartbeat.json"))
}

// On a phone whose data is not encrypted (every board today, the 6T among
// them) pushd's files move into pushd/ too, as it starts and before it
// reads them: phone-pushd, its user, can neither read root's files at the
// top nor write there (17-app-sandbox.md §5.8). The identity the phone
// had is the one it keeps.
func TestStateMovesWithoutEncryption(t *testing.T) {
	state := t.TempDir()
	topState(t, state, topRevokes)
	d, logged := startState(t, state)
	movedIn(t, state, d, logged)
}

// Where pushd/ is encrypted (a board whose data is, 43-phone-partitions.md
// §11.3) they move the same way.
func TestStateMovesIntoAnEncryptedPushdDirectory(t *testing.T) {
	state := t.TempDir()
	topState(t, state, topRevokes)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{filepath.Join(state, "pushd"): statefile.Open})
	d, logged := startState(t, state)
	movedIn(t, state, d, logged)
}

// A new phone's identity is made in pushd/, encrypted or not: nothing of
// pushd's is ever made at the top.
func TestANewIdentityIsMadeInPushd(t *testing.T) {
	state := t.TempDir()
	d, _ := startState(t, state)
	if !strings.HasPrefix(d.id.Device, "dev-") || d.id.Secret == "" {
		t.Fatalf("the identity: %+v", d.id)
	}
	noFile(t, filepath.Join(state, "push-identity.json"))
	again, err := loadIdentity(state)
	if err != nil || again != d.id {
		t.Errorf("read again from pushd/: %+v, %v; want %+v", again, err, d.id)
	}
}

// Where both the top and pushd/ have the identity, the top's wins
// (moveState says why) and replaces pushd/'s; pushd/'s files the top
// does not have stay.
func TestStateInBothPlacesTheTopWins(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "pushd")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"push-identity.json": `{"device": "dev-pushd", "secret": "fedcba9876543210"}`,
		"push-revoke.json": topRevokes} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{"push-identity.json": topIdentity, "push-heartbeat.json": topHeartbeat} {
		if err := os.WriteFile(filepath.Join(state, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, logged := startState(t, state)
	stateRead(t, d)
	fileIs(t, filepath.Join(dir, "push-identity.json"), topIdentity)
	fileIs(t, filepath.Join(dir, "push-revoke.json"), topRevokes)
	fileIs(t, filepath.Join(dir, "push-heartbeat.json"), topHeartbeat)
	for _, name := range topNames {
		noFile(t, filepath.Join(state, name))
	}
	if want := "state: moved " + filepath.Join(state, "push-identity.json") + " into " + dir; !strings.Contains(logged, want) {
		t.Errorf("the log does not say %q:\n%s", want, logged)
	}
}

// A move cut short: by a power cut before pushd/'s copy was whole (a
// temporary file of it left there) or after it was written and synced but
// before the top's went (both whole, the same); or failing as the top's
// goes (here the top is read-only). Each leaves the top's file whole and
// pushd starts from it; the next start finishes the move, and the phone
// keeps its identity throughout.
func TestStateMoveCutShort(t *testing.T) {
	t.Run("before the copy", func(t *testing.T) {
		state := t.TempDir()
		topState(t, state, topRevokes)
		left := filepath.Join(state, "pushd", ".push-identity.json.77.tmp")
		if err := os.Mkdir(filepath.Dir(left), 0o700); err != nil {
			t.Fatal(err)
		}
		statefiletest.LeaveOld(t, left, []byte(`{"device": "dev-t`))
		d, logged := startState(t, state)
		movedIn(t, state, d, logged)
		noFile(t, left)
	})
	t.Run("after the copy", func(t *testing.T) {
		state := t.TempDir()
		topState(t, state, topRevokes)
		dir := filepath.Join(state, "pushd")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range topNames {
			raw, err := os.ReadFile(filepath.Join(state, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		d, logged := startState(t, state)
		movedIn(t, state, d, logged)
	})
	t.Run("removing the top's", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes in a read-only directory")
		}
		state := t.TempDir()
		topState(t, state, topRevokes)
		dir := filepath.Join(state, "pushd")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(state, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
		d, logged := startState(t, state)
		stateRead(t, d)
		for _, name := range topNames {
			old := filepath.Join(state, name)
			if want := "state: " + old + " not moved into " + dir; !strings.Contains(logged, want) {
				t.Errorf("the log does not say %q:\n%s", want, logged)
			}
			if got := statePath(old, filepath.Join(dir, name)); got != old {
				t.Errorf("read and written at %s, want %s", got, old)
			}
		}
		fileIs(t, filepath.Join(state, "push-identity.json"), topIdentity)
		if err := os.Chmod(state, 0o700); err != nil {
			t.Fatal(err)
		}
		d, logged = startState(t, state)
		movedIn(t, state, d, logged)
	})
}

// An identity there that cannot be read (its owner or mode: root's, from
// a pushd that ran as root, to pushd as phone-pushd) is an error, and
// pushd neither makes a new one nor writes over it.
func TestAnUnreadableIdentityIsNotReplaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0")
	}
	state := t.TempDir()
	p := filepath.Join(state, "pushd", "push-identity.json")
	if err := os.Mkdir(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(topIdentity), 0o000); err != nil {
		t.Fatal(err)
	}
	if id, err := loadIdentity(state); err == nil || errors.Is(err, statefile.ErrLocked) {
		t.Fatalf("the identity: %+v, %v; want an error that it was not read", id, err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	fileIs(t, p, topIdentity)
	noFile(t, filepath.Join(state, "push-identity.json"))
}

// As root (its unit's --move-state) the files moved, and those a pushd
// that ran as root wrote in pushd/, get pushd/'s owner and group.
func TestMovedStateGetsPushdsOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root gives files away")
	}
	state := t.TempDir()
	dir := filepath.Join(state, "pushd")
	topState(t, state, topRevokes)
	if err := os.Remove(filepath.Join(state, "push-revoke.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "push-revoke.json"), []byte(topRevokes), 0o600); err != nil {
		t.Fatal(err)
	}
	const user = 65534
	if err := os.Chown(dir, user, user); err != nil {
		t.Fatal(err)
	}
	if err := moveState(time.Now(), state); err != nil {
		t.Fatal(err)
	}
	for _, name := range topNames {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != user || st.Gid != user {
			t.Errorf("%s is %d:%d, want %d:%d", name, st.Uid, st.Gid, user, user)
		}
	}
}

// With no room on the data partition for a file's copy (a file system that
// takes no more than 4 KiB of a file, the revokes owed being 8) that file
// does not move: pushd starts from it at the top and says so, and pushd/
// gets no part of it. The identity and the heartbeat, small enough, move.
// A start with room moves the rest
// (TestStateMovesIntoAnEncryptedPushdDirectory).
func TestStateOnAFullDataPartition(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "pushd")
	big := `["com.example.gone", "` + strings.Repeat("x", 8<<10) + `"]`
	topState(t, state, big)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Open})
	statefiletest.FailPast(t, 4<<10, func() {
		d, logged := startState(t, state)
		if d.id.Device != "dev-top" || len(d.revokes) != 2 || d.revokes[0] != "com.example.gone" || d.hb.Cur != 2*time.Minute {
			t.Fatalf("started from identity %+v, %d revokes, heartbeat %+v", d.id, len(d.revokes), d.hb)
		}
		revokes := filepath.Join(state, "push-revoke.json")
		if got := d.revokesPath(); got != revokes {
			t.Errorf("the revokes are at %s, want %s", got, revokes)
		}
		fileIs(t, revokes, big)
		if want := "state: " + revokes + " not moved into " + dir; !strings.Contains(logged, want) {
			t.Errorf("the log does not say %q:\n%s", want, logged)
		}
		ents, _ := os.ReadDir(dir)
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		if want := []string{"push-heartbeat.json", "push-identity.json"}; !slices.Equal(names, want) {
			t.Errorf("pushd/ has %v, want %v", names, want)
		}
	})
}

// A pushd/ whose key is not in the kernel hides pushd's files: the
// identity reads as locked, and pushd neither makes a new one (which would
// orphan every token app servers hold for the device) nor writes one.
func TestIdentityInALockedPushdDirectory(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "pushd")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Locked})
	if id, err := loadIdentity(state); !errors.Is(err, statefile.ErrLocked) {
		t.Fatalf("the identity: %+v, %v; want ErrLocked", id, err)
	}
	noFile(t, filepath.Join(dir, "push-identity.json"))
	noFile(t, filepath.Join(state, "push-identity.json"))
}
