package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// netJS makes the requests the action's value describes (phone.request's
// options as JSON, or a list of them) and shows each outcome on its page,
// numbered by action: "<n> ok <status> <data>" (its length past 200
// characters; " cookie" when a Set-Cookie came through) or
// "<n> request:fail <reason>".
const netJS = `
var n = 0;
Page("index", {
  data: { out: "" },
  render: function () { return [ui.text(this.data.out || "net")]; },
  onAction: function (e) {
    var self = this;
    var k = ++n;
    var all = JSON.parse(e.value);
    if (!Array.isArray(all)) all = [all];
    all.forEach(function (a) {
      a.success = function (r) {
        var d = typeof r.data === "string" ? r.data : JSON.stringify(r.data);
        if (d.length > 200) d = "len=" + d.length;
        self.setData({ out: k + " ok " + r.statusCode + " " + d + (r.header["Set-Cookie"] === undefined ? "" : " cookie") });
      };
      a.fail = function (r) { self.setData({ out: k + " " + r.errMsg }); };
      phone.request(a);
    });
  },
});`

// netProgram is a program of netJS declaring server ("" for none).
func netProgram(t *testing.T, id, server string) *program {
	t.Helper()
	app, _ := json.Marshal(map[string]any{"name": id, "server": server})
	return testProgram(t, id, fstest.MapFS{"app.json": {Data: app}, "app.js": {Data: []byte(netJS)}})
}

// taskJS keeps the task of every request it makes. An action's value is
// {abort: [numbers], go: [phone.request's options]}: it aborts those
// requests (numbered from 0 in the order they were made), then makes
// these. Its page shows every request as "[<n> <success>/<fail>/<complete>
// <said>]", the times each callback ran and what the last one said: the
// status and "bytes <length> <FNV-1a>" of an ArrayBuffer, "text <text>"
// (its length past 200) or "json <JSON>"; the errMsg of a fail.
const taskJS = `
var made = [], seen = [];
function said(d) {
  if (d instanceof ArrayBuffer) {
    var b = new Uint8Array(d), h = 0x811c9dc5;
    for (var i = 0; i < b.length; i++) h = Math.imul(h ^ b[i], 16777619);
    return "bytes " + b.length + " " + (h >>> 0).toString(16);
  }
  if (typeof d === "string") return d.length > 200 ? "text len=" + d.length : "text " + d;
  return "json " + JSON.stringify(d);
}
Page("index", {
  data: { out: "" },
  render: function () { return [ui.text(this.data.out || "tasks")]; },
  onAction: function (e) {
    var self = this;
    var show = function () {
      self.setData({ out: seen.map(function (s, i) {
        return "[" + i + " " + s.success + "/" + s.fail + "/" + s.complete + " " + s.said + "]";
      }).join(" ") });
    };
    var v = JSON.parse(e.value);
    (v.abort || []).forEach(function (i) { made[i].abort(); });
    (v.go || []).forEach(function (a) {
      var s = { success: 0, fail: 0, complete: 0, said: "" };
      seen.push(s);
      a.success = function (r) { s.success++; s.said = r.statusCode + " " + said(r.data); show(); };
      a.fail = function (r) { s.fail++; s.said = r.errMsg; show(); };
      a.complete = function () { s.complete++; show(); };
      made.push(phone.request(a));
    });
    show();
  },
});`

// tasker makes and aborts requests on a taskJS page.
type tasker struct {
	s     *shell
	index string
}

func newTasker(t *testing.T, addr string) *tasker {
	t.Helper()
	app, _ := json.Marshal(map[string]any{"name": "cafe", "server": serverMerchant})
	s := serving(t, addr, testProgram(t, "cafe", fstest.MapFS{"app.json": {Data: app}, "app.js": {Data: []byte(taskJS)}}))
	return &tasker{s: s, index: s.open("cafe").ID}
}

// run aborts the requests numbered abort, then makes those go describes.
func (k *tasker) run(abort []int, goes ...map[string]any) {
	raw, _ := json.Marshal(map[string]any{"abort": abort, "go": goes})
	k.s.act(k.index, "", "go", string(raw))
}

