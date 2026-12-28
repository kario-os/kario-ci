package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// appCalendar is the system's calendar app.
const appCalendar = "com.phone.calendar"

// calendarImportWake: an import parses a whole file; the app may need
// longer than a push's few seconds before it is frozen again.
const calendarImportWake = 10 * time.Second

// calendarUndoWait is how long an undo waits for the calendar app to say
// it is on disk before it is said to be still under way.
var calendarUndoWait = 5 * time.Second

// ImportCalendar hands a calendar file (.ics) of Files to the calendar app
// in the background: the file is granted to it, as sharing it would be,
// and it gets ui.LinkCalendarImport + the file's ID, started or woken for
// it outside the wake budget (the user asked for the import). The app
// reads the file (file.open with read), adds the events it lacks by UID,
// marks them with the file and says how many in a notification.
// UndoCalendarImport (ui.LinkCalendarUndo) takes out exactly those. Moving
// from an old phone (switch.go) can call both with the file it writes.
func (c *Core) ImportCalendar(fileID string) error {
	a := c.appByID(appCalendar)
	if a == nil {
		return errNoCalendarApp
	}
	f := c.files.get(fileID)
	if f == nil {
		return errors.New("no such file")
	}
	c.files.grant(a.M.ID, f)
	c.toCalendar(a, ui.LinkCalendarImport+fileID)
	return nil
}

// UndoCalendarImport asks the calendar app to remove what it imported
// from the file (the file itself may be gone by then).
func (c *Core) UndoCalendarImport(fileID string) error {
	return c.calendarUndo(fileID, nil)
}

var errNoCalendarApp = errors.New("this phone has no calendar app")

func (c *Core) toCalendar(a *App, link string) {
	c.log.Printf("calendar: %s to %s", link, a.M.ID)
	c.deliverBackground(a, ui.Msg{T: ui.MsgEvent, Event: ui.EventOpen, Value: link}, calendarImportWake, true, "calendar file")
}

// calendarUndos are the undos the calendar app was asked for (the ID after
// ui.LinkCalendarUndo: a file it imported, ui.LinkCalendarAccount and an
// account) that it has not said are on disk (ui.CapCalendarUndone). The
// app keeps its events in its own storage, written in the background: one
// ended before the write is done reads the events back when it starts
// again. So the Shell keeps them (<state>/shell/calundo.json) and sends
// them again whenever the app starts, until it says so.
type calendarUndos struct {
	loaded bool
	ids    []string
	// onDisk are called when the app says an undo is on disk.
	onDisk map[string][]func()
}

func (c *Core) calUndoPath() string { return filepath.Join(c.cfg.StateDir, "shell", "calundo.json") }

func (c *Core) calendarUndos() *calendarUndos {
	u := &c.calUndo
	if !u.loaded {
		u.loaded, u.onDisk = true, map[string][]func(){}
		if raw, err := os.ReadFile(c.calUndoPath()); err == nil {
			if err := json.Unmarshal(raw, &u.ids); err != nil {
				c.log.Printf("calendar: the undos to send again did not parse: %v", err)
			}
		}
	}
	return u
}

func (c *Core) saveCalendarUndos() {
	u := c.calendarUndos()
	if len(u.ids) == 0 {
		if err := os.Remove(c.calUndoPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.log.Printf("calendar: %v", err)
		}
		return
	}
	raw, _ := json.Marshal(u.ids)
	if err := statefile.Write(c.calUndoPath(), raw, 0o600); err != nil {
		c.log.Printf("calendar: %v", err)
	}
}

// calendarUndo asks the calendar app to take out what came from id and
// keeps the ask until the app says it is on disk; then onDisk, when not
// nil, is called.
func (c *Core) calendarUndo(id string, onDisk func()) error {
	a := c.appByID(appCalendar)
	if a == nil {
		return errNoCalendarApp
	}
	u := c.calendarUndos()
	if !slices.Contains(u.ids, id) {
		u.ids = append(u.ids, id)
		c.saveCalendarUndos()
	}
	if onDisk != nil {
		u.onDisk[id] = append(u.onDisk[id], onDisk)
	}
	c.toCalendar(a, ui.LinkCalendarUndo+id)
	return nil
}

// calendarUndoPending: the calendar app has not said the undo of id is on
// disk.
func (c *Core) calendarUndoPending(id string) bool {
	return id != "" && slices.Contains(c.calendarUndos().ids, id)
}

// calendarUndone serves calendar.undone: the system's calendar app has the
// undo on disk.
func (c *Core) calendarUndone(a *App, m ui.Msg, reply func(any, error)) {
	if !systemCalendar(a, m.Origin) {
		reply(nil, errNotCalendarApp)
		return
	}
	var args struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(m.Args, &args)
	u := c.calendarUndos()
	if i := slices.Index(u.ids, args.ID); i >= 0 {
		u.ids = slices.Delete(u.ids, i, i+1)
		c.saveCalendarUndos()
		c.log.Printf("calendar: %s%s is on disk", ui.LinkCalendarUndo, args.ID)
	}
	for _, f := range u.onDisk[args.ID] {
		f()
	}
	delete(u.onDisk, args.ID)
	reply(nil, nil)
}

// calendarStarted queues for the system's calendar app, as it says hello,
// the undos it has not said are on disk (those queued for it already
// stay where they are).
func (c *Core) calendarStarted(a *App) {
	if !systemCalendar(a, "") {
		return
	}
	for _, id := range c.calendarUndos().ids {
		ev := ui.Msg{T: ui.MsgEvent, Event: ui.EventOpen, Value: ui.LinkCalendarUndo + id}
		if !slices.ContainsFunc(a.pushQ, func(m ui.Msg) bool { return m.T == ev.T && m.Event == ev.Event && m.Value == ev.Value }) {
			c.log.Printf("calendar: %s again to %s", ev.Value, a.M.ID)
			a.pushQ = append(a.pushQ, ev)
		}
	}
}
