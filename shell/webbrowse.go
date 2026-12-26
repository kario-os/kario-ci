package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

// What a browser needs of web nodes beyond showing a page (14 §5): the page's
// state as an event to the host app, the page controls (web.control), find
// in page, downloads into Files, file fields filled from Files and USB
// sticks, prompt() as a system screen, and the content blocker as an app
// setting.

// webEventFor tells the host app what its page is showing now: the "web"
// event, {screen, node, url, title, loading, can_back, can_forward, zoom,
// error, link, scroll}.
func (c *Core) webEventFor(wv *webView) {
	c.webEvent(wv.proc.app, wv.key, ui.WebState{URL: wv.url, Title: wv.title, Loading: wv.loading,
		CanBack: wv.canBack, CanForward: wv.canForward, Zoom: wv.zoom, Error: wv.err, Link: wv.link, Scroll: wv.scroll})
}

// webEvent sends s as the "web" event of the web node key.
func (c *Core) webEvent(a *App, key string, s ui.WebState) {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) != 3 || !a.running {
		return
	}
	s.Screen, s.Node = parts[1], parts[2]
	raw, _ := json.Marshal(s)
	a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventWeb, Value: string(raw)})
}

var webOps = map[string]bool{ui.WebReload: true, ui.WebForward: true, ui.WebBack: true, ui.WebStop: true, ui.WebZoom: true,
	ui.WebFind: true, ui.WebFindNext: true, ui.WebFindPrev: true, ui.WebFindEnd: true, ui.WebClearData: true, ui.WebSites: true,
	ui.WebFullscreen: true, ui.WebScroll: true}

var webScrolls = map[string]bool{ui.ScrollUp: true, ui.ScrollDown: true, ui.ScrollTop: true, ui.ScrollBottom: true}

// webControl runs a page control for the app on one of its own web nodes.
func (c *Core) webControl(a *App, args ui.WebControlArgs) error {
	if !webOps[args.Op] {
		return fmt.Errorf("unknown web control %q", args.Op)
	}
	if args.Op == ui.WebScroll && !webScrolls[args.Text] {
		return fmt.Errorf("unknown web scroll %q", args.Text)
	}
	wv := c.webviews[a.M.ID+"/"+args.Screen+"/"+args.Node]
	if wv == nil && args.Op == ui.WebClearData {
		return c.clearWebData(a)
	}
	if f := c.webFailed[a.M.ID]; wv == nil && f != nil && args.Op == ui.WebReload {
		delete(c.webFailed, a.M.ID)
		c.postFrame()
		return nil
	}
	if f := c.webFailed[a.M.ID]; wv == nil && f != nil {
		return errors.New(f.why)
	}
	if h, held := c.webOOM.held[a.M.ID+"/"+args.Screen+"/"+args.Node]; wv == nil && held && !h.reload {
		if args.Op == ui.WebReload {
			c.webOOMReload(a.M.ID+"/"+args.Screen+"/"+args.Node, h.src)
			return nil
		}
		return errors.New(h.why)
	}
	if wv == nil {
		return errors.New("no such web view")
	}
	// A view phone-webview refused or never answered for is opened again.
	if args.Op == ui.WebReload && wv.err != "" && wv.frames == 0 {
		c.closeWebView(wv)
		c.postFrame()
		return nil
	}
	if args.Op == ui.WebBack {
		wv.send(map[string]any{"t": ui.WebBack})
		return nil
	}
	wv.send(map[string]any{"t": "control", "op": args.Op, "text": args.Text, "value": args.Value})
	return nil
}

func (c *Core) webFound(n int) {
	if n == 0 {
		c.showToast(tr.T("Not found on the page"))
		return
	}
	c.showToast(tr.T("Found %d matches", n))
}

// webDownload takes a finished download from the web process's directory
// into Files, granted to the host app, and says so.
func (c *Core) webDownload(wv *webView, m webMsg) {
	a := wv.proc.app
	name, err := cleanFileName(m.Name)
	if err != nil || !m.OK {
		c.downloadFailed(a, m.Name, m.Name)
		return
	}
	src := filepath.Join("downloads", name)
	raw, err := c.webDataRead(a, src, maxFileBytes)
	if err != nil {
		c.log.Printf("web view %s: download %s: %v", wv.key, name, err)
		c.downloadFailed(a, name, tr.T("%s: %s", name, err.Error()))
		return
	}
	f, err := c.files.add(name, raw, c.now())
	if err != nil {
		c.downloadFailed(a, name, tr.T("%s: %s", name, err.Error()))
		return
	}
	c.files.grant(permKey(a, webOrigin(wv.origin)), f)
	c.log.Printf("web view %s: downloaded %s as %s (%d bytes)", wv.key, name, f.ID, f.Size)
	c.downloadNotif(a, ui.Notification{ID: "download:" + f.ID, Title: tr.T("Downloaded to Files"), Body: name + " · " + sizeLabel(f.Size)})
	c.showToast(tr.T("Downloaded to Files: %s", name))
	if playableVideo(name) {
		c.offerVideo(f)
	}
}

