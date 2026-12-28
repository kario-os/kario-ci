package shell

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/backup"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/ui"
)

// backupDBApp writes kario.db under kario-jsrt, 100 rows a transaction
// with a checkpoint at each commit (the main file grows with every one),
// and checks it; its answers are toasts.
const backupDBApp = "test.backupdb"

const backupDBMain = `import * as kario from "kario";
const { db } = kario;
const say = (t) => kario.toast(t);
kario.on("start", () => kario.reset({ id: "main", title: "db", body: [] }));
const actions = {
  async write() {
    await db.exec("PRAGMA wal_autocheckpoint=1; CREATE TABLE IF NOT EXISTS m(id INTEGER PRIMARY KEY, batch INTEGER, body TEXT)");
    for (let k = 1; ; k++) {
      await db.transaction(async (tx) => {
        for (let i = 0; i < 100; i++) await tx.run("INSERT INTO m(batch, body) VALUES (?, ?)", k, "x".repeat(200));
      });
      say("committed " + k);
    }
  },
  async check() {
    const ok = (await db.get("PRAGMA integrity_check")).integrity_check;
    const rows = await db.all("SELECT batch, count(*) AS n FROM m GROUP BY batch ORDER BY batch");
    const whole = rows.every((r, i) => r.batch === i + 1 && r.n === 100);
    say("check " + ok + (whole ? " whole " : " broken ") + rows.length);
  },
};
kario.on("action", (e) => {
  const fn = actions[e.action];
  if (fn) fn(e.value).catch((err) => say("failed " + e.action + ": " + err.message));
});
`

// A backup made while an app writes its database in a loop holds the
// database whole: the app ends for the copy and opens again after it, and
// the database restored passes integrity_check with every batch committed
// before the backup began. The files were copied while the app ran: the
// main file to its size when opened, the WAL later, and the pages the
// commits between added were in neither.
func TestBackupTakesAWritingDatabaseWhole(t *testing.T) {
	r := newHostileRig(t, map[string]string{backupDBApp: `,"runtime":"js","backup":true`})
	if err := os.Symlink(jsrtBin(t), filepath.Join(r.c.cfg.AppBinDir, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.app(backupDBApp).M.dir, jsrt.DefaultMain), []byte(backupDBMain), 0o644); err != nil {
		t.Fatal(err)
	}
	params := backupParams
	backupParams = backup.Params{Time: 1, Memory: 8, Threads: 1, Chunk: 4096}
	t.Cleanup(func() { backupParams = params })
	dbFile := filepath.Join(r.state, "apps", backupDBApp, jsrt.DBFile)
	size := func() int64 {
		st, err := os.Stat(dbFile)
		if err != nil {
			return 0
		}
		return st.Size()
	}
	toast := func() string {
		if r.c.toast == nil {
			return ""
		}
		return r.c.toast.body
	}
	offLoop := func(what string, f func() error) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f() }()
		var err error
		if !r.until(time.Minute, func() bool {
			select {
			case err = <-done:
				return true
			default:
				return false
			}
		}) {
			t.Fatalf("the %s did not end", what)
		}
		return err
	}

	a := r.open(backupDBApp)
	pid := a.proc.Pid
	a.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "write"})
	if !r.until(30*time.Second, func() bool { return size() >= 256<<10 && strings.HasPrefix(toast(), "committed ") }) {
		t.Fatalf("the app wrote %d bytes of its database; toast %q", size(), toast())
	}
	var before int
	if _, err := fmt.Sscanf(toast(), "committed %d", &before); err != nil {
		t.Fatal(err)
	}
	// While the database is copied the app, if it runs, commits on.
	opened := backupOpened
	backupOpened = func(name string) {
		if name != backup.KindApps+"/"+backupDBApp+"/"+jsrt.DBFile {
			return
		}
		from := size()
		for end := time.Now().Add(10 * time.Second); processAlive(pid) && size() < from+128<<10 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Cleanup(func() { backupOpened = opened })
	var out bytes.Buffer
	var m backup.Manifest
	err := offLoop("backup", func() error {
		p, err := r.c.backupGather()
		if err == nil {
			m, err = r.c.backupWrite(&out, backupPass, p, nil)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(m.Apps, func(d backup.AppData) bool { return d.ID == backupDBApp }) {
		t.Errorf("the backup says it holds the apps %+v", m.Apps)
	}
	if r.c.pkgs.held != nil {
		t.Errorf("%s still held after the backup", r.c.pkgs.held.M.ID)
	}
	back := r.until(fakeAppHello, func() bool { return a.ready && a.proc != nil && a.proc.Pid != pid })

	var res *backupResult
	err = offLoop("restore", func() (err error) {
		res, err = r.c.backupRestore(bytes.NewReader(out.Bytes()), backupPass, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Apps, backupDBApp) {
		t.Fatalf("the restore put back the data of %v, not of %v", res.Apps, res.AppsLeft)
	}
	r.open(backupDBApp).send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "check"})
	if !r.until(30*time.Second, func() bool {
		return strings.HasPrefix(toast(), "check ") || strings.HasPrefix(toast(), "failed ")
	}) {
		t.Fatalf("the restored app did not check its database; toast %q", toast())
	}
	var n int
	if _, err := fmt.Sscanf(toast(), "check ok whole %d", &n); err != nil || n < before {
		t.Errorf("the restored database: %q; %d batches were committed before the backup", toast(), before)
	}
	if !back {
		t.Error("the app on the screen did not open again after the backup")
	}
}