// shows waits until the page shows each of want.
func (k *tasker) shows(want ...string) {
	k.s.t.Helper()
	deadline := time.Now().Add(wait)
	for {
		for len(k.s.msgs) > 0 {
			<-k.s.msgs
		}
		page, missing := screenText(k.s.top()), ""
		for _, w := range want {
			if !strings.Contains(page, w) {
				missing = w
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			k.s.t.Fatalf("the page shows no %q: %s; toasts %v", missing, page, k.s.toasts())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitCount waits until n holds want.
func waitCount(t *testing.T, what string, n *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for n.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d, want %d", what, n.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fnv32a(b []byte) string {
	h := fnv.New32a()
	h.Write(b)
	return fmt.Sprintf("%x", h.Sum32())
}

// serving starts a host with progs whose merchant server is addr, where
// test servers are allowed (as off a phone image).
func serving(t *testing.T, addr string, progs ...*program) *shell {
	t.Helper()
	t.Setenv(ui.EnvMerchantServer, addr)
	s := startHost(t, progs...)
	s.on(func(h *host) { h.testServers = true })
	return s
}

// asker runs requests on a netProgram's page.
type asker struct {
	s     *shell
	index string
	n     int
}

// ask makes the request (or requests) args describes and waits for an
// outcome that starts with want; it returns the page's text.
func (a *asker) ask(args any, want string) string {
	a.s.t.Helper()
	raw, _ := json.Marshal(args)
	a.n++
	a.s.act(a.index, "", "go", string(raw))
	return screenText(a.s.page(fmt.Sprintf("%d %s", a.n, want)))
}

// counted is a test server that counts what reaches it.
func counted(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, &n
}

// manyHeaders is n headers of different names.
func manyHeaders(n int) map[string]string {
	h := map[string]string{}
	for i := range n {
		h[fmt.Sprintf("X-H%d", i)] = "1"
	}
	return h
}

// A request reaches the server the program declared, at the path it
// names, with the program's identity in the host's header beside its own
// headers; the answer of any status reaches its success callback (JSON
// parsed, text as it is) without the server's cookies, and none goes back.
func TestRequestReachesItsServer(t *testing.T) {
	type asked struct {
		method, uri, from, auth, cookie, typ, body string
	}
	var mu sync.Mutex
	var got []asked
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, asked{r.Method, r.RequestURI, r.Header.Get(ui.HeaderMiniProgram), r.Header.Get("Authorization"),
			r.Header.Get("Cookie"), r.Header.Get("Content-Type"), string(body)})
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "s1"})
		switch r.URL.Path {
		case "/v1/orders":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"order":"kpay1.a.b","amount":3600}`)
		case "/note":
			fmt.Fprint(w, "plain words")
		default:
			http.Error(w, `{"error":"no such thing"}`, http.StatusNotFound)
		}
	})
	name := "\u6668\u5149\u5496\u5561\u70b9\u9910"
	s := serving(t, ts.URL, netProgram(t, name, serverMerchant))
	a := &asker{s: s, index: s.open(name).ID}
	a.ask(map[string]any{"url": "/v1/orders?table=12", "method": "post", "data": map[string]any{"items": map[string]int{"latte": 2}},
		"header": map[string]string{"Authorization": "Bearer t1"}}, `ok 200 {"order":"kpay1.a.b","amount":3600}`)
	if page := a.ask(map[string]any{"url": "/note", "dataType": "text"}, "ok 200 plain words"); strings.Contains(page, "cookie") {
		t.Errorf("the server's cookie reached the program: %s", page)
	}
	a.ask(map[string]any{"url": "/gone", "method": "DELETE"}, `ok 404 {"error":"no such thing"}`)
	a.ask(map[string]any{"url": "/v1/orders", "method": "PUT", "data": "a=1&b=2", "header": map[string]string{"content-type": "application/x-www-form-urlencoded"}},
		"ok 200")
	from := "com.phone.miniapp/%E6%99%A8%E5%85%89%E5%92%96%E5%95%A1%E7%82%B9%E9%A4%90"
	want := []asked{
		{"POST", "/v1/orders?table=12", from, "Bearer t1", "", "application/json", `{"items":{"latte":2}}`},
		{"GET", "/note", from, "", "", "", ""},
		{"DELETE", "/gone", from, "", "", "", ""},
		{"PUT", "/v1/orders", from, "", "", "application/x-www-form-urlencoded", "a=1&b=2"},
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the server was asked\n%q\nwant\n%q", got, want)
	}
	if id, err := url.PathUnescape(from); err != nil || id != testHostID+"/"+name {
		t.Errorf("the identity decodes to %q (%v)", id, err)
	}
}

// Whatever the program names, its request goes to its own server or
// nowhere: no other address, no path out of its server's, no method,
// header or body the host does not allow; none of these reaches a server,
// and a path that names another server ("/@host") stays a path on its own.
func TestRequestGoesNowhereElse(t *testing.T) {
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	other, otherHits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	s := serving(t, ts.URL+"/shop", netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"url": other.URL + "/steal"}, "request:fail url:"},
		{map[string]any{"url": other.URL + "/steal", "responseType": "arraybuffer"}, "request:fail url:"},
		{map[string]any{"url": "//" + strings.TrimPrefix(other.URL, "http://") + "/steal"}, "request:fail url:"},
		{map[string]any{"url": "https://shop.example.cn/v1/orders"}, "request:fail url:"},
		{map[string]any{"url": "v1/orders"}, "request:fail url:"},
		{map[string]any{"url": "/../admin"}, "request:fail url:"},
		{map[string]any{"url": "/a/%2e%2e/%2E%2E/admin"}, "request:fail url:"},
		{map[string]any{"url": "/a\\..\\..\\admin"}, "request:fail url:"},
		{map[string]any{"url": "/a b"}, "request:fail url:"},
		{map[string]any{"url": "/x#top"}, "request:fail url:"},
		{map[string]any{"url": "/x", "method": "PATCH"}, "request:fail method:"},
		{map[string]any{"url": "/x", "responseType": "blob"}, `request:fail responseType: text or arraybuffer, not "blob"`},
		{map[string]any{"url": "/x", "header": map[string]string{"Cookie": "sid=1"}}, "request:fail header: Cookie is the host's"},
		{map[string]any{"url": "/x", "header": map[string]string{"kario-mini-program": "com.phone.miniapp/other"}}, "request:fail header: Kario-Mini-Program is the host's"},
		{map[string]any{"url": "/x", "header": map[string]string{"Host": strings.TrimPrefix(other.URL, "http://")}}, "request:fail header: Host is the host's"},
		{map[string]any{"url": "/x", "header": map[string]string{"X-A": "1\r\nCookie: sid=1"}}, "request:fail header: X-A holds a control character"},
		{map[string]any{"url": "/x", "header": map[string]string{"Bad Name": "1"}}, "request:fail header:"},
		{map[string]any{"url": "/x", "header": map[string]string{"X-A": strings.Repeat("a", maxHeaderValue+1)}}, "request:fail header: X-A is over 1024 bytes"},
		{map[string]any{"url": "/x", "header": manyHeaders(maxHeaders + 1)}, "request:fail header: at most 16"},
		{map[string]any{"url": "/x", "data": map[string]int{"a": 1}}, "request:fail data: GET sends none"},
		{map[string]any{"url": "/x", "method": "POST", "data": strings.Repeat("a", maxRequestBody+1)}, "request:fail data: at most 64 KB"},
	} {
		a.ask(c.args, c.want)
	}
	if hits.Load() != 0 || otherHits.Load() != 0 {
		t.Fatalf("refused requests reached a server: %d on its own, %d on another", hits.Load(), otherHits.Load())
	}
	a.ask(map[string]any{"url": "/x", "method": "POST", "data": strings.Repeat("a", maxRequestBody)}, "ok 200")
	a.ask(map[string]any{"url": "/@" + strings.TrimPrefix(other.URL, "http://") + "/steal"}, "ok 200")
	if hits.Load() != 2 || otherHits.Load() != 0 {
		t.Fatalf("%d requests reached the server, %d another, want 2 and none", hits.Load(), otherHits.Load())
	}
}

// A redirect is not followed, not even on the same server: the program
// hears that the server redirected, and the address it names is not asked.
func TestRequestFollowsNoRedirect(t *testing.T) {
	other, otherHits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
		case "/here":
			http.Redirect(w, r, "/there", http.StatusTemporaryRedirect)
		}
	})
	s := serving(t, ts.URL, netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	a.ask(map[string]any{"url": "/away"}, "request:fail the server answered 302, a redirect: requests follow none")
	a.ask(map[string]any{"url": "/away", "responseType": "arraybuffer"}, "request:fail the server answered 302, a redirect: requests follow none")
	a.ask(map[string]any{"url": "/here", "method": "POST", "data": "x"}, "request:fail the server answered 307")
	if otherHits.Load() != 0 {
		t.Fatalf("the redirect was followed: %d requests reached the other server", otherHits.Load())
	}
}

// An answer over maxResponse is not handed over, as text or as bytes;
// one of maxResponse is (as bytes: TestRequestAnswerAsBytes).
func TestRequestAnswerIsBounded(t *testing.T) {
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		n := maxResponse
		if r.URL.Path == "/big" {
			n++
		}
		fmt.Fprint(w, strings.Repeat("a", n))
	})
	s := serving(t, ts.URL, netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	a.ask(map[string]any{"url": "/big"}, "request:fail the answer is over 256 KB")
	a.ask(map[string]any{"url": "/big", "responseType": "arraybuffer"}, "request:fail the answer is over 256 KB")
	a.ask(map[string]any{"url": "/full"}, fmt.Sprintf("ok 200 len=%d", maxResponse))
}

// responseType "arraybuffer": the answer's body arrives as an ArrayBuffer
// byte for byte, whatever its status or type (JSON is not parsed), under
// the bound a text answer has: one byte more fails with the same words.
// complete follows success or fail once.
func TestRequestAnswerAsBytes(t *testing.T) {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	full := bytes.Repeat(all, maxResponse/len(all))
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/all":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(all)
		case "/full":
			w.Write(full)
		case "/big":
			w.Write(append(full, 0))
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"a":1}`)
		case "/empty":
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write(all[250:])
		}
	})
	k := newTasker(t, ts.URL)
	bin := func(path string) map[string]any { return map[string]any{"url": path, "responseType": "arraybuffer"} }
	k.run(nil, bin("/all"), bin("/full"), bin("/json"), bin("/gone"))
	k.shows("[0 1/0/1 200 bytes 256 "+fnv32a(all)+"]", fmt.Sprintf("[1 1/0/1 200 bytes %d %s]", maxResponse, fnv32a(full)),
		"[2 1/0/1 200 bytes 7 "+fnv32a([]byte(`{"a":1}`))+"]", "[3 1/0/1 404 bytes 6 "+fnv32a(all[250:])+"]")
	k.run(nil, bin("/big"), map[string]any{"url": "/big"}, bin("/empty"),
		map[string]any{"url": "/json", "responseType": "text"}, map[string]any{"url": "/x", "method": "POST", "data": strings.Repeat("a", maxRequestBody+1), "responseType": "arraybuffer"})
	k.shows("[4 0/1/1 request:fail the answer is over 256 KB]", "[5 0/1/1 request:fail the answer is over 256 KB]",
		"[6 1/0/1 200 bytes 0 "+fnv32a(nil)+"]", `[7 1/0/1 200 json {"a":1}]`, "[8 0/1/1 request:fail data: at most 64 KB]")
	if hits.Load() != 8 {
		t.Fatalf("%d requests reached the server, want 8", hits.Load())
	}
}