// downloadFailed says a download failed: in the host app's notice, or in a
// toast where the app gets no download notices.
func (c *Core) downloadFailed(a *App, id, body string) {
	n := ui.Notification{ID: "download:" + id, Title: tr.T("Download failed"), Body: body}
	if !c.downloadNotif(a, n) {
		c.showToast(tr.T("%s: %s", n.Title, n.Body))
	}
}

// downloadNotif posts a download's notice in the name of the app showing
// the page, as that app's own notification (22 §6): an installed app needs
// the notifications permission, and none is posted once the user switched
// the app's notifications off. The system's apps need no permission (the
// browser declares none). It says whether it posted.
func (c *Core) downloadNotif(a *App, n ui.Notification) bool {
	if a.M.installed && !a.M.Has(ui.PermNotify) || c.notifsOff(a) {
		c.appLogf(a, "%s: download notice not posted: no notifications permission or the user switched them off", a.M.ID)
		return false
	}
	c.addNotif(a, n)
	return true
}

func readLimited(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readAllLimited(f, max)
}

func readAllLimited(f io.Reader, max int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("files are at most %d MB", max>>20)
	}
	return raw, nil
}

// The app's web data directory is its web process's to change: the Shell
// reaches what is in it through an os.Root (a link out of it, the
// downloads or uploads folder made one included, is not followed) and
// only to a regular file, opened without waiting (a FIFO would hold the
// loop until someone opened its other end).

// webDataOpen opens name in the app's web data directory.
func (c *Core) webDataOpen(a *App, name string, flag int) (*os.File, error) {
	root, err := os.OpenRoot(c.webData(a))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if flag&os.O_CREATE != 0 {
		if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return nil, err
		}
	}
	f, err := root.OpenFile(name, flag|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a file", name)
	}
	return f, nil
}

