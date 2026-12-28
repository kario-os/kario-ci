package keystore

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore/ta"
)

// The TEE backend's data keys (43-phone-partitions.md §11.5): made in
// Kario's TA and wrapped there (ta.CmdDataNew and the rest), under a key
// the TA derives from the TEE's hardware unique key, the class and a
// secret it keeps for each wrap, which RetireDataKeys has it destroy: a
// blob read back from the blocks a replaced file left, or copied off the
// phone, opens nowhere. A key leaves the TA only on its way to the kernel
// (AddDataKey). A PIN goes to the TA stretched as the software backend
// stretches it (hashPIN, peppered from the seed), its salt and rounds in
// the blob's head; a TA of protocol 1.4 counts its wrong tries, and
// refuses one during the wait after them, as the lock screen's PIN's
// (teepin.go). A blob the software backend made (dataKeyV2) stays the
// software backend's: the TA takes no key in. A factory reset ends the
// TA's keys of the installation it wipes (dataDomains).

// DataTA is Kario's TA's data keys: protocol 1.3's commands (ta.Client),
// which 1.4 counts the PINs' tries of.
type DataTA interface {
	DataNew(class, head, pin []byte) ([]byte, [ta.DataIDLen]byte, error)
	DataUnwrap(class, blob, pin []byte) ([]byte, error)
	DataRewrap(class, head, blob, old, pin []byte) ([]byte, error)
	DataRetire(class, keep []byte) error
	DataDestroy(domain []byte) error
}

func (t *teeBackend) dataTA() (DataTA, error) {
	if d, ok := t.ta.(DataTA); ok {
		return d, nil
	}
	return nil, errors.New("the TA keeps no data keys")
}

// teeClass is k's class as the TA takes it: the label, a zero, the salt.
func teeClass(k Derived) []byte {
	return append([]byte(k.Label+"\x00"), k.Salt...)
}

// TEEDataClass is class's class as Kario's TA takes it for stateDir, under
// its data salt now: the selftest's, to reach its keys in the TA.
func TEEDataClass(stateDir, class string) ([]byte, error) {
	l, err := dataLabel(class)
	if err != nil {
		return nil, err
	}
	salt, err := os.ReadFile(DataSaltPath(stateDir))
	if err != nil {
		return nil, err
	}
	return teeClass(Derived{Label: l, Salt: salt}), nil
}

// teeBlob is key's blob where the TA made it, nil where the software
// backend did. As there, the rounds are the data keys' (dataRounds).
func (t *teeBackend) teeBlob(key DataKey) ([]byte, error) {
	blob, err := b64.DecodeString(key.Blob)
	if err == nil && len(blob) > 0 && blob[0] == dataKeyV2 {
		return nil, nil
	}
	if err != nil || len(blob) != ta.DataBlobLen || blob[0] != ta.DataVersion || blob[1]&^ta.DataFlagPIN != 0 {
		return nil, errors.New("corrupt data key")
	}
	withPIN, iter := blob[1] == ta.DataFlagPIN, int(binary.BigEndian.Uint32(blob[18:22]))
	if withPIN != key.PIN || withPIN && iter != t.dataRounds() || !withPIN && iter != 0 {
		return nil, errors.New("corrupt data key")
	}
	return blob, nil
}

// teeHead is the head of a new blob for pin: the wrap is the TA's to put
// in.
func (t *teeBackend) teeHead(pin string) ([]byte, error) {
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	if pin != "" {
		head[1] = ta.DataFlagPIN
		if _, err := rand.Read(head[2:18]); err != nil {
			return nil, err
		}
		binary.BigEndian.PutUint32(head[18:22], uint32(t.dataRounds()))
	}
	return head, nil
}

// teePIN is pin stretched for k under the salt and rounds of head, nil
// for no PIN. The caller clears it.
func (t *teeBackend) teePIN(k Derived, head []byte, pin string) []byte {
	if pin == "" {
		return nil
	}
	return hashPIN(t.secret(Derived{Label: k.Label + "-pin", Salt: k.Salt}), pin, head[2:18], int(binary.BigEndian.Uint32(head[18:22])))
}

// teeErr is the TA's answer about a wrap of k's key as the data keys say
// it: a stretched PIN that does not open it (or a changed blob) is
// ErrDataKeyPIN, as the software backend's GCM failing is.
func teeErr(k Derived, err error) error {
	switch {
	case ta.IsResult(err, ta.ResultMACInvalid):
		return ErrDataKeyPIN
	case ta.IsResult(err, ta.ResultItemNotFound):
		return fmt.Errorf("the TA keeps no secret for that wrap of %s: retired, or another phone's: %w", k.Label, err)
	case ta.IsResult(err, ta.ResultAccessDenied):
		return fmt.Errorf("the TA tries no PIN of %s until the wait after its last wrong one is over: %w", k.Label, err)
	case ta.IsResult(err, ta.ResultAccessConflict):
		return fmt.Errorf("the TA checks a PIN's verifier in the domain of %s, so puts none of its keys under a PIN and tries no PIN of them there: %w", k.Label, err)
	}
	return err
}