// abort ends a request under way at once: the host closes its connection
// (the server sees it go, waiting or halfway through the answer), its
// place among the maxInFlight is free for the next one, which starts, and
// the program hears fail "request:fail abort" and complete, once each. An
// abort after the answer, or a second one, frees nothing and calls
// nothing.
func TestRequestAbortFreesItsPlace(t *testing.T) {
	release := make(chan struct{})
	var gone atomic.Int32
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/part":
			fmt.Fprint(w, "part")
			w.(http.Flusher).Flush()
		case "/hold":
		default:
			fmt.Fprint(w, "x")
			return
		}
		select {
		case <-release:
			fmt.Fprint(w, "held")
		case <-r.Context().Done():
			gone.Add(1)
		}
	})
	k := newTasker(t, ts.URL)
	hold := map[string]any{"url": "/hold"}
	k.run(nil, map[string]any{"url": "/part"}, hold, hold, hold)
	waitCount(t, "requests at the server", hits, maxInFlight)

	k.run([]int{0}, map[string]any{"url": "/x"})
	k.shows("[0 0/1/1 request:fail abort]", "[4 1/0/1 200 text x]")
	waitCount(t, "requests the server saw go", &gone, 1)

	k.run([]int{0, 4, 1}, hold, hold, hold)
	k.shows("[0 0/1/1 request:fail abort]", "[1 0/1/1 request:fail abort]", "[4 1/0/1 200 text x]",
		fmt.Sprintf("[7 0/1/1 request:fail at most %d requests at a time]", maxInFlight))
	waitCount(t, "requests the server saw go", &gone, 2)
	waitCount(t, "requests at the server", hits, 7)

	close(release)
	k.shows("[0 0/1/1 request:fail abort]", "[1 0/1/1 request:fail abort]", "[2 1/0/1 200 text held]", "[3 1/0/1 200 text held]",
		"[4 1/0/1 200 text x]", "[5 1/0/1 200 text held]", "[6 1/0/1 200 text held]", "[7 0/1/1 request:fail at most")
	if gone.Load() != 2 {
		t.Fatalf("the server saw %d requests go, want the two aborted", gone.Load())
	}
}

