package shell

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/ota/delta"
	"github.com/kario-os/kario/ota/verity"
	"github.com/kario-os/kario/statefile"
)

// System updates (R37): two system slots (phone-ota), RAUC writes the one not
// running and phone-initramfs boots it next. The settings app drives it
// through system.update; RAUC checks the bundle's signature against the
// image's keyring and that it is for this machine, and a slot that never
// comes up healthy is left for the last good one. Where latest.json has an
// incremental bundle from the system the phone runs, the phone installs that
// one (its hook rebuilds the slot from the running one, ota/delta), else the
// full bundle, adaptively. A download that stops is tried again, an
// incremental one resuming at its applier's checkpoint; updateauto.go
// installs updates by itself.

type updateOffer struct {
	Version string `json:"version"`
	Build   string `json:"build,omitempty"`
	Size    int64  `json:"size,omitempty"`
	// Notes: the release notes; NotesL10n has them in other languages, by
	// language ID (system.update answers with the user's).
	Notes     string            `json:"notes,omitempty"`
	NotesL10n map[string]string `json:"notes_l10n,omitempty"`
	URL       string            `json:"url"`
	// A staged rollout: the share of phones (percent) offered it so far,
	// all without; paused stops it for everyone. Each phone decides by its
	// own bucket, which never leaves it.
	Rollout *float64 `json:"rollout,omitempty"`
	Paused  bool     `json:"paused,omitempty"`
	// Restricted: the server gives its bundles only with a download token
	// (updatetoken.go).
	Restricted bool `json:"restricted,omitempty"`
	// Incremental bundles, each from one earlier system: the version, and
	// the verity root hash of its slot image where the server knows it.
	Deltas []updateDelta `json:"deltas,omitempty"`
	// Delta is the one for the system this phone runs, nil for none.
	Delta *updateDelta `json:"delta,omitempty"`
}

type updateDelta struct {
	From         string `json:"from"`
	FromRootHash string `json:"from_root_hash,omitempty"`
	URL          string `json:"url"`
	Size         int64  `json:"size,omitempty"`
}

// UpdateStatus is what system.update answers.
type UpdateStatus struct {
	// Supported: RAUC and an A/B disk (the state partition).
	Supported bool         `json:"supported"`
	Version   string       `json:"version"`
	Slot      string       `json:"slot,omitempty"`    // the running slot, a or b
	Good      string       `json:"good,omitempty"`    // the last slot marked good
	Pending   string       `json:"pending,omitempty"` // installed, boots next
	State     string       `json:"state"`             // idle | installing | installed | failed
	Error     string       `json:"error,omitempty"`
	Available *updateOffer `json:"available,omitempty"`
	// Held: why the server's version is not offered here yet.
	Held string `json:"held,omitempty"`
	// Rollout: the server's version goes out in stages, offered here or
	// held; nil when it goes to every phone, is paused or is not newer.
	Rollout *UpdateRollout `json:"rollout,omitempty"`
	// Progress of the install running; Retry: its download stopped and is
	// tried again then.
	Progress *UpdateProgress `json:"progress,omitempty"`
	Retry    *UpdateRetry    `json:"retry,omitempty"`
	// Automatic: installed by automatic updates (updateauto.go); Tonight:
	// the phone restarts into it tonight; Paused: why an install stopped
	// part way waits, to go on by itself unless PausedByUser (then it goes
	// on when the user installs again).
	Automatic    bool   `json:"automatic,omitempty"`
	Tonight      bool   `json:"tonight,omitempty"`
	Paused       string `json:"paused,omitempty"`
	PausedByUser bool   `json:"paused_by_user,omitempty"`
	// InstallTonight: the user chose to have the offer installed tonight
	// (updatenight.go); NightNote says when, NightSkipped why the last
	// night did not.
	InstallTonight bool   `json:"install_tonight,omitempty"`
	NightNote      string `json:"night_note,omitempty"`
	NightSkipped   string `json:"night_skipped,omitempty"`
	// Updated: this start found the last install's system marked good.
	Updated *UpdateDone `json:"updated,omitempty"`
	// TrialFailed: the new system running on trial did not pass its health
	// check, and what happens now (updatetrial.go).
	TrialFailed string `json:"trial_failed,omitempty"`
}

// UpdateRollout: the share of phones (percent) offered Version so far,
// and the share by which this phone is (its bucket's turn).
type UpdateRollout struct {
	Version string  `json:"version"`
	Share   float64 `json:"share"`
	Turn    float64 `json:"turn"`
}

// UpdateDone is the version the phone was updated to, and its release notes.
type UpdateDone struct {
	Version string `json:"version"`
	Notes   string `json:"notes,omitempty"`
}

