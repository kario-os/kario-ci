package keystore

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/statefile"
)

// DataKeysDir is where the data classes' wrapped master keys are, and the
// software backend's secdiscardables (43-phone-partitions.md §11.4): not
// encrypted (datacrypt's list), deleted with the data salt by a factory
// reset.
func DataKeysDir(stateDir string) string { return filepath.Join(stateDir, "keystore", "data-keys") }

// The data classes' labels (Derived), each with the data salt.
var dataLabels = map[string]string{datacrypt.DE: "kario-data-de", datacrypt.CE: "kario-data-ce"}

// DataKeys are the data classes' master keys, each wrapped by the backend
// in its class's file in DataKeysDir (<class>.json, kept twice). A PIN
// change writes the new one beside it (<class>-next.json) first. Once the
// class's file holds the one wrap that stands, every other is retired
// (Backend.RetireDataKeys): a file replaced or removed leaves its blocks
// as they were, and an old wrap read back from them must not open.
type DataKeys struct {
	dir  string
	be   Backend
	salt []byte
	mu   sync.Mutex
	// remade: the device key this open made anew (Remade).
	remade *Remade
}

// OpenDataKeys is the data keys of stateDir's store, through be, without
// the rest of the store: phone-datakeys, before phone-keystored starts.
func OpenDataKeys(stateDir string, be Backend) (*DataKeys, error) {
	_, salt, remade, err := openDevice(stateDir, be)
	if err != nil {
		return nil, err
	}
	return &DataKeys{dir: stateDir, be: be, salt: salt, remade: remade}, nil
}

// Remade is the record of the device key OpenDataKeys made anew where
// there had been one, nil where it made none.
func (d *DataKeys) Remade() *Remade { return d.remade }

// DataKeys are the store's.
func (s *Store) DataKeys() *DataKeys { return s.dk }

func dataLabel(class string) (string, error) {
	if l, ok := dataLabels[class]; ok {
		return l, nil
	}
	return "", fmt.Errorf("no data class %q", class)
}

func dataKeyPath(stateDir, class string, next bool) string {
	if next {
		class += "-next"
	}
	return filepath.Join(DataKeysDir(stateDir), class+".json")
}

func (d *DataKeys) derived(label string) Derived { return Derived{Label: label, Salt: d.salt} }

// DataKeyID is the identifier of class's key as its file names it, for
// reading the policies (phone-datakeys status); its file damaged or
// missing, an error.
func DataKeyID(stateDir, class string) (datacrypt.Identifier, error) {
	if _, err := dataLabel(class); err != nil {
		return datacrypt.Identifier{}, err
	}
	var key DataKey
	_, err := statefile.ReadJSON(dataKeyPath(stateDir, class, false), &key)
	return key.ID, err
}

// DataKeyInTA says whether class's key, as its file has it, is wrapped in
// Kario's TA (teedata.go) rather than by the software backend.
func DataKeyInTA(stateDir, class string) (bool, error) {
	if _, err := dataLabel(class); err != nil {
		return false, err
	}
	path := dataKeyPath(stateDir, class, false)
	var key DataKey
	if _, err := statefile.ReadJSON(path, &key); err != nil {
		return false, err
	}
	blob, err := b64.DecodeString(key.Blob)
	if err != nil || len(blob) == 0 {
		return false, fmt.Errorf("corrupt %s", path)
	}
	return blob[0] == ta.DataVersion, nil
}