// On a user image the server must be https: plain http, even to the
// phone's own loopback, is refused before any connection; where test
// servers are allowed, plain http goes to the loopback only.
func TestRequestNeedsHTTPS(t *testing.T) {
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	s := serving(t, ts.URL, netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	s.on(func(h *host) { h.testServers = false })
	a.ask(map[string]any{"url": "/x"}, "request:fail the phone's merchant server is not https")
	if hits.Load() != 0 {
		t.Fatalf("%d plain http requests reached the server on a user image", hits.Load())
	}
	s.on(func(h *host) { h.testServers, h.servers[serverMerchant] = true, "http://192.0.2.1:8791" })
	a.ask(map[string]any{"url": "/x"}, "request:fail the phone's merchant server is not https")
	s.on(func(h *host) { h.servers[serverMerchant] = strings.Replace(ts.URL, "127.0.0.1", "localhost", 1) })
	a.ask(map[string]any{"url": "/x"}, "ok 200")

	_, err := (&host{}).client(true).Get("http://192.0.2.1:9/x")
	if err == nil || !strings.Contains(err.Error(), "is not this phone's loopback") {
		t.Errorf("plain http off the loopback: %v", err)
	}

	s.on(func(h *host) { h.servers[serverMerchant] = "http://" + svc.ServiceAddr + ":8791" })
	a.ask(map[string]any{"url": "/x"}, "request:fail the phone's merchant server is not https")
}

// The phone's service address is its own for a host in a network
// namespace of its own (PHONE_APP_NETNS=1), where the image's server is
// there; elsewhere it is any other address.
func TestServiceAddressInOwnNetNS(t *testing.T) {
	var p program
	p.meta.Server = serverMerchant
	at := map[string]string{serverMerchant: "http://" + svc.ServiceAddr + ":8791"}
	if _, err := (&host{testServers: true, servers: at}).server(&p); err == nil {
		t.Error("outside a namespace of the host's own, plain http to the service address is taken")
	}
	_, err := (&host{}).client(true).Get("http://" + svc.ServiceAddr + ":9/x")
	if err == nil || !strings.Contains(err.Error(), "is not this phone's loopback") {
		t.Errorf("plain http to the service address outside a namespace of the host's own: %v", err)
	}
	ownNetNS = true
	t.Cleanup(func() { ownNetNS = false })
	for host, want := range map[string]bool{svc.ServiceAddr: true, "127.0.0.1": true, "localhost": true, "192.0.2.1": false, "100.115.91.2": false} {
		if got := loopback(host); got != want {
			t.Errorf("in a namespace of the host's own, %s the phone's own: %v", host, got)
		}
	}
	if u, err := (&host{testServers: true, servers: at}).server(&p); err != nil || u.Host != svc.ServiceAddr+":8791" {
		t.Errorf("in a namespace of the host's own, the image's server at the service address: %v %v", u, err)
	}
	if _, err := (&host{testServers: false, servers: at}).server(&p); err == nil {
		t.Error("on a user image plain http to the service address is taken")
	}
}

// On a user image the server is https, its certificate checked against
// the phone's CAs, TLS 1.2 at least: a server the CAs vouch for answers;
// one they do not, and one that speaks TLS 1.1 at most, hear no request.
func TestRequestOverHTTPS(t *testing.T) {
	var hits atomic.Int32
	serve := func(tls11 bool) *httptest.Server {
		ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			fmt.Fprint(w, "over "+r.Proto)
		}))
		if tls11 {
			ts.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
		}
		ts.StartTLS()
		t.Cleanup(ts.Close)
		return ts
	}
	ts, old := serve(false), serve(true)
	s := serving(t, ts.URL, netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	s.on(func(h *host) { h.testServers = false })
	a.ask(map[string]any{"url": "/x"}, "request:fail the server cannot be reached")
	roots := x509.NewCertPool()
	roots.AddCert(ts.Certificate())
	s.on(func(h *host) { h.tlsRoots, h.clients = roots, nil })
	a.ask(map[string]any{"url": "/x"}, "ok 200 over HTTP/")
	s.on(func(h *host) { h.servers[serverMerchant] = old.URL })
	a.ask(map[string]any{"url": "/x"}, "request:fail the server cannot be reached")
	if hits.Load() != 1 {
		t.Fatalf("%d requests reached the servers, want the one the phone trusts", hits.Load())
	}
}