// UpdateProgress: RAUC's percent and, for an incremental bundle, the
// applier's operations done of all, and the one it resumed at.
type UpdateProgress struct {
	Percent int `json:"percent"`
	Done    int `json:"done,omitempty"`
	Total   int `json:"total,omitempty"`
	Resumed int `json:"resumed,omitempty"`
}

// UpdateRetry: the attempt waiting, of how many, at what time of day.
type UpdateRetry struct {
	Attempt int    `json:"attempt"`
	Of      int    `json:"of"`
	At      string `json:"at"`
}

// An install whose download stops (the network went away) is tried again
// updateRetries times, updateRetryBase after the first failure and four
// times longer after each next; an incremental bundle resumes where its
// applier's checkpoint is (ota/delta).
const (
	updateRetries   = 3
	updateRetryBase = 30 * time.Second
)

// updateBattery: an install the user starts needs the battery at least this
// full or the charger (Android's recovery asks the same). Power lost while
// RAUC writes costs only the install, but the new system's first starts
// are its trial: one that dies there spends a try.
const updateBattery = 20

type updater struct {
	state   string
	err     string
	held    string
	offer   *updateOffer
	rollout *UpdateRollout
	// rauc and slots are RAUC's command and phone-ota's state directory,
	// deltaLog the incremental bundle hook's log of its applier, stopFile
	// the file that stops its applier (tests point them elsewhere).
	rauc     string
	slots    string
	deltaLog string
	stopFile string
	// install runs one install, handing over its output line by line
	// (rauc install); restart restarts the phone (systemctl reboot), into
	// the new slot or the next try of one on trial, an error when the
	// system refused; unmetered, when set,
	// says whether the phone is on unmetered Wi-Fi instead of a look at
	// the network (metered.go); cutStream, when set (tests), ends the
	// download of the bundle installing, which otherwise the proxy does.
	// The selftest's simulated phone stands in for the first three.
	install   func(url string, line func(string)) (string, error)
	restart   func() error
	unmetered func(func(bool))
	cutStream func() error
	// info stands in for rauc info: a bundle's version ("" unknown).
	info func(path string) string
	// sideloaded, when set (tests), hears that the computer was told how
	// a sideload ended.
	sideloaded func()
	// out is what RAUC said as the last install failed.
	out string
	// proxy: what an install from a server downloads through
	// (updateproxy.go).
	proxy *installProxy
	// The install going on: its version and release notes, the bundles
	// left to try (the incremental one first), whether they are
	// restricted, the network retries so far and when the next is due,
	// RAUC's last percent, and who to answer (none for an automatic
	// install) and whether it is the night's (updatenight.go). A check
	// meanwhile may replace the offer.
	version    string
	notes      string
	plan       []string
	restricted bool
	retries    int
	retryAt    time.Time
	percent    int
	automatic  bool
	night      bool
	reply      func(any, error)
	auto       autoUpdate
	// An install being stopped (updateauto.go, or by the user): why, since
	// when, whether its download was ended, and a look at the network under
	// way and when the last began; one stopped, paused: why, and when its
	// conditions were last checked.
	stopping  string
	stopAt    time.Time
	streamCut bool
	watching  bool
	watchAt   time.Time
	paused    string
	pausedAt  time.Time
	// left: how the last install before this start ended (updateleft.go);
	// taken: the install RAUC went on with as the shell restarted, until
	// RAUC says how it ended, when RAUC was last asked and whether its
	// answer is awaited.
	left    leftOff
	taken   *installing
	askedAt time.Time
	asking  bool
	// day: the day report waiting for its day to pass (updatereport.go).
	day *updateReport
	// trial: the restart of a slot on trial that failed its health check
	// (updatetrial.go).
	trial trialRestart
}

func (u *updater) init() {
	if u.rauc == "" {
		u.rauc = "rauc"
	}
	if u.slots == "" {
		u.slots = "/var/lib/slots"
	}
	if u.deltaLog == "" {
		u.deltaLog = "/run/phone-ota-delta.log"
	}
	if u.stopFile == "" {
		u.stopFile = "/run/phone-ota-delta.stop"
	}
	if u.state == "" {
		u.state = "idle"
	}
}