// Ensure makes class's key where it has none, wrapped under no PIN (the
// credential class's gets the lock screen PIN through ChangePIN), and
// returns its identifier. A damaged file is an error, never replaced: a
// new key would leave the data under the old one locked for good.
func (d *DataKeys) Ensure(class string) (datacrypt.Identifier, error) {
	label, err := dataLabel(class)
	if err != nil {
		return datacrypt.Identifier{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	key, err := d.read(class)
	switch {
	case err == nil:
		return key.ID, nil
	case !errors.Is(err, fs.ErrNotExist):
		return datacrypt.Identifier{}, err
	}
	if key, err = d.be.NewDataKey(d.derived(label), ""); err != nil {
		return datacrypt.Identifier{}, err
	}
	return key.ID, writeJSONKeep(dataKeyPath(d.dir, class, false), key)
}

// Current is class's key as its file has it: fs.ErrNotExist where there
// is none (a board whose data is not encrypted), an error where there is
// only the one a PIN change wrote beside it.
func (d *DataKeys) Current(class string) (DataKey, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.read(class)
}

func (d *DataKeys) read(class string) (DataKey, error) {
	cur, next := dataKeyPath(d.dir, class, false), dataKeyPath(d.dir, class, true)
	var key DataKey
	_, err := statefile.ReadJSON(cur, &key)
	if errors.Is(err, fs.ErrNotExist) {
		if _, _, nerr := statefile.Read(next, nil); !errors.Is(nerr, fs.ErrNotExist) {
			return key, fmt.Errorf("%s is missing beside %s", cur, next)
		}
	}
	return key, err
}

// Changing: a PIN change a power cut stopped left class's next key beside
// its key, and only the PIN the store has tells which of the two Add
// keeps.
func (d *DataKeys) Changing(class string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return keptThere(dataKeyPath(d.dir, class, true))
}

// Add gives class's key to the kernel (kern, the file system of mnt),
// unwrapped under pin: the lock screen PIN for a credential class key
// wrapped under one, else "". Where it does not unwrap under pin, the one
// a PIN change cut short left beside it is tried, and kept if it does (the
// PIN change wrote the new PIN): its identifier either way. The other one,
// and any other wrap a power cut left, is then retired; that failing is
// Add's error, as the next one's removal failing is.
func (d *DataKeys) Add(class, pin string, kern datacrypt.Kernel, mnt string) (datacrypt.Identifier, error) {
	label, err := dataLabel(class)
	if err != nil {
		return datacrypt.Identifier{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cur, next := dataKeyPath(d.dir, class, false), dataKeyPath(d.dir, class, true)
	var key DataKey
	if _, err := statefile.ReadJSON(cur, &key); err != nil {
		return datacrypt.Identifier{}, err
	}
	err = d.be.AddDataKey(d.derived(label), key, pin, kern, mnt)
	if err == nil {
		if err := statefile.Remove(next); err != nil {
			return key.ID, err
		}
		return key.ID, d.be.RetireDataKeys(d.derived(label), key)
	}
	if !errors.Is(err, ErrDataKeyPIN) {
		return key.ID, err
	}
	var nk DataKey
	if _, rerr := statefile.ReadJSON(next, &nk); rerr != nil {
		return key.ID, err
	}
	if err := d.be.AddDataKey(d.derived(label), nk, pin, kern, mnt); err != nil {
		return key.ID, err
	}
	return nk.ID, d.promote(class, nk)
}

// ChangePIN rewraps the credential class's key from old to pin ("" for
// none): the same key, so nothing is encrypted again. The new wrap (the
// software backend's own secdiscardable made and synced first) is written
// beside the old, then commit (the store writing the new PIN's record)
// runs, then the new one takes the old one's place and the old one is
// retired: after a power cut at any point exactly one of them unwraps
// under the PIN the store has, the old one before the commit and the new
// one after it (Add, which then retires the other). The new one not
// written, or commit failing, it is removed and retired. A next one a
// change cut short left that unwraps under old (the PIN that change
// wrote) takes the current one's place first.
func (d *DataKeys) ChangePIN(old, pin string, commit func() error) error {
	k := d.derived(dataLabels[datacrypt.CE])
	d.mu.Lock()
	defer d.mu.Unlock()
	cur, next := dataKeyPath(d.dir, datacrypt.CE, false), dataKeyPath(d.dir, datacrypt.CE, true)
	var key DataKey
	if _, err := statefile.ReadJSON(cur, &key); err != nil {
		return err
	}
	nk, err := d.be.RewrapDataKey(k, key, old, pin)
	if errors.Is(err, ErrDataKeyPIN) {
		var cut DataKey
		if _, rerr := statefile.ReadJSON(next, &cut); rerr == nil {
			if nk, err = d.be.RewrapDataKey(k, cut, old, pin); err == nil {
				key, err = cut, writeJSONKeep(cur, cut)
			}
		}
	}
	if err != nil {
		return err
	}
	undo := func(err error) error { return errors.Join(err, statefile.Remove(next), d.be.RetireDataKeys(k, key)) }
	if err := writeJSONKeep(next, nk); err != nil {
		return undo(err)
	}
	if commit != nil {
		if err := commit(); err != nil {
			return undo(err)
		}
	}
	return d.promote(datacrypt.CE, nk)
}

// promote has key, class's next one, take the current one's place, then
// retires every other wrap of the class's key.
func (d *DataKeys) promote(class string, key DataKey) error {
	if err := writeJSONKeep(dataKeyPath(d.dir, class, false), key); err != nil {
		return err
	}
	if err := statefile.Remove(dataKeyPath(d.dir, class, true)); err != nil {
		return err
	}
	return d.be.RetireDataKeys(d.derived(dataLabels[class]), key)
}