// loadDeviceTEE is DeviceTEEPath's record, an empty one where there is
// none.
func loadDeviceTEE(path string) (deviceTEE, error) {
	rec := deviceTEE{TA: ta.UUID}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &rec); err != nil || rec.TA != ta.UUID {
			return rec, fmt.Errorf("corrupt %s", path)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return rec, err
	}
	return rec, nil
}

// keepDomain records class's domain as dataDomains does, before the TA
// keeps anything of it, but destroys no other: that is root's alone
// (ta.RootOnly), phone-datakeys' and EndInstallations' at the boot after
// a factory reset, and phone-keystored calls this.
func (t *teeBackend) keepDomain(class []byte) error {
	path := DeviceTEEPath(t.dir)
	rec, err := loadDeviceTEE(path)
	if err != nil {
		return err
	}
	mine := hex.EncodeToString(ta.DataDomain(class))
	if slices.Contains(rec.Data, mine) {
		return nil
	}
	rec.Data = append(rec.Data, mine)
	return writeJSON(path, rec)
}

// dataDomains has the TA destroy the data classes of the installations a
// factory reset ended, and records k's. DeviceTEEPath's Data lists the
// domains of the classes whose keys the TA may keep for this state
// directory, and of the PINs it checks (keepDomain), whose records
// DATA_DESTROY deletes with the wraps; every factory reset keeps the
// record (wipe.Keep) and makes a new data salt, whose first key comes
// here (phone-datakeys, as root, at the boot after the wipe: no reset
// path reaches the TA before). A recorded domain that is no class of k's
// salt is an ended installation's:
// its wraps are destroyed in the TA, so its keys open nowhere again, and
// it leaves the record; so does a PIN's domain a reset replaced
// (ReplacePIN), with the count it kept. The record is written before the
// TA makes a key of a new domain, so a power cut leaves none unrecorded; a domain
// destroyed and still recorded is destroyed again, which is no error.
// Another state directory on the same TA (the selftest's) keeps records
// of its own, and neither destroys the other's.
func (t *teeBackend) dataDomains(d DataTA, k Derived) error {
	path := DeviceTEEPath(t.dir)
	rec, err := loadDeviceTEE(path)
	if err != nil {
		return err
	}
	mine := hex.EncodeToString(ta.DataDomain(teeClass(k)))
	kept, ended, err := endedDomains(path, rec, k.Salt, mine)
	if err != nil {
		return err
	}
	if !slices.Contains(kept, mine) {
		kept = append(kept, mine)
	}
	_, err = destroyDomains(d, path, rec, kept, ended)
	return err
}

// endedDomains splits rec's domains into those of salt's installation, or
// mine, and the ended installations' and replaced PINs'.
func endedDomains(path string, rec deviceTEE, salt []byte, mine string) (kept []string, ended [][]byte, err error) {
	current := map[string]bool{mine: true}
	for _, l := range dataLabels {
		current[hex.EncodeToString(ta.DataDomain(teeClass(Derived{Label: l, Salt: salt})))] = true
	}
	for l := range teePINs {
		current[hex.EncodeToString(ta.DataDomain(pinClass(Derived{Label: l, Salt: salt}, rec.Renewed)))] = true
	}
	for _, dom := range rec.Data {
		if current[dom] {
			kept = append(kept, dom)
			continue
		}
		raw, err := hex.DecodeString(dom)
		if err != nil || len(raw) != ta.DataDomLen {
			return nil, nil, fmt.Errorf("corrupt %s: data domain %q", path, dom)
		}
		ended = append(ended, raw)
	}
	return kept, ended, nil
}

// destroyDomains has d destroy ended, then rec list kept alone; written:
// whether path was.
func destroyDomains(d DataTA, path string, rec deviceTEE, kept []string, ended [][]byte) (written bool, err error) {
	for _, raw := range ended {
		if err := d.DataDestroy(raw); err != nil {
			return false, fmt.Errorf("the data keys of the installation a factory reset ended (%x): %w", raw, err)
		}
	}
	if slices.Equal(kept, rec.Data) {
		return false, nil
	}
	rec.Data = kept
	return true, writeJSON(path, rec)
}