func (c *Core) updateStatus() UpdateStatus {
	u := &c.update
	u.init()
	s := UpdateStatus{Version: shownVersion(), State: u.state, Error: u.err, Held: u.held, Rollout: u.rollout,
		Automatic: u.automatic && u.state == "installed", Tonight: u.auto.Tonight}
	if u.offer != nil {
		o := *u.offer
		o.Notes, o.NotesL10n = offerNotes(u.offer, i18n.Lang()), nil
		s.Available = &o
	}
	if u.state == "idle" {
		s.Paused, s.PausedByUser = pauseText(u.paused), u.paused == userPause
		switch u.left.why {
		case "":
		case "updated":
			s.Updated = &UpdateDone{Version: u.left.version, Notes: u.left.notes}
		default:
			s.State, s.Error = "failed", u.left.text()
		}
	}
	c.nightStatus(&s)
	if u.state == "installing" {
		s.Progress = &UpdateProgress{Percent: u.percent}
		if len(u.plan) > 1 {
			if raw, err := os.ReadFile(u.deltaLog); err == nil {
				p := delta.ParseLog(raw)
				s.Progress.Done, s.Progress.Total, s.Progress.Resumed = p.Done, p.Total, p.Resumed
			}
		}
		if !u.retryAt.IsZero() {
			s.Retry = &UpdateRetry{Attempt: u.retries, Of: updateRetries, At: c.clockText(u.retryAt)}
		}
	}
	boot, _, err := bootstate.Read(u.slots)
	if _, lerr := exec.LookPath(u.rauc); err != nil || (lerr != nil && u.install == nil) {
		return s
	}
	s.Supported = true
	s.Slot, s.Good = boot.Booted, boot.Good
	if boot.Slot != "" && boot.Slot != boot.Booted {
		s.Pending = boot.Slot
	}
	if onTrial(s) {
		s.TrialFailed = u.trial.text()
	}
	return s
}

// updateCheck reads the update server's latest.json.
func (c *Core) updateCheck(reply func(any, error)) {
	if c.cfg.UpdateURL == "" {
		reply(nil, errors.New("no update server is configured"))
		return
	}
	base := strings.TrimSuffix(c.cfg.UpdateURL, "/") + "/latest.json"
	bucket := c.updateBucket()
	key, err := updateServerKey(c.cfg.UpdateKey)
	if err != nil {
		reply(nil, err)
		return
	}
	seenPath := filepath.Join(c.cfg.StateDir, "shell", "update-issued")
	c.update.init()
	go func() {
		offer, err := fetchOffer(base, key, seenPath, time.Now())
		c.Post(func() {
			if err == nil {
				c.update.offer, c.update.held, c.update.rollout = offer, "", rolloutOf(offer, bucket)
				if why := held(offer, bucket); why != "" {
					c.update.offer, c.update.held = nil, why
					c.log.Printf("system update: %s %s held: %s", offer.Version, offer.URL, why)
				} else if releaseVersion.MatchString(SystemVersion) && !versionNewer(offer.Version, SystemVersion) {
					c.update.offer, c.update.held, c.update.rollout = nil, tr.T("Already the latest version (%s)", SystemVersion), nil
				} else if offer.Delta = pickDelta(offer.Deltas, SystemVersion, runningRootHash(c.update.slots)); offer.Delta != nil {
					c.log.Printf("system update: %s from %s incrementally (%s)", offer.Version, offer.Delta.From, offer.Delta.URL)
				}
				if c.update.paused != "" {
					c.keepPause()
				}
			}
			reply(c.updateStatus(), err)
		})
	}()
}

// pickDelta is the incremental bundle for the system this phone runs: by
// the root hash of its slot image where the server gives one (an image is
// that exactly), else by its release version; nil for the full bundle.
func pickDelta(deltas []updateDelta, version, rootHash string) *updateDelta {
	for i := range deltas {
		d := &deltas[i]
		switch {
		case d.FromRootHash != "":
			if rootHash != "" && strings.EqualFold(d.FromRootHash, rootHash) {
				return d
			}
		case d.From != "" && d.From == version && releaseVersion.MatchString(version):
			return d
		}
	}
	return nil
}

// runningRootHash is the verity root hash of the slot running, from its
// descriptor in the state partition ("" when there is none).
func runningRootHash(slots string) string {
	boot, _, err := bootstate.Read(slots)
	if err != nil || boot.Booted == "" {
		return ""
	}
	desc, err := os.ReadFile(filepath.Join(slots, "rootfs_"+boot.Booted+".verity"))
	if err != nil {
		return ""
	}
	d, err := verity.ParseDescriptor(desc)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(d.RootHash[:])
}

// offerNotes are the offer's release notes in lang, or in the language it
// falls back to (zh-Hant to zh-Hans), else the notes as the server wrote
// them.
func offerNotes(o *updateOffer, lang string) string {
	for _, l := range i18n.Chain(lang) {
		if n := strings.TrimSpace(o.NotesL10n[l]); n != "" {
			return n
		}
	}
	return o.Notes
}