// webDataRead reads name, at most max bytes, and removes it.
func (c *Core) webDataRead(a *App, name string, max int64) ([]byte, error) {
	f, err := c.webDataOpen(a, name, os.O_RDONLY)
	if root, err := os.OpenRoot(c.webData(a)); err == nil {
		_ = root.Remove(name)
		root.Close()
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readAllLimited(f, max)
}

// webDataWrite writes name.
func (c *Core) webDataWrite(a *App, name string, raw []byte) error {
	f, err := c.webDataOpen(a, name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// webChooseFile fills a page's file field: the user's files of the types it
// takes, on the USB sticks and in Files, in a system menu naming the page;
// the one picked is copied where the web process can read it, and one of
// Files granted to the page's origin.
func (c *Core) webChooseFile(wv *webView, m webMsg) {
	a := wv.proc.app
	done := func(names []string) {
		wv.send(map[string]any{"t": "files", "id": m.ID, "names": names})
	}
	origin := webOrigin(wv.origin)
	es := c.stickPlaces(&stickChoice{types: m.Types, max: maxFileBytes, by: "web view " + wv.key,
		title: func(place string) string { return tr.T("Choose a file on “%s” · for %s", place, wv.who()) },
		read:  func(f *os.File, _ ui.FileItem) (any, error) { return readOnStick(f, maxFileBytes) },
		got: func(it ui.FileItem, v any, err error) {
			if err == nil {
				raw, _ := v.([]byte)
				err = c.webDataWrite(a, filepath.Join("uploads", it.Name), raw)
			}
			if err != nil {
				c.log.Printf("web view %s: upload from USB storage: %v", wv.key, err)
				done(nil)
				return
			}
			done([]string{it.Name})
		},
		back: func() { c.webChooseFile(wv, m) }})
	for i := len(c.files.Items) - 1; i >= 0; i-- {
		f := c.files.Items[i]
		if !matchesTypes(f, m.Types) || !f.inMemory() {
			continue
		}
		es = append(es, menuEntry{group: tr.T("Files"), label: f.Name + " · " + sizeLabel(f.Size), find: f.Name, run: func() {
			raw, err := os.ReadFile(c.files.path(f))
			if err == nil {
				err = c.webDataWrite(a, filepath.Join("uploads", f.Name), raw)
			}
			if err != nil {
				c.log.Printf("web view %s: upload %s: %v", wv.key, f.ID, err)
				done(nil)
				return
			}
			c.files.grant(permKey(a, origin), f)
			c.log.Printf("web view %s: picked file %s for the page", wv.key, f.ID)
			done([]string{f.Name})
		}})
	}
	if len(es) == 0 {
		c.showToast(tr.T("There is no file in “Files” to choose"))
		done(nil)
		return
	}
	c.pushOverlay(&menuOverlay{title: tr.T("Choose a file · for %s", wv.who()), entries: es, onCancel: func() { done(nil) }})
}

// webSite is one site with data in an app's web process ("sites").
type webSite struct {
	Name  string   `json:"name"`
	Types []string `json:"types"`
}

// siteDataNames are English, translated when shown.
var siteDataNames = map[string]string{"cookies": "Cookie", "storage": "Website storage", "cache": "Cache"}

// webSites shows the sites that keep data for the app, on the system's
// screen; picking one deletes its data after the user confirms.
func (c *Core) webSites(wv *webView, sites []webSite) {
	if len(sites) == 0 {
		c.showToast(tr.T("No site keeps data"))
		return
	}
	var es []menuEntry
	for _, s := range sites {
		var kinds []string
		for _, t := range s.Types {
			if n := siteDataNames[t]; n != "" {
				kinds = append(kinds, tr.T(n))
			}
		}
		name := s.Name
		es = append(es, menuEntry{group: tr.T("Sites keeping data"), label: name + " · " + strings.Join(kinds, tr.T(", ")), find: name, run: func() {
			c.pushOverlay(&confirmOverlay{text: tr.T("Delete the cookies and website data “%s” keeps?\nYou will be signed out of this site", name),
				yes: tr.T("Delete"), onYes: func() { wv.send(map[string]any{"t": "control", "op": webForgetSite, "text": name}) },
				onNo: func() {}})
		}})
	}
	c.pushOverlay(&menuOverlay{title: tr.T("Website data · %s", wv.who()), entries: es})
}

// webForgetSite is the web process's op that deletes one site's data
// (the system's, after the user confirms; apps cannot ask for it).
const webForgetSite = "forget_site"

func (c *Core) webData(a *App) string { return filepath.Join(c.cfg.StateDir, "web", a.M.ID) }

// clearWebData removes the app's cookies, cache and website storage with
// no page open: the web process (if any) ends first, the next one starts
// clean.
func (c *Core) clearWebData(a *App) error {
	if p := c.webprocs[a.M.ID]; p != nil {
		c.stopWebProc(p)
	}
	for _, d := range []string{"cache", "data", "config", "downloads", "uploads"} {
		if err := os.RemoveAll(filepath.Join(c.webData(a), d)); err != nil {
			return err
		}
	}
	c.log.Printf("%s: website data cleared", a.M.ID)
	c.showToast(tr.T("Website data cleared"))
	return nil
}

// webPromptState is a page's prompt() waiting on the system screen.
type webPromptState struct {
	wv  *webView
	id  int
	app *App
}

// webPrompt asks for a page's prompt() text on a system screen naming the
// page: an input with the system input method, which the screen reader
// says by the page's question. The page waits.
func (c *Core) webPrompt(wv *webView, m webMsg) {
	if c.prompt != nil {
		c.endPrompt(false, "")
	}
	c.prompt = &webPromptState{wv: wv, id: m.ID, app: wv.proc.app}
	said := cv.Truncate(m.Message, 200)
	if !hasWords(said) {
		said = tr.T("The page asks")
	}
	s := ui.Screen{ID: "sys.prompt", Title: tr.T("The page asks"), Focus: "text", Right: "prompt_cancel",
		Actions: []ui.Action{{ID: "prompt_ok", Label: tr.T("OK")}, {ID: "prompt_cancel", Label: tr.T("Cancel")}},
		Body: []ui.Node{
			{Kind: ui.KindText, Style: ui.StyleDim, Text: tr.T("%s asks:", wv.who())},
			{Kind: ui.KindText, Text: m.Message},
			{Kind: ui.KindInput, ID: "text", Value: m.Default, Submit: "prompt_ok", A11yLabel: said},
		}}
	c.setForeground(nil)
	c.sys.stack = append(c.sys.stack, newView(s))
}

// endPrompt answers the waiting prompt and goes back to the page.
func (c *Core) endPrompt(ok bool, text string) {
	p := c.prompt
	if p == nil {
		return
	}
	c.prompt = nil
	p.wv.send(map[string]any{"t": "answer", "id": p.id, "ok": ok, "text": text})
	if top := c.sys.top(); top != nil && top.S.ID == "sys.prompt" && len(c.sys.stack) > 1 {
		c.sys.stack = c.sys.stack[:len(c.sys.stack)-1]
	}
	if p.app.running {
		c.setForeground(p.app)
	}
}

// webBlocking: the host app turns the content blocker on with its setting
// "content_blocking" (the browser's Block ads and trackers).
func (c *Core) webBlocking(a *App) bool {
	for _, s := range c.appSettings(a) {
		if s.Key == "content_blocking" {
			on, _ := s.Value.(bool)
			return on
		}
	}
	return false
}

// webBlockRules copies the system's blocker rules into the web process's
// directory, which its sandbox can read.
func (c *Core) webBlockRules(a *App) (string, bool) {
	if !c.webBlocking(a) {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(c.cfg.AppsDir), "web", "blocklist.json"))
	if err != nil {
		return "", false
	}
	if c.webDataWrite(a, "blocklist.json", raw) != nil {
		return "", false
	}
	return filepath.Join(c.webData(a), "blocklist.json"), true
}
