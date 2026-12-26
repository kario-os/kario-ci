package shell

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// imeTimeout bounds every call to phone-imed: keys go through it, and a
// stuck input method must not freeze the Shell. After a failed call the
// built-in engine serves for imeRetry, doubling with each failure in a row
// up to imeRetryMax, so a hung imed stalls a key at most that rarely.
const (
	imeTimeout  = 2 * time.Second
	imeRetry    = 2 * time.Second
	imeRetryMax = time.Minute
)

// imeClient is the Shell's side of the input method. The engine runs in
// phone-imed when its socket exists, so a crash there does not take the
// Shell down; while imed is down or does not answer (until it restarts or
// answers again) the built-in engine takes over, without the user
// dictionary, which stays imed's, and goes on with the word imed was
// composing (resume). Without an imed socket (unit tests, minimal images)
// the built-in engine is the engine and keeps the dictionary itself.
type imeClient struct {
	sock string
	logf func(string, ...any)

	keypad ime.Keypad
	mode   ime.Mode
	fuzzy  bool

	cl    *wire.Client
	retry time.Time
	fails int
	local *ime.Engine
	// dict is local where it keeps the user dictionary (no imed), made
	// with the client: Shutdown waits for its writes from off the loop.
	dict *ime.Engine
	st   ime.State
	// word is what imed composes now, for the built-in engine to take on.
	word *imeWord
	// symbols is a pending request for the symbol table.
	symbols bool
}

// imeWord is a composition in imed: the keypad and mode it began in, and
// the keys that made it, each with the text it committed (a part of the
// input picked, the rest still composing).
type imeWord struct {
	keypad ime.Keypad
	mode   ime.Mode
	keys   []imeTyped
}

type imeTyped struct {
	key  ime.Key
	text string
}

// imeUserDict is where the built-in engine keeps the user dictionary when
// there is no imed socket: nowhere where phone-datakeys started (a board
// whose data is encrypted), whose list holds imed's socket back only
// where the dictionary's directory, ime/ in the credential class, is not
// as listed; the user's words do not go into the Shell's device class.
func imeUserDict(cfg Config) string {
	if datacrypt.Started(cfg.RunDir) {
		return ""
	}
	return filepath.Join(cfg.StateDir, "shell", "ime-user.json")
}

func newIMEClient(sock, userDict string, keypad ime.Keypad, logf func(string, ...any)) *imeClient {
	c := &imeClient{keypad: keypad, mode: ime.Zh, logf: logf}
	if _, err := os.Stat(sock); err == nil {
		c.sock = sock
	} else if userDict != "" {
		c.dict = ime.New(keypad)
		c.dict.SetUserDict(userDict)
		c.local = c.dict
	}
	c.st = ime.State{Keypad: keypad, Mode: ime.Zh, Indicator: ime.New(keypad).Indicator()}
	return c
}

func (c *imeClient) engine() *ime.Engine {
	if c.local == nil {
		c.local = ime.New(c.keypad)
	}
	return c.local
}

// flush waits up to d for the built-in engine's user dictionary to have
// what was picked; false: it is still being written.
func (c *imeClient) flush(d time.Duration) bool {
	if c == nil || c.dict == nil {
		return true
	}
	return c.dict.FlushUserDict(d)
}

// remote calls imed; false means use the built-in engine for this call. A
// composition started in the built-in engine finishes there.
func (c *imeClient) remote(method string, params, out any) bool {
	if c.sock == "" || c.local != nil && c.local.Composing() {
		return false
	}
	if c.cl == nil {
		if time.Now().Before(c.retry) {
			return false
		}
		cl, err := wire.Dial(c.sock)
		if err != nil {
			c.failed()
			return false
		}
		var st ime.State
		if err := cl.CallTimeout(svc.IMEOpen, map[string]any{"keypad": c.keypad, "mode": c.mode, "fuzzy": c.fuzzy}, &st, imeTimeout); err != nil {
			cl.Close()
			c.failed()
			return false
		}
		c.cl, c.st = cl, st
	}
	if err := c.cl.CallTimeout(method, params, out, imeTimeout); err != nil {
		c.logf("phone-imed: %v; using the built-in input method", err)
		c.cl.Close()
		c.cl = nil
		c.failed()
		return false
	}
	c.fails = 0
	return true
}