// held says why a phone in bucket (0–9999) does not get the offer yet, ""
// when it does.
func held(o *updateOffer, bucket int) string {
	switch {
	case o.Paused:
		return tr.T("This version is paused; check again later")
	case o.Rollout != nil && float64(bucket) >= *o.Rollout*100:
		return tr.T("This version is rolling out in stages (%g%%); this device's turn has not come yet", *o.Rollout)
	}
	return ""
}

// rolloutOf is o's staged rollout for a phone in bucket, whose turn comes
// by the next whole percent above it (by the share now where it has come);
// nil when o goes to every phone or is paused.
func rolloutOf(o *updateOffer, bucket int) *UpdateRollout {
	if o.Rollout == nil || o.Paused || *o.Rollout >= 100 {
		return nil
	}
	turn := float64(bucket/100 + 1)
	if float64(bucket) < *o.Rollout*100 {
		turn = min(turn, *o.Rollout)
	}
	return &UpdateRollout{Version: o.Version, Share: *o.Rollout, Turn: turn}
}

// releaseVersion is a release's version (make release, PHONE_VERSION); a
// development build's ("0.6 (prototype)") is not, and is offered any version.
var releaseVersion = regexp.MustCompile(`^\d+(\.\d+)*(-[0-9A-Za-z.]+)?$`)

// versionNewer: a is a later release than b, comparing dot-separated
// numbers (0.10.0 after 0.9.2); a pre-release (0.8.0-rc1) comes before its
// release. A release's own image refuses older bundles in RAUC too
// (min-bundle-version), whatever latest.json says.
func versionNewer(a, b string) bool {
	core := func(v string) ([]string, string) {
		c, pre, _ := strings.Cut(v, "-")
		return strings.Split(c, "."), pre
	}
	ac, apre := core(a)
	bc, bpre := core(b)
	part := func(p []string, i int) string {
		if i < len(p) {
			return p[i]
		}
		return "0"
	}
	for i := 0; i < max(len(ac), len(bc)); i++ {
		x, y := part(ac, i), part(bc, i)
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		if xerr != nil || yerr != nil {
			if x != y {
				return x > y
			}
			continue
		}
		if xn != yn {
			return xn > yn
		}
	}
	switch {
	case apre == bpre:
		return false
	case apre == "":
		return true
	case bpre == "":
		return false
	}
	return apre > bpre
}

// updateBucket is this phone's place in staged rollouts, drawn once and
// kept with the data both system slots share.
func (c *Core) updateBucket() int {
	path := c.bucketPath()
	var b int
	if raw, err := os.ReadFile(path); err == nil {
		if _, err := fmt.Sscan(string(raw), &b); err == nil && b >= 0 && b < 10000 {
			return b
		}
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(10000))
	b = int(n.Int64())
	_ = statefile.Write(path, []byte(fmt.Sprintln(b)), 0o600)
	return b
}

func (c *Core) bucketPath() string { return filepath.Join(c.cfg.StateDir, "shell", "update-bucket") }

// offerMaxAge: a signed latest.json older than this is refused, so a
// server or mirror that stopped being updated cannot keep a phone on an old
// release by serving yesterday's answer.
const offerMaxAge = 7 * 24 * time.Hour

// checkOfferSignature: with keys set, latest.json must carry X-Offer-Issued
// and X-Offer-Signature (Ed25519 over ota.OfferMessage) by the key
// X-Offer-Key names (any of keys without it), not be older than
// offerMaxAge, and not older than the last one this phone accepted
// (seenPath keeps that time; locked, statefile.ErrLocked, nothing is
// accepted).
func checkOfferSignature(keys keyset.Set, h http.Header, body []byte, seenPath string, now time.Time) error {
	if keys == nil {
		return nil
	}
	issued, err := ota.VerifyHeaders(h, keys, func(at int64) []byte { return ota.OfferMessage(at, body) })
	if err != nil {
		return fmt.Errorf("update server: latest.json is not signed by the update server's key: %w", err)
	}
	at := time.Unix(issued, 0)
	switch {
	case now.Sub(at) > offerMaxAge:
		return fmt.Errorf("update server: latest.json was signed %s, too long ago", at.Format(time.DateOnly))
	case at.Sub(now) > 24*time.Hour:
		return errors.New("update server: latest.json is signed in the future (is the clock right?)")
	}
	var last int64
	switch _, err := statefile.ReadJSON(seenPath, &last); {
	case errors.Is(err, statefile.ErrLocked):
		return fmt.Errorf("update server: the last latest.json accepted is not known: %w", err)
	case err == nil && issued < last:
		return errors.New("update server: latest.json is older than one already seen")
	}
	_ = statefile.WriteKeep(seenPath, []byte(strconv.FormatInt(issued, 10)+"\n"), 0o600)
	return nil
}