// EndInstallations is dataDomains at phone-keystored's start, as root
// (phone-keystored --end-installations, on every image with Kario's TA):
// the domains of the installations a factory reset ended destroyed in the
// TA, the PINs' records among them, their counts, waits and verifiers, on
// an image without phone-datakeys as well, and the domain a PIN's reset
// replaced (ReplacePIN), with the count it left behind; the record
// lists the rest, and keeps the keystore directory's owner. It dials the
// TA only where a domain ended, and ends none in a state directory with
// no record or data salt yet. It names the domains destroyed.
func EndInstallations(stateDir string, t TEE) ([]string, error) {
	path := DeviceTEEPath(stateDir)
	rec, err := loadDeviceTEE(path)
	if err != nil || len(rec.Data) == 0 {
		return nil, err
	}
	salt, err := os.ReadFile(DataSaltPath(stateDir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case len(salt) < saltLen/2:
		return nil, fmt.Errorf("corrupt data salt %s", DataSaltPath(stateDir))
	}
	kept, ended, err := endedDomains(path, rec, salt, "")
	if err != nil || len(ended) == 0 {
		return nil, err
	}
	c, _, _, err := t.open()
	if err != nil {
		return nil, fmt.Errorf("Kario's TA, to end the installations a factory reset ended: %w", err)
	}
	defer c.Close()
	d, ok := c.(DataTA)
	if !ok {
		return nil, errors.New("the TA keeps no data keys")
	}
	written, err := destroyDomains(d, path, rec, kept, ended)
	if err == nil && written {
		err = sameOwner(path, filepath.Dir(path))
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, raw := range ended {
		names = append(names, hex.EncodeToString(raw))
	}
	return names, nil
}

// sameOwner gives path dir's owner, where root wrote it.
func sameOwner(path, dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || os.Geteuid() != 0 {
		return nil
	}
	return os.Lchown(path, int(st.Uid), int(st.Gid))
}

func (t *teeBackend) NewDataKey(k Derived, pin string) (DataKey, error) {
	d, err := t.dataTA()
	if err != nil {
		return DataKey{}, err
	}
	if err := t.dataDomains(d, k); err != nil {
		return DataKey{}, err
	}
	head, err := t.teeHead(pin)
	if err != nil {
		return DataKey{}, err
	}
	stretched := t.teePIN(k, head, pin)
	defer clear(stretched)
	blob, id, err := d.DataNew(teeClass(k), head, stretched)
	if err != nil {
		return DataKey{}, err
	}
	return DataKey{Blob: b64.EncodeToString(blob), ID: id, PIN: pin != ""}, nil
}

func (t *teeBackend) AddDataKey(k Derived, key DataKey, pin string, kern datacrypt.Kernel, mnt string) error {
	blob, err := t.teeBlob(key)
	if err != nil {
		return err
	}
	if blob == nil {
		return t.software.AddDataKey(k, key, pin, kern, mnt)
	}
	if (blob[1] == ta.DataFlagPIN) != (pin != "") {
		return ErrDataKeyPIN
	}
	d, err := t.dataTA()
	if err != nil {
		return err
	}
	stretched := t.teePIN(k, blob, pin)
	defer clear(stretched)
	raw, err := d.DataUnwrap(teeClass(k), blob, stretched)
	if err != nil {
		return teeErr(k, err)
	}
	defer clear(raw)
	if datacrypt.KeyIdentifier(raw) != key.ID {
		return fmt.Errorf("corrupt data key: not the one %s names", key.ID)
	}
	id, err := kern.AddKey(mnt, raw)
	if err != nil {
		return err
	}
	if id != key.ID {
		return fmt.Errorf("the kernel names the data key %s, not %s", id, key.ID)
	}
	return nil
}

func (t *teeBackend) RewrapDataKey(k Derived, key DataKey, old, pin string) (DataKey, error) {
	blob, err := t.teeBlob(key)
	if err != nil {
		return DataKey{}, err
	}
	if blob == nil {
		return t.software.RewrapDataKey(k, key, old, pin)
	}
	if (blob[1] == ta.DataFlagPIN) != (old != "") {
		return DataKey{}, ErrDataKeyPIN
	}
	d, err := t.dataTA()
	if err != nil {
		return DataKey{}, err
	}
	head, err := t.teeHead(pin)
	if err != nil {
		return DataKey{}, err
	}
	was, now := t.teePIN(k, blob, old), t.teePIN(k, head, pin)
	defer clear(was)
	defer clear(now)
	nb, err := d.DataRewrap(teeClass(k), head, blob, was, now)
	if err != nil {
		return DataKey{}, teeErr(k, err)
	}
	return DataKey{Blob: b64.EncodeToString(nb), ID: key.ID, PIN: pin != ""}, nil
}

// RetireDataKeys has the TA destroy the secret of every wrap of k's
// class but keep's, which must be there: the one wrap that still opens.
func (t *teeBackend) RetireDataKeys(k Derived, keep DataKey) error {
	blob, err := t.teeBlob(keep)
	if err != nil {
		return err
	}
	if blob == nil {
		return t.software.RetireDataKeys(k, keep)
	}
	d, err := t.dataTA()
	if err != nil {
		return err
	}
	return teeErr(k, d.DataRetire(teeClass(k), blob[ta.DataWrapAt:ta.DataHeadLen]))
}