func (c *imeClient) failed() {
	c.retry = time.Now().Add(min(imeRetry<<c.fails, imeRetryMax))
	c.fails = min(c.fails+1, 8)
}

func (c *imeClient) syncLocal() *ime.Engine {
	e := c.engine()
	if e.Keypad != c.keypad {
		e.SetKeypad(c.keypad)
	}
	if e.Mode != c.mode && !e.Composing() {
		e.SetMode(c.mode)
	}
	e.Fuzzy = c.fuzzy
	return e
}

func (c *imeClient) adopt(st ime.State) {
	c.st = st
	c.keypad, c.mode = st.Keypad, st.Mode
	if st.WantSymbols {
		c.symbols = true
	}
}

func (c *imeClient) fromLocal(e *ime.Engine) {
	c.adopt(e.State())
	e.WantSymbols = false
}

type imeKeyReply struct {
	Handled bool      `json:"handled"`
	Text    string    `json:"text"`
	State   ime.State `json:"state"`
}

func (c *imeClient) Handle(k ime.Key) (bool, string) {
	var r imeKeyReply
	inImed := c.Remote() && c.st.Composing
	if c.remote(svc.IMEKey, k, &r) {
		c.typed(k, r)
		c.adopt(r.State)
		return r.Handled, r.Text
	}
	if inImed {
		return c.resume(k)
	}
	e := c.syncLocal()
	ok, text := e.Handle(k)
	c.fromLocal(e)
	return ok, text
}

// typed records k, which imed answered with r, in the word it composes;
// c.st is still what imed showed before k.
func (c *imeClient) typed(k ime.Key, r imeKeyReply) {
	switch {
	case !r.State.Composing:
		c.word = nil
		return
	case !c.st.Composing:
		c.word = &imeWord{keypad: c.st.Keypad, mode: c.st.Mode}
	case c.word == nil:
		return
	}
	c.word.keys = append(c.word.keys, imeTyped{k, r.Text})
}

// resume gives k, which imed did not answer half-way through a word, to
// the built-in engine with that word: the keys that made it go there again
// and must commit what they committed in imed. Where the built-in engine
// then shows the word as imed did, k does there what it would have done in
// imed. Where it does not (imed's user dictionary ranked the candidates), a
// k that commits text is kept from it, as it would commit a candidate the
// user did not see: the word stays for the user to pick from what shows
// now. Without the word k is kept from the field all the same (Enter would
// send the message, Backspace delete text already there).
func (c *imeClient) resume(k ime.Key) (bool, string) {
	defer func() { c.word = nil }()
	e, ok := c.retype()
	if !ok {
		c.logf("phone-imed: the built-in input method cannot take on the word being typed; it is lost")
		c.fromLocal(e)
		return true, ""
	}
	c.logf("phone-imed: the built-in input method takes on the word being typed")
	same := e.Preedit() == c.st.Preedit && slices.EqualFunc(e.Rows(), c.st.Rows, sameRow)
	handled, text := e.Handle(k)
	if text != "" && !same {
		e, _ = c.retype()
		handled, text = true, ""
	}
	c.fromLocal(e)
	return handled, text
}

// retype has the built-in engine compose the word imed was composing;
// false: there is none, or a key commits other text than in imed (the
// built-in engine took another candidate), and the engine has no word.
func (c *imeClient) retype() (*ime.Engine, bool) {
	e := c.engine()
	w := c.word
	if w == nil {
		e.Cancel()
		return e, false
	}
	e.SetKeypad(w.keypad)
	e.SetMode(w.mode)
	e.Fuzzy = c.fuzzy
	for _, t := range w.keys {
		if _, text := e.Handle(t.key); text != t.text {
			e.Cancel()
			return e, false
		}
	}
	e.WantSymbols = false
	return e, true
}

func sameRow(a, b ime.Row) bool {
	return slices.Equal(a.Items, b.Items) && a.Sel == b.Sel && a.Active == b.Active && a.Numbered == b.Numbered && a.More == b.More
}