func fetchOffer(manifest string, key keyset.Set, seenPath string, now time.Time) (*updateOffer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifest, nil)
	if err != nil {
		return nil, err
	}
	ota.SetTrusts(req.Header, key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update server: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("update server: %w", err)
	}
	if err := checkOfferSignature(key, resp.Header, body, seenPath, now); err != nil {
		return nil, err
	}
	var o updateOffer
	if err := json.Unmarshal(body, &o); err != nil {
		return nil, fmt.Errorf("update server: %w", err)
	}
	ref, err := url.Parse(o.URL)
	if err != nil || o.URL == "" {
		return nil, errors.New("update server: no bundle")
	}
	base, _ := url.Parse(manifest)
	o.URL = base.ResolveReference(ref).String()
	deltas := o.Deltas
	o.Deltas, o.Delta = nil, nil
	for _, d := range deltas {
		if ref, err := url.Parse(d.URL); err == nil && d.URL != "" {
			d.URL = base.ResolveReference(ref).String()
			o.Deltas = append(o.Deltas, d)
		}
	}
	return &o, nil
}

// updateInstall streams the offered bundle into the other slot (rauc
// install verifies it first); the request is answered when it is done. An
// incremental bundle that does not install is followed by the full one.
func (c *Core) updateInstall(reply func(any, error)) {
	u := &c.update
	u.init()
	st := c.updateStatus()
	switch {
	case !st.Supported:
		reply(nil, errors.New("this device has no A/B system slots"))
		return
	case u.offer == nil:
		reply(nil, errors.New("check for an update first"))
		return
	case u.state == "installing":
		reply(nil, errors.New("an update is being installed"))
		return
	case onTrial(st):
		u.state, u.err, u.left = "failed", firstNonEmpty(st.TrialFailed, tr.T("The new system is still on trial; install once it is confirmed, a few minutes after the restart")), leftOff{}
		c.log.Printf("system update: not installed: slot %s is on trial, slot %s the last good one", st.Slot, st.Good)
		reply(c.updateStatus(), errors.New(u.err))
		return
	}
	if pw := c.power(); !pw.Unknown && !pw.Charging && pw.Level < updateBattery {
		u.state, u.err, u.left = "failed", tr.T("The battery is at %d%%: charge it to %d%% or connect the charger to install the update", pw.Level, updateBattery), leftOff{}
		c.log.Printf("system update: not installed: the battery is at %d%% and not charging", pw.Level)
		reply(c.updateStatus(), errors.New(u.err))
		return
	}
	if free, ok := c.slotsRoom(); !ok {
		u.state, u.err, u.left = "failed", tr.T("Not enough storage: %s free, about %s needed. Free some space and try again.", sizeText(free), sizeText(updateSpace)), leftOff{}
		c.log.Printf("system update: not installed: %s free where the slots' state is (%s)", sizeText(free), u.slots)
		reply(c.updateStatus(), errors.New(u.err))
		return
	}
	if u.auto.Night != nil {
		u.auto.Night = nil
		c.saveAutoUpdate()
		c.log.Printf("system update: installing now instead of tonight")
	}
	c.startInstall(reply)
}

// onTrial: the system running is not yet marked good. An install writes the
// other slot, the last good one, which RAUC's marking bad leaves good: a
// power cut or a failure while it is half written, and a trial that then
// fails, would leave no slot to go back to.
func onTrial(st UpdateStatus) bool {
	return st.Supported && st.Good != "" && st.Good != st.Slot
}

// userPause is why an install the user paused waits.
const userPause = "by the user"

// updatePause stops the install running where it goes on from, as an
// automatic install stops (stopInstall), the user's or an automatic one;
// it waits, paused, until the user installs again, and the install's own
// request is answered then. A download that does not go through the shell
// cannot be stopped.
func (c *Core) updatePause(reply func(any, error)) {
	u := &c.update
	u.init()
	switch {
	case u.state != "installing":
		reply(nil, errors.New("no update is being installed"))
		return
	case !u.retryAt.IsZero():
		u.retryAt = time.Time{}
		c.installPaused(userPause)
	case u.stopping != "":
		u.stopping = userPause
	case u.taken != nil, len(u.plan) == 1 && u.proxy == nil && u.cutStream == nil:
		reply(nil, errors.New(tr.T("This download cannot be paused")))
		return
	default:
		c.stopInstall(userPause)
	}
	if u.night && u.auto.Night != nil {
		// The user's pause of the night's install drops tonight too.
		u.auto.Night = nil
		c.saveAutoUpdate()
	}
	reply(c.updateStatus(), nil)
}

