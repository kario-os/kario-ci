package jsrt

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

func TestFetchLimits(t *testing.T)     { testFetchLimits(t, jsrtEngine(t)) }
func TestNodeFetchLimits(t *testing.T) { testFetchLimits(t, nodeEngine(t)) }

// What a request may be (docs/22 §9.4), on both engines alike: a URL of at
// most 8 KB, at most 64 headers of at most 8 KB each (name and value), a
// body of at most 4 MB, at most 5 redirects, at most 8 requests at a time;
// each just at its limit goes, one byte over it is refused. The URL and a
// header count UTF-8 bytes, as the body does: Node.js counted UTF-16 code
// units, so a URL or header of non-ASCII text went there and not on the
// phone. A header's non-ASCII text goes as UTF-8 (Node.js sent one byte
// per character, and refused those over U+00FF). A NUL in the URL, a
// plain object's header, the method or credentials is refused, as Headers
// refuses it: kario-jsrt read them as C strings, which end at a NUL, and
// sent what came before it.
func testFetchLimits(t *testing.T, start engine) {
	mux := http.NewServeMux()
	mux.Handle("/", fetchServer())
	// sizes: the request's URI, its X-H<n> headers, its X-Pad header, its
	// body, in bytes.
	mux.HandleFunc("/sizes", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		n := 0
		for k := range r.Header {
			if strings.HasPrefix(k, "X-H") {
				n++
			}
		}
		fmt.Fprintf(w, "sizes %d %d %d %d", len(r.RequestURI), n, len(r.Header.Get("X-Pad")), len(raw))
	})
	mux.HandleFunc("/hops/", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hops/"))
		if n > 0 {
			http.Redirect(w, r, "/hops/"+strconv.Itoa(n-1), http.StatusFound)
			return
		}
		w.Header().Set("X-Test", "yes")
		fmt.Fprint(w, "hi")
	})
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	srv := httptest.NewUnstartedServer(mux)
	// The 8 requests aborted while they connect end their handshakes early.
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fetchCAEnv, ca)
	t.Setenv("NODE_EXTRA_CA_CERTS", ca)
	s := start(t, t.TempDir(), "en", filepath.Join(appCopy(t, "fetch"), "main.js"))
	s.hello("", nil)
	s.screenText("ready")
	run := func(plan map[string]any, want string) {
		t.Helper()
		raw, _ := json.Marshal(plan)
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "fetch", Value: string(raw)})
		s.screenText(want)
	}

	// The 8 places first, before any other request's worker may still hold one.
	run(map[string]any{"full": true, "url": srv.URL + "/hold", "next": srv.URL + "/hello"},
		"full TypeError: fetch: at most 8 requests at a time / AbortError / next 200 hi")

	sizes := srv.URL + "/sizes"
	query := sizes + "?"
	ascii := strings.Repeat("a", 8192-len(query))
	wide := strings.Repeat("\u00e9", (8192-len(query))/2+1)
	headers := func(n int) map[string]any {
		h := map[string]any{}
		for i := 0; i < n; i++ {
			h["X-H"+strconv.Itoa(i)] = "v"
		}
		return h
	}
	post := func(fill any) map[string]any {
		return map[string]any{"url": sizes, "init": map[string]any{"method": "POST", "fill": fill}}
	}
	for _, c := range []struct {
		plan map[string]any
		want string
	}{
		{map[string]any{"url": query + ascii}, fmt.Sprintf("ok 200 true false - sizes %d 0 0 0", len("/sizes?"+ascii))},
		{map[string]any{"url": query + ascii + "a"}, "err TypeError: fetch: the URL is too long"},
		{map[string]any{"url": query + wide}, "err TypeError: fetch: the URL is too long"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": headers(64)}}, "ok 200 true false - sizes 6 64 0 0"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": headers(65)}}, "err TypeError: fetch: more than 64 headers"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-Pad": strings.Repeat("a", 8192-len("X-Pad"))}}},
			fmt.Sprintf("ok 200 true false - sizes 6 0 %d 0", 8192-len("X-Pad"))},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-Pad": strings.Repeat("a", 8193-len("X-Pad"))}}},
			"err TypeError: fetch: a header value with a line break or NUL, or over 8 KB"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-Pad": strings.Repeat("\u00e9", (8193-len("X-Pad")+1)/2)}}},
			"err TypeError: fetch: a header value with a line break or NUL, or over 8 KB"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-Pad": "\u00e9\u4e2d"}}}, "ok 200 true false - sizes 6 0 5 0"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-Pad": "a\x00b"}}},
			"err TypeError: fetch: a header value with a line break or NUL, or over 8 KB"},
		{map[string]any{"url": sizes, "init": map[string]any{"headers": map[string]any{"X-H\x00b": "v"}}}, "err TypeError: fetch: a header name that is not a token"},
		{map[string]any{"url": query + "a\x00b"}, "err TypeError: fetch: the URL has spaces or control characters"},
		{map[string]any{"url": sizes, "init": map[string]any{"method": "GET\x00X"}}, "err TypeError: fetch: method is one of GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS"},
		{map[string]any{"url": sizes, "init": map[string]any{"credentials": "include\x00"}}, `err TypeError: fetch: credentials is "omit", "same-origin" or "include"`},
		{post([]any{"x", 4 << 20}), fmt.Sprintf("ok 200 true false - sizes 6 0 0 %d", 4<<20)},
		{post([]any{"x", 4<<20 + 1}), "err TypeError: fetch: the body is over 4 MB"},
		{post([]any{"\u00e9", 2<<20 + 1}), "err TypeError: fetch: the body is over 4 MB"},
		{post(4 << 20), fmt.Sprintf("ok 200 true false - sizes 6 0 0 %d", 4<<20)},
		{post(4<<20 + 1), "err TypeError: fetch: the body is over 4 MB"},
		{map[string]any{"url": srv.URL + "/hops/5"}, "ok 200 true true yes hi"},
		{map[string]any{"url": srv.URL + "/hops/6"}, "err TypeError: fetch: more than 5 redirects"},
		// A WebSocket's URL and headers go by the same rules, refused before it connects.
		{map[string]any{"ws": "wss://127.0.0.1:1/?" + strings.Repeat("\u00e9", 4096)}, "throw SyntaxError: WebSocket: the URL is too long"},
		{map[string]any{"ws": "wss://127.0.0.1:1/", "options": map[string]any{"headers": map[string]any{"X-Pad": strings.Repeat("\u00e9", 4094)}}},
			"throw TypeError: WebSocket: a header value with a line break or NUL, or over 8 KB"},
		{map[string]any{"ws": "wss://127.0.0.1:1/a\x00b"}, "throw SyntaxError: WebSocket: the URL has spaces or control characters"},
		{map[string]any{"ws": "wss://127.0.0.1:1/", "options": map[string]any{"headers": map[string]any{"X-Pad": "a\x00b"}}},
			"throw TypeError: WebSocket: a header value with a line break or NUL, or over 8 KB"},
	} {
		run(c.plan, c.want)
	}
}