// A program that declares no server, or one the phone names no address
// for, makes no request; app.json names a server the phone knows, never
// an address.
func TestRequestNeedsADeclaredServer(t *testing.T) {
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	s := serving(t, ts.URL, netProgram(t, "quiet", ""), netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("quiet").ID}
	a.ask(map[string]any{"url": "/x"}, `request:fail the mini-program declares no server (app.json's "server")`)
	s.on(func(h *host) { h.servers[serverMerchant] = "" })
	s.act(a.index, "", "mp.exit", "")
	s.waitDepth(1)
	a = &asker{s: s, index: s.open("cafe").ID}
	a.ask(map[string]any{"url": "/x"}, "request:fail "+errNoServer)
	if hits.Load() != 0 {
		t.Fatalf("%d requests reached the server", hits.Load())
	}
	for _, server := range []string{"https://shop.example.cn", "http://127.0.0.1:8791", "Merchant"} {
		if err := (meta{Name: "cafe", Server: server}).check(); err == nil || !strings.Contains(err.Error(), "not an address") {
			t.Errorf("server %q: %v", server, err)
		}
	}
}

// Bounds: a request that takes too long fails; a program has maxInFlight
// under way at most, and past its burst it waits for its rate.
func TestRequestBounds(t *testing.T) {
	release := make(chan struct{})
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	})
	s := serving(t, ts.URL, netProgram(t, "cafe", serverMerchant))
	a := &asker{s: s, index: s.open("cafe").ID}
	s.on(func(h *host) { h.reqTimeout = 300 * time.Millisecond })
	a.ask(map[string]any{"url": "/hold"}, "request:fail timeout: no answer in 300ms")

	s.on(func(h *host) { h.reqTimeout = reqTimeout })
	hold := map[string]any{"url": "/hold"}
	a.ask([]any{hold, hold, hold, hold, hold}, fmt.Sprintf("request:fail at most %d requests at a time", maxInFlight))
	close(release)
	s.page(fmt.Sprintf("%d ok 200", a.n))

	s.on(func(h *host) {
		p := h.progByID("cafe")
		p.reqs, p.reqAt = 0, time.Now()
	})
	a.ask(map[string]any{"url": "/x"}, "request:fail too many requests")
}