// updateSpace: the free space an install needs where RAUC and phone-ota
// keep the slots' state (u.slots; on a phone without a state partition,
// the data partition): the new slot's descriptor, signature and vbmeta,
// the boot state and an incremental bundle's checkpoint, each written
// through a temporary file. The slot is a partition of its own and the
// bundle streams into it: no copy of it is kept on the phone. The shell's
// own records have their room (updateleft.go).
const updateSpace = 4 << 20

// slotsFree reads the free bytes of the file system dir is on, as root
// sees them (RAUC and the shell are root: ext4's reserve is theirs).
var slotsFree = func(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bfree * uint64(st.Bsize), nil
}

// slotsRoom: the bytes free where the slots' state is, and whether an
// install has room there (it has when they cannot be read).
func (c *Core) slotsRoom() (uint64, bool) {
	free, err := slotsFree(c.update.slots)
	return free, err != nil || free >= updateSpace
}

// startInstall installs the offer, its incremental bundle first if it has
// one; reply hears how it ended (nil: an automatic install, which posts a
// notification instead).
func (c *Core) startInstall(reply func(any, error)) {
	u := &c.update
	u.state, u.err, u.reply, u.automatic, u.night, u.retries, u.version = "installing", "", reply, reply == nil, false, 0, u.offer.Version
	u.notes, u.paused, u.restricted, u.left = offerNotes(u.offer, i18n.Lang()), "", u.offer.Restricted, leftOff{}
	u.plan = []string{u.offer.URL}
	if d := u.offer.Delta; d != nil {
		u.plan = []string{d.URL, u.offer.URL}
	}
	c.keepPause()
	c.noteInstalling(true)
	c.installNext()
}

var raucPercent = regexp.MustCompile(`^\s*(\d{1,3})% `)

// installNext runs the first install of the plan.
func (c *Core) installNext() {
	u := &c.update
	target, run := u.plan[0], u.install
	if run == nil {
		rauc := u.rauc
		run = func(url string, line func(string)) (string, error) { return raucInstall(rauc, url, line) }
	}
	u.percent, u.retryAt = 0, time.Time{}
	u.stopping, u.streamCut = "", false
	_ = os.Remove(u.stopFile)
	if len(u.plan) > 1 {
		// What an earlier install's hook left must not read as this one's.
		_ = os.Remove(u.deltaLog)
	}
	c.postFrame()
	c.log.Printf("system update: installing %s%s", target, map[bool]string{true: " (automatic)"}[u.automatic])
	from, proxyErr := target, error(nil)
	var p *installProxy
	if u.restricted || strings.Contains(target, "://") {
		var fetch tokenFetch
		if u.restricted {
			fetch = func(ctx context.Context, cl *http.Client) (string, time.Duration, error) {
				return c.bundleToken(ctx, cl, target)
			}
		}
		var err error
		switch p, err = newInstallProxy(target, fetch, u.automatic || u.restricted); {
		case err == nil:
			u.proxy, from = p, p.url
			p.logTo(c.log)
		case u.restricted:
			proxyErr = err
		default:
			c.log.Printf("system update: %s straight from the server: %v", target, err)
		}
	}
	full := len(u.plan) == 1
	go func() {
		err := proxyErr
		if err == nil && p != nil {
			err = p.ready()
		}
		if err != nil {
			c.Post(func() { c.installEnded(target, err.Error(), &bundleError{err}) })
			return
		}
		out, err := run(from, func(line string) {
			if m := raucPercent.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[1])
				c.Post(func() { u.percent = min(n, 100) })
			}
		})
		// A full bundle's stream that broke seldom says so: RAUC reports an
		// I/O error, a chunk found nowhere, or nothing it names (an
		// incremental bundle's applier says so in the hook's log).
		if k := raucKind(out); err != nil && (k == "damaged" || k == "" && full) {
			if gone := bundleGone(from); gone != nil {
				out += fmt.Sprintf("The download stopped: the update server does not give the bundle (%v)\n", gone)
			}
		}
		c.Post(func() { c.installEnded(target, out, err) })
	}()
}

