package appstore

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
)

// Phones asking at once for what is not made yet wait for one request to
// make it: each result is made once, all get the same bytes, and no
// temporary file stays.
func TestConcurrentDownloadsMakeOnce(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	publishMaps(t, ts, "1.0", smallMaps(t, dev, "1.0", "a", nil))
	publishMaps(t, ts, "1.1", smallMaps(t, dev, "1.1", "a", nil))
	var mu sync.Mutex
	made := map[string]int{}
	srv.makeHook = func(path string) {
		mu.Lock()
		made[filepath.Base(path)]++
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	want, _ := madeBefore(t, srv.dir, "1.1", "1.0", pkg.ArchARM64)
	errs := make(chan error, 20)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			res, err := http.Get(ts.URL + "/v1/packages/" + mapsID + "/1.1?from=1.0&arch=arm64")
			if err != nil {
				errs <- err
				return
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || !bytes.Equal(body, want) || res.Header.Get("X-Phoneapp-Delta") != "1.0" {
				errs <- fmt.Errorf("%d, %d bytes of %d, delta %q, %v", res.StatusCode, len(body), len(want), res.Header.Get("X-Phoneapp-Delta"), err)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if !maps.Equal(made, map[string]int{"arm64.phoneapp": 1, "from-1.0-arm64.delta": 1}) {
		t.Fatalf("made %v, want each once", made)
	}
	if tmp, _ := filepath.Glob(filepath.Join(srv.dir, "packages", mapsID, "1.1.served", ".*")); len(tmp) != 0 {
		t.Fatalf("left %v", tmp)
	}
}

// A takedown while a download's result is being made: the result is not
// kept, and the phone hears there is no such package.
func TestTakedownWhileMaking(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	publishMaps(t, ts, "1.0", smallMaps(t, dev, "1.0", "a", nil))
	making, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv.makeHook = func(string) {
		once.Do(func() { close(making) })
		<-release
	}
	got := make(chan int, 1)
	go func() {
		res, err := http.Get(ts.URL + "/v1/packages/" + mapsID + "/1.0?arch=arm64")
		if err != nil {
			got <- 0
			return
		}
		res.Body.Close()
		got <- res.StatusCode
	}()
	<-making
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/"+mapsID, token, map[string]string{"reason": "Sends locations unlawfully"}, nil); code != 200 {
		t.Fatalf("takedown: %d", code)
	}
	close(release)
	if code := <-got; code != 404 {
		t.Fatalf("the download during the takedown: %d, want 404", code)
	}
	if left, _ := filepath.Glob(filepath.Join(srv.dir, "packages", mapsID, "*.served")); len(left) != 0 {
		t.Fatalf("kept %v", left)
	}
}