// A program's rate: a burst of requestBurst, then one per requestEvery.
func TestRequestRate(t *testing.T) {
	var p program
	now := time.Now()
	for i := range requestBurst {
		if !p.spend(now) {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	if p.spend(now) {
		t.Fatal("a request past the burst")
	}
	if !p.spend(now.Add(requestEvery)) || p.spend(now.Add(requestEvery)) {
		t.Fatal("not one more after requestEvery")
	}
	if !p.spend(now.Add(time.Hour)) || p.reqs != requestBurst-1 {
		t.Fatalf("after an hour: %v left", p.reqs)
	}
}

// A closed program kept warm makes no request; the program hears why.
func TestRequestNotWhileClosed(t *testing.T) {
	ts, hits := counted(t, func(w http.ResponseWriter, r *http.Request) {})
	app, _ := json.Marshal(map[string]any{"name": "late", "server": serverMerchant})
	s := serving(t, ts.URL, testProgram(t, "late", fstest.MapFS{"app.json": {Data: app}, "app.js": {Data: []byte(`
Page("index", {
  data: { err: "" },
  onHide: function () {
    var self = this;
    setTimeout(function () {
      phone.request({ url: "/late", fail: function (e) { self.setData({ err: e.errMsg }); } });
    }, 50);
  },
  render: function () { return [ui.text("err " + this.data.err)]; },
});`)}}))
	index := s.open("late")
	s.act(index.ID, "", "mp.exit", "")
	s.waitDepth(1)
	time.Sleep(300 * time.Millisecond)
	if want := "err request:fail " + errHidden; !strings.Contains(screenText(s.open("late")), want) {
		s.page(want)
	}
	if hits.Load() != 0 {
		t.Fatalf("a closed program's request reached the server (%d)", hits.Load())
	}
}

// Under phone-sandbox a runtime opens no socket of its own, whatever its
// engine does: the host's network is for phone.request alone. The runtime
// here is kario-jsrt behind a script that first opens a socket, as a
// compromised engine could, and writes down what it got.
func TestRuntimeOpensNoSocket(t *testing.T) {
	const python = "/usr/bin/python3"
	if _, err := os.Stat(python); err != nil {
		t.Skipf("no %s to open a socket with", python)
	}
	sb := filepath.Join(prebuilt.Prefix(t), "lib", "phone", "bin", "phone-sandbox")
	dir := t.TempDir()
	engine, err := os.ReadFile(jsrtBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "engine"), engine, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" + python + ` -I -c '
import errno, os, socket
try:
    socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
    said = "made"
except OSError as e:
    said = errno.errorcode.get(e.errno, str(e.errno))
open(os.path.join(os.environ["PHONE_DATA_DIR"], "socket"), "w").write(said)
'
exec ` + filepath.Join(dir, "engine") + ` "$@"
`
	wrapper := filepath.Join(dir, "runtime.sh")
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prog := jsProgram(t, "boxed", `Page("index", { render: function () { return [ui.text("boxed")]; } });`, "storage")
	s := startHost(t, prog)
	s.on(func(h *host) { h.sandbox, h.jsrt = sb, wrapper })
	s.open("boxed")
	var data string
	s.on(func(h *host) { data = h.storeDir(prog) })
	said, err := os.ReadFile(filepath.Join(data, "socket"))
	if err != nil || string(said) != "EPERM" {
		t.Fatalf("the runtime opening a socket got %q (%v), want EPERM", said, err)
	}
}

// The order program orders through its server and pays the order the shop
// signed: the cart goes to the merchant server the phone names, in the
// program's name; the order it answers with goes to the Shell as the
// program's payment by order, not the host's unsigned confirmation, and
// the last page shows the shop's order number and amount.
func TestOrderPaysTheShopsSignedOrder(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	var mu sync.Mutex
	var from string
	var cart map[string]map[string]int
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/orders" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		from = r.Header.Get(ui.HeaderMiniProgram)
		_ = json.NewDecoder(r.Body).Decode(&cart)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"order":"kpay1.signed.order","out_trade_no":"CAFE0001","amount":3600}`)
	})
	order := testProgram(t, "order", subFS(t, "programs/order"))
	s := serving(t, ts.URL, order)
	index := s.open("order")
	s.act(index.ID, "scan", "scan", "")
	s.reply(s.req(ui.CapScanQR).Req, ui.ScanResult{Text: "mp|12|Morning Light"}, "")
	menu := s.pushed("mp:order:menu:")
	s.act(menu.ID, "latte", "add", "")
	s.act(menu.ID, "latte", "add", "")
	s.page("Total ¥36.00")
	s.act(menu.ID, "pay", "pay", "")
	m := s.req(ui.CapIntentInvoke)
	var args ui.IntentArgs
	_ = json.Unmarshal(m.Args, &args)
	if m.Origin != order.meta.Name || args != (ui.IntentArgs{Action: pay.Action, Payload: `{"order":"kpay1.signed.order"}`}) {
		t.Fatalf("the payment: origin %q, %+v", m.Origin, args)
	}
	mu.Lock()
	if want := testHostID + "/" + url.PathEscape(order.meta.Name); from != want || !reflect.DeepEqual(cart, map[string]map[string]int{"items": {"latte": 2}}) {
		t.Errorf("the shop was asked by %q for %v, want %q", from, cart, want)
	}
	mu.Unlock()
	raw, _ := json.Marshal(pay.Result{Status: pay.StatusPaid, OutTradeNo: "CAFE0001", PrepayID: "pp_1", App: "com.example.pay", Trust: pay.TrustNotify})
	s.reply(m.Req, ui.IntentRes{App: "com.example.pay", OK: true, Result: string(raw)}, "")
	done := screenText(s.pushed("mp:order:done:"))
	for _, want := range []string{"¥36.00", "Order number CAFE0001", "The order is the shop's, signed by it"} {
		if !strings.Contains(done, want) {
			t.Fatalf("done: %s, want %q", done, want)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.seen {
		if m.T == ui.MsgReq && m.Cap == ui.CapAuthConfirm {
			t.Fatal("the host's unsigned confirmation was asked for")
		}
	}
}

// A shop that does not take the order, or cannot be reached, is not paid
// the host's way instead: only a phone that names no merchant server is.
func TestOrderDoesNotFallBackWhenTheShopFails(t *testing.T) {
	t.Setenv("PHONE_LANG", "en")
	ts, _ := counted(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "closed", http.StatusServiceUnavailable)
	})
	order := testProgram(t, "order", subFS(t, "programs/order"))
	s := serving(t, ts.URL, order)
	index := s.open("order")
	s.act(index.ID, "scan", "scan", "")
	s.reply(s.req(ui.CapScanQR).Req, ui.ScanResult{Text: "mp|12|Morning Light"}, "")
	menu := s.pushed("mp:order:menu:")
	s.act(menu.ID, "latte", "add", "")
	s.page("Total ¥18.00")
	s.act(menu.ID, "pay", "pay", "")
	s.toast("The shop did not take the order (503)")
	ts.Close()
	s.act(menu.ID, "pay", "pay", "")
	s.toast("Cannot reach the shop: request:fail the server cannot be reached")
	if n := s.count(ui.MsgReq); n != 1 {
		t.Fatalf("%d requests reached the Shell, want the scan's alone", n)
	}
}