// installEnded goes on from one install of the plan: done, paused after an
// automatic install stopped on purpose, tried again after a download that
// stopped (or a restricted bundle's token not had) and once after a full
// bundle not read whole, the full bundle after an incremental one that did
// not install, or failed.
func (c *Core) installEnded(target, out string, err error) {
	u := &c.update
	var hookLog []byte
	if len(u.plan) > 1 {
		hookLog, _ = os.ReadFile(u.deltaLog)
	}
	stopping := u.stopping
	u.stopping, u.streamCut = "", false
	_ = os.Remove(u.stopFile)
	if u.proxy != nil {
		if err != nil && !errors.Is(err, errNotForDevice) && u.proxy.refused() {
			err = &bundleError{errNotForDevice}
		}
		u.proxy.close()
		u.proxy = nil
	}
	switch {
	case err != nil && stopping != "":
		c.log.Printf("system update: %s stopped (%s)", target, lastLines(out, 3))
		c.installPaused(stopping)
		return
	case err == nil:
		u.state, u.plan = "installed", nil
		c.noteInstalling(false)
		c.log.Printf("system update installed")
		st := c.updateStatus()
		c.rememberInstall(updateReport{Version: u.version, Slot: st.Pending, Server: c.cfg.UpdateURL, At: time.Now(), Notes: u.notes})
		if u.reply != nil {
			u.reply(st, nil)
		} else {
			c.autoInstalled()
		}
		u.reply = nil
		return
	case errors.Is(err, errNotForDevice):
		// Nor would the full bundle (restricted as well) be given.
	case u.retries < updateRetries && (bundleFailed(err) || downloadStopped(out, hookLog) || u.retries > 0 && stillDown(out, hookLog)):
		c.installLater(fmt.Sprintf("the download of %s stopped (%s)", target, lastLines(out, 3)))
		return
	case u.retries == 0 && len(u.plan) == 1 && raucKind(out) == "damaged":
		// The server gave the bundle when asked (installNext): it is
		// damaged, or the network came back just before the question.
		// Damaged, it fails the same way again.
		c.installLater(fmt.Sprintf("%s was not read whole though the server gives it (%s)", target, lastLines(out, 3)))
		return
	case len(u.plan) > 1:
		c.log.Printf("system update: the incremental bundle did not install (%s); installing %s", lastLines(out, 3), u.plan[1])
		u.plan = u.plan[1:]
		c.installNext()
		return
	}
	u.state, u.err, u.plan, u.out = "failed", installError(out, err), nil, out
	c.noteInstalling(false)
	c.log.Printf("system update failed (%s; rauc: %s): %s", u.err, firstNonEmpty(raucKind(out), "other"), strings.TrimSpace(out))
	if u.reply != nil {
		u.reply(c.updateStatus(), errors.New(u.err))
	} else {
		c.autoFailed()
	}
	u.reply = nil
}

// installLater has the install that failed, for why, tried again later.
func (c *Core) installLater(why string) {
	u := &c.update
	u.retries++
	u.retryAt = c.now().Add(updateRetryBase << (2 * (u.retries - 1)))
	c.log.Printf("system update: %s; trying again at %s (%d of %d)", why, u.retryAt.Format(time.TimeOnly), u.retries, updateRetries)
	c.postFrame()
}

// retryInstall starts the retry that is due (the shell's tick); an
// automatic install goes on only while the phone still meets its
// conditions.
func (c *Core) retryInstall() {
	u := &c.update
	if u.state != "installing" || u.retryAt.IsZero() || c.now().Before(u.retryAt) {
		return
	}
	if !u.automatic {
		c.installNext()
		return
	}
	u.retryAt = time.Time{}
	c.autoConditions(func(why string) {
		if u.state != "installing" || len(u.plan) == 0 {
			return
		}
		if why != "" {
			c.installPaused(why)
			return
		}
		c.installNext()
	})
}

// raucInstall runs rauc install, handing over its output line by line as it
// comes (its progress: "NN% <step>").
func raucInstall(rauc, url string, line func(string)) (string, error) {
	cmd := exec.Command(rauc, "install", url)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	var out strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Split(scanLinesOrCR)
		for sc.Scan() {
			out.WriteString(sc.Text() + "\n")
			line(sc.Text())
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := cmd.Run()
	_ = pw.Close()
	<-done
	return out.String(), err
}

// scanLinesOrCR splits at a newline or a carriage return (a progress line
// redrawn in place).
func scanLinesOrCR(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// downloadStopped: the install failed because the bundle stopped arriving
// (RAUC's download, or the payload under an incremental bundle's hook, as
// its applier logs it), not because of what the bundle holds.
func downloadStopped(out string, hookLog []byte) bool {
	return delta.ParseLog(hookLog).Stalled || raucKind(out) == "download"
}

// stillDown: a retry of a stopped download that failed before the bundle's
// hook ran, for no reason RAUC names. The network is most likely still
// away: RAUC fetching the bundle from a server that does not answer says
// only that the install failed.
func stillDown(out string, hookLog []byte) bool {
	return len(bytes.TrimSpace(hookLog)) == 0 && raucKind(out) == ""
}

// lastLines: out's last n lines, on one line for the log.
func lastLines(out string, n int) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], " | ")
}

var urlInText = regexp.MustCompile(`\bhttps?://\S+`)