func (c *imeClient) Tick() string {
	if !c.st.Tapping {
		return ""
	}
	var r imeKeyReply
	inImed := c.Remote()
	if c.remote(svc.IMETick, nil, &r) {
		if !r.State.Composing || r.Text != "" {
			c.word = nil
		}
		c.adopt(r.State)
		return r.Text
	}
	var e *ime.Engine
	if inImed {
		e, _ = c.retype()
		c.word = nil
	} else {
		e = c.syncLocal()
	}
	text := e.Tick()
	c.fromLocal(e)
	return text
}

func (c *imeClient) Cancel() {
	var st ime.State
	if c.remote(svc.IMECancel, nil, &st) {
		c.adopt(st)
		return
	}
	e := c.syncLocal()
	e.Cancel()
	c.fromLocal(e)
}

func (c *imeClient) reopen() {
	if c.local != nil {
		c.local.Cancel()
	}
	var st ime.State
	if c.remote(svc.IMEOpen, map[string]any{"keypad": c.keypad, "mode": c.mode, "fuzzy": c.fuzzy}, &st) {
		c.adopt(st)
		return
	}
	c.fromLocal(c.syncLocal())
}

func (c *imeClient) SetKeypad(k ime.Keypad) {
	c.keypad, c.mode = k, ime.Zh
	c.reopen()
}

func (c *imeClient) SetMode(m ime.Mode) {
	c.mode = m
	c.reopen()
}

func (c *imeClient) SetFuzzy(on bool) {
	if c.fuzzy == on {
		return
	}
	c.fuzzy = on
	c.reopen()
}

// Emoji are the emoji picked from the symbol table, newest first, used
// (when not "") recorded first: kept in the user dictionary, imed's or,
// without imed, the built-in engine's. While imed does not answer there
// are none.
func (c *imeClient) Emoji(used string) []string {
	var r struct {
		Recent []string `json:"recent"`
	}
	if c.remote(svc.IMEEmoji, map[string]string{"used": used}, &r) {
		return r.Recent
	}
	if c.dict == nil {
		return nil
	}
	if used != "" {
		c.dict.UsedEmoji(used)
	}
	return c.dict.RecentEmoji()
}

// TakeSymbols reports (once) that a key asked for the symbol table.
func (c *imeClient) TakeSymbols() bool {
	s := c.symbols
	c.symbols = false
	return s
}

func (c *imeClient) Preload() {
	if c.sock == "" {
		ime.Preload()
	}
}

func (c *imeClient) Keypad() ime.Keypad { return c.keypad }
func (c *imeClient) Mode() ime.Mode     { return c.mode }
func (c *imeClient) Composing() bool    { return c.st.Composing }
func (c *imeClient) Active() bool       { return c.st.Active }
func (c *imeClient) Rows() []ime.Row    { return c.st.Rows }
func (c *imeClient) Preedit() string    { return c.st.Preedit }
func (c *imeClient) Indicator() string  { return c.st.Indicator }
func (c *imeClient) Star() ime.Star     { return c.st.Star }
func (c *imeClient) Tapping() bool      { return c.st.Tapping }

// probe reconnects to phone-imed if it is due, without a key.
func (c *imeClient) probe() {
	if c.cl == nil {
		var st ime.State
		if c.remote(svc.IMEState, nil, &st) {
			c.adopt(st)
		}
	}
}

// Remote reports whether keys currently go to phone-imed.
func (c *imeClient) Remote() bool { return c.cl != nil && (c.local == nil || !c.local.Composing()) }

// IMERemote reports whether keys go to phone-imed; reconnect tries first
// if a reconnection is due.
func (c *Core) IMERemote(reconnect bool) bool {
	if reconnect {
		c.ime.probe()
	}
	return c.ime.Remote()
}

// IMEPid is phone-imed's process id.
func (c *Core) IMEPid() (int, error) {
	var st struct {
		Pid int `json:"pid"`
	}
	if !c.ime.remote(svc.IMEStats, nil, &st) || st.Pid == 0 {
		return 0, errors.New("phone-imed is not connected")
	}
	return st.Pid, nil
}
