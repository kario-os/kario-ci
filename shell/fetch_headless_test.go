package shell

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// Selftests run at once on one machine (make pixel-selftest's form
// factors, make selftest's parts): the script's fetch server takes a free
// port in each, and fill gives the app its address.
func TestFetchServerOfTwoSelftestsAtOnce(t *testing.T) {
	var arg string
	for _, l := range strings.Split(SelftestScript, "\n") {
		if a, ok := strings.CutPrefix(l, "fetch-server "); ok {
			arg = a
		}
	}
	if arg == "" {
		t.Fatal("the script starts no fetch server")
	}
	var urls []string
	for range 2 {
		r := &Runner{C: snapCore(t), Out: io.Discard}
		if err := r.step("fetch-server", arg); err != nil {
			t.Fatalf("fetch-server %s: %v", arg, err)
		}
		u := r.fillText("{fetch}")
		res, err := http.Post(u+"/register", "application/json", strings.NewReader(`{"app":"x"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if err := r.step("fetch-got", `POST /register "app":"x" 1000`); err != nil {
			t.Error(err)
		}
		urls = append(urls, u)
	}
	if !strings.HasPrefix(urls[0], "http://127.0.0.1:") || urls[0] == urls[1] {
		t.Errorf("the servers' URLs %v", urls)
	}
}

// The browser's ad network case types a .localhost name of its own with
// the chat server's port, which {chat-port} is.
func TestFillChatPort(t *testing.T) {
	c := snapCore(t)
	c.cfg.AppEnv = append([]string{ui.EnvChatServer + "=http://127.0.0.1:8791/"}, c.cfg.AppEnv...)
	r := &Runner{C: c, Out: io.Discard}
	if got, want := r.fillText("http://phone-test-vendor.localhost:{chat-port}/vendor {chat}/tools"),
		"http://phone-test-vendor.localhost:8791/vendor http://127.0.0.1:8791/tools"; got != want {
		t.Errorf("fill gives %q, want %q", got, want)
	}
}

// The web view's certificate case: tls-server's page is https on a free
// port with a certificate from no authority the system trusts, and fill
// gives its address.
func TestTLSServer(t *testing.T) {
	r := &Runner{C: snapCore(t), Out: io.Discard}
	if err := r.step("tls-server", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	u := r.fillText("{tls}/")
	if !strings.HasPrefix(u, "https://127.0.0.1:") {
		t.Fatalf("{tls} is %q", u)
	}
	var unknown x509.UnknownAuthorityError
	if _, err := http.Get(u); !errors.As(err, &unknown) {
		t.Errorf("with the system's roots: %v, want an unknown authority", err)
	}
	insecure := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	res, err := insecure.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "ok" {
		t.Errorf("the page is %q", body)
	}
	if err := r.step("tls-server", "127.0.0.1:0"); err != nil || r.fillText("{tls}/") != u {
		t.Errorf("a second tls-server: %v, {tls} %q", err, r.fillText("{tls}/"))
	}
}

// fetch-server's https twin: {fetch-https} on another free port of the
// host, with a certificate from an authority nobody trusts until
// fetch-trust on adds it to the system's bundle; it keeps its own requests
// (fetch-got https) and echoes on /ws over TLS. off, and the end of a case
// that left it on, put the bundle back to the byte.
func TestFetchServerHTTPS(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "ca-certificates.crt")
	before := []byte("# the image's authorities\n")
	if err := os.WriteFile(bundle, before, 0o644); err != nil {
		t.Fatal(err)
	}
	old := caBundle
	caBundle = bundle
	t.Cleanup(func() { caBundle = old })

	r := &Runner{C: snapCore(t), Out: io.Discard}
	if err := r.step("fetch-trust", "on"); err == nil {
		t.Error("fetch-trust on before fetch-server")
	}
	if err := r.step("fetch-server", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	u, plain := r.fillText("{fetch-https}"), r.fillText("{fetch}")
	if !strings.HasPrefix(u, "https://127.0.0.1:") || strings.TrimPrefix(u, "https") == strings.TrimPrefix(plain, "http") {
		t.Fatalf("{fetch-https} %q beside {fetch} %q", u, plain)
	}
	roots := func() *tls.Config {
		raw, _ := os.ReadFile(bundle)
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(raw)
		return &tls.Config{RootCAs: pool}
	}
	client := func() *http.Client { return &http.Client{Transport: &http.Transport{TLSClientConfig: roots()}} }
	var unknown x509.UnknownAuthorityError
	if _, err := client().Get(u + "/"); !errors.As(err, &unknown) {
		t.Fatalf("before fetch-trust: %v, want an unknown authority", err)
	}

	if err := r.step("fetch-trust", "on"); err != nil {
		t.Fatal(err)
	}
	if err := r.step("fetch-trust", "on"); err == nil {
		t.Error("fetch-trust on twice")
	}
	res, err := client().Post(u+"/register", "text/plain", strings.NewReader("over https"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "ok" || res.Proto != "HTTP/1.1" {
		t.Errorf("POST over https: %s %q", res.Proto, body)
	}
	if err := r.step("fetch-got", "https POST /register over https 1000"); err != nil {
		t.Error(err)
	}
	if err := r.step("fetch-got", "POST /register over https 300"); err == nil {
		t.Error("the http server got the https one's request")
	}

	conn, err := tls.Dial("tcp", strings.TrimPrefix(u, "https://"), roots())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", key)
	br := bufio.NewReader(conn)
	if hs, err := http.ReadResponse(br, nil); err != nil || hs.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("wss handshake: %v %+v", err, hs)
	}
	text := "hello kario"
	frame := append([]byte{0x81, 0x80 | byte(len(text)), 0, 0, 0, 0}, text...)
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 2+len(text))
	if _, err := io.ReadFull(br, echo); err != nil || string(echo[2:]) != text {
		t.Errorf("wss echo %q: %v", echo, err)
	}
	if err := r.step("fetch-got", "https WS /ws hello kario 1000"); err != nil {
		t.Error(err)
	}

	if err := r.step("fetch-trust", "off"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(bundle); string(after) != string(before) {
		t.Errorf("after fetch-trust off the bundle is %q", after)
	}
	if err := r.step("fetch-trust", "on"); err != nil {
		t.Fatal(err)
	}
	r.fetchTrustEnd()
	if after, _ := os.ReadFile(bundle); string(after) != string(before) {
		t.Errorf("after a case that left fetch-trust on the bundle is %q", after)
	}
}

// What examples/netcheck checks against the server: a stream in two
// halves a second apart, a request held until the client goes away (which
// it notes; /held answers only once one is held, for the client to go
// then), cookies set and sent back, a WebSocket echo.
func TestFetchServerPaths(t *testing.T) {
	if !alone(t) {
		return
	}
	r := &Runner{C: snapCore(t), Out: io.Discard}
	if err := r.step("fetch-server", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	base := r.fillText("{fetch}")

	res, err := http.Get(base + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var first, last time.Time
	buf := make([]byte, 64<<10)
	for {
		k, err := res.Body.Read(buf)
		if k > 0 {
			if first.IsZero() {
				first = time.Now()
			}
			last, n = time.Now(), n+k
		}
		if err != nil {
			break
		}
	}
	res.Body.Close()
	if n != 256<<10 || last.Sub(first) < 900*time.Millisecond {
		t.Errorf("stream: %d bytes, the last %v after the first", n, last.Sub(first))
	}

	held := func(ctx context.Context) (string, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/held", nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return string(raw), nil
	}
	early, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	if got, err := held(early); err == nil {
		t.Errorf("held answered %q with no /hold held", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/hold", nil)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		gone <- err
	}()
	if got, err := held(context.Background()); err != nil || got != "true" {
		t.Errorf("held with a /hold on its way: %q, %v", got, err)
	}
	cancel()
	if err := <-gone; err == nil {
		t.Error("hold: answered")
	}
	if err := r.step("fetch-got", "GET /hold gone 2000"); err != nil {
		t.Error(err)
	}

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	get := func(path string) string {
		res, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return string(raw)
	}
	if got := get("/cookie/get"); got != "" {
		t.Errorf("cookies before: %q", got)
	}
	get("/cookie/set")
	if got := get("/cookie/get"); got != "keep=1; sid=netcheck" {
		t.Errorf("cookies sent back: %q", got)
	}

	conn, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", key)
	br := bufio.NewReader(conn)
	hs, err := http.ReadResponse(br, nil)
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if err != nil || hs.StatusCode != http.StatusSwitchingProtocols || hs.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("handshake: %v %+v", err, hs)
	}
	masked := func(op byte, p string) []byte {
		mask := []byte{1, 2, 3, 4}
		b := append([]byte{0x80 | op, 0x80 | byte(len(p))}, mask...)
		for i := range len(p) {
			b = append(b, p[i]^mask[i&3])
		}
		return b
	}
	for _, f := range [][]byte{masked(1, "hello kario"), masked(9, "hi"), masked(8, "\x03\xe8")} {
		if _, err := conn.Write(f); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for range 3 {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			t.Fatalf("after %q: %v", got, err)
		}
		p := make([]byte, h[1]&0x7f)
		if _, err := io.ReadFull(br, p); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d %q", h[0]&0x0f, p))
	}
	if want := []string{`1 "hello kario"`, `10 "hi"`, `8 "\x03\xe8"`}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("WebSocket frames %q, want %q", got, want)
	}
	if err := r.step("fetch-got", "WS /ws hello kario 1000"); err != nil {
		t.Error(err)
	}
}