// raucKind is why RAUC refused or failed: signature, version, compatible,
// toolarge, storage, download, damaged or "" (anything else). The
// bundle's URL in its messages says nothing of the network. Toolarge is
// the image not fitting the slot: RAUC measures the slot before writing,
// and a write past its end is out of space (RAUC's own status file out of
// space is not the slot's, and says so). Storage is the slot's device
// failing a write or a sync; RAUC's copy names the side that failed
// (GLib's "Error writing to file descriptor", "Error reading from file").
// Damaged is the bundle not read: dm-verity refusing data that is not
// what was signed, or a stream that broke after RAUC's own retries
// (installNext asks the server which). The adaptive copy drops the I/O
// error and says only that no source had a chunk, which the bundle always
// has when it can be read.
func raucKind(out string) string {
	low := strings.ToLower(urlInText.ReplaceAllString(raucFailure(out), ""))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("signature", "certificate", "verif"):
		return "signature"
	case has("version mismatch"):
		return "version"
	case has("compatible"):
		return "compatible"
	case has("is too small for image", "is larger than size-limit"),
		has("no space left on device") && has("failed updating slot", "error writing to file descriptor"):
		return "toolarge"
	case has("error writing to file descriptor", "syncing content to disk failed", "syncing content to slot failed"):
		return "storage"
	case has("download", "http", "connect", "timed out", "timeout", "network", "resolve", "nbd", "curl", "stream bundle"):
		return "download"
	case has("input/output error", "no chunk with required hash"):
		return "damaged"
	}
	return ""
}

// raucFailure: RAUC's output without the progress of the steps that went
// well (" 20% Verifying signature" is in every install's), only its errors
// and the steps that failed.
func raucFailure(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if !raucPercent.MatchString(l) || strings.HasSuffix(strings.TrimSpace(l), " failed.") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// bundleGone: why the server does not give the first byte of the bundle,
// nil if it does or the bundle is not on a server.
func bundleGone(bundle string) error {
	if !strings.HasPrefix(bundle, "http://") && !strings.HasPrefix(bundle, "https://") {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bundle, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return errors.New(resp.Status)
	}
	_, err = io.ReadFull(resp.Body, make([]byte, 1))
	return err
}

// installError is the user's reading of why an install failed: the
// restricted bundle not given to this phone, or not got as a download
// that failed, else RAUC's.
func installError(out string, err error) string {
	switch {
	case errors.Is(err, errNotForDevice):
		return tr.T("This update is not for this device")
	case bundleFailed(err):
		return tr.T("Downloading the update failed")
	}
	return raucError(out)
}

// raucError is the user's reading of why RAUC refused or failed.
func raucError(out string) string {
	switch raucKind(out) {
	case "signature":
		return tr.T("The update's signature is not trusted; it was not installed")
	case "version":
		return tr.T("This update is older than the system on the phone and cannot be installed")
	case "compatible":
		return tr.T("This update is not for this device")
	case "toolarge":
		return tr.T("This update is larger than the phone's system partition, so it was not installed. Freeing storage does not help; wait for a corrected update.")
	case "storage":
		return tr.T("The phone's storage failed while the update was written; the current system is unchanged. Restart the phone and install again; if it fails again, have the phone checked.")
	case "download":
		return tr.T("Downloading the update failed")
	case "damaged":
		return tr.T("The update is damaged; it was not installed")
	}
	return tr.T("Installation failed")
}

// updateReboot restarts into the newly installed slot, answering with the
// status once systemd took the restart, or why the phone did not restart.
func (c *Core) updateReboot(reply func(any, error)) {
	if c.update.state != "installed" {
		reply(nil, errors.New("no update is waiting for a restart"))
		return
	}
	c.restartIntoUpdate("Settings", func(err error) { reply(c.updateStatus(), err) })
}

// restartIntoUpdate restarts into the newly installed slot; then, when
// set, hears on the loop whether systemd took the restart (nil) or the
// system refused it, said for the user (the update stays installed).
func (c *Core) restartIntoUpdate(why string, then func(error)) {
	c.log.Printf("system update: restarting into the new slot (%s)", why)
	c.systemReboot(func(err error) {
		if err != nil {
			c.log.Printf("system update: the phone did not restart into the new slot: %v", err)
			err = errors.New(tr.T("The phone could not restart just now; the update stays installed. Try again in a moment."))
		}
		if then != nil {
			then(err)
		}
	})
}

// systemReboot restarts the phone; done hears on the loop whether systemd
// took the restart (nil) or the system refused it.
func (c *Core) systemReboot(done func(error)) {
	if c.update.restart != nil {
		done(c.update.restart())
		return
	}
	go func() {
		out, err := exec.Command("systemctl", "reboot").CombinedOutput()
		if err != nil {
			err = fmt.Errorf("systemctl reboot: %v %s", err, strings.TrimSpace(string(out)))
		}
		c.Post(func() { done(err) })
	}()
}
