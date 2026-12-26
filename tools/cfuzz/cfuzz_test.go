// Package cfuzz fuzzes the C and C++ parsers from Go: their harnesses
// (sdk/c/fuzz_lines.c, telephonyd/test/json_lines.cpp, rpc_lines.cpp and
// state_files.cpp, jsrt/src/fuzz_ws.c, fuzz_ws_answer.c, fuzz_fetch_head.c,
// fuzz_utf8.c and fuzz_ring.c), built with the address and undefined
// behaviour sanitizers (make fuzz builds them into /tmp/fuzz/bin), read the
// fuzzed input from a socket or a pipe; a sanitizer's report or a crash
// fails the input. The targets are skipped when the harnesses are not
// built (make test).
package cfuzz

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
)

// harness is the built harness's path, from KARIO_CFUZZ_BIN (a directory);
// one missing or older than its sources skips the test, or fails it under
// KARIO_PREBUILT_REQUIRED (prebuilt.FuzzHarness).
func harness(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("KARIO_CFUZZ_BIN")
	if dir == "" {
		t.Skip("KARIO_CFUZZ_BIN is not set (make fuzz builds the C harnesses)")
	}
	return prebuilt.FuzzHarness(t, dir, name)
}

// run runs cmd and fails on anything but a clean exit within the time.
func run(t *testing.T, cmd *exec.Cmd, stderr *bytes.Buffer) {
	t.Helper()
	err := cmd.Wait()
	var exit *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || cmd.ProcessState != nil && !cmd.ProcessState.Exited():
		t.Fatalf("the harness hung or was killed: %v\n%s", err, stderr.Bytes())
	case errors.As(err, &exit):
		t.Fatalf("the harness failed (%v):\n%s", err, stderr.Bytes())
	case err != nil:
		t.Fatal(err)
	}
}

func lines(ls ...string) []byte {
	var b []byte
	for _, l := range ls {
		b = append(append(b, l...), '\n')
	}
	return b
}

// FuzzPhoneUI is what the Shell sends a C or C++ app: libphoneui's JSON
// reader takes every line apart.
func FuzzPhoneUI(f *testing.F) {
	f.Add(lines(`{"t":"start","value":"kario://notes/1"}`, `{"t":"ping","value":"7"}`,
		`{"t":"action","screen":"home","node":"q","action":"go","value":"x","fields":{"q":"caf\u00e9 \ud83d\ude00","n":[1,{"a":null}]}}`,
		`{"t":"event","event":"x"}`, `{"t":"res","req":1,"ok":true,"data":{"text":"hi"}}`, `{"t":"lifecycle","state":"background"}`))
	f.Add(lines(`{"t":"action","fields":{"q":"\u"}}`, `{"t":"res","req":1,"err":"no"}`, `{"t":"popped","screen":"a\\"}`))
	f.Fuzz(phoneUI)
}

// phoneUI runs the libphoneui harness on what a Shell sends it.
func phoneUI(t *testing.T, data []byte) {
	bin := harness(t, "phoneui-lines")
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	app := os.NewFile(uintptr(fds[1]), "app")
	nc, err := net.FileConn(os.NewFile(uintptr(fds[0]), "shell"))
	if err != nil {
		t.Fatal(err)
	}
	shell := nc.(*net.UnixConn)
	defer shell.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	var stderr bytes.Buffer
	cmd.Env = []string{"PHONE_UI_FD=3", "PHONE_APP_ID=com.example.c", "ASAN_OPTIONS=detect_leaks=0"}
	cmd.ExtraFiles, cmd.Stderr = []*os.File{app}, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	app.Close()
	go io.Copy(io.Discard, shell)
	shell.Write(data)
	shell.CloseWrite()
	run(t, cmd, &stderr)
}

// FuzzTelephonydJSON is a request line to phone-telephonyd's control
// socket, read by its own JSON parser.
func FuzzTelephonydJSON(f *testing.F) {
	f.Add(lines(`{"id":1,"method":"dial","params":{"number":"+8613800138000","sim":1}}`,
		`{"id":2,"method":"sms.send","params":{"to":"10086","text":"caf\u00e9 \ud83d\ude00 \"q\"","parts":[1,2.5,-3e2]}}`,
		`{"id":3,"ok":true,"result":null}`, `[true,false,{},[],""]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "telephonyd-json")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=0"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// FuzzTelephonydRPC is what the Shell, phone-smsd and phone-audiod write
// on phone-telephonyd's socket: the requests, served by the real server
// over the simulated modem (telephonyd/test/rpc_lines.cpp), each line
// answered once and in its time.
func FuzzTelephonydRPC(f *testing.F) {
	f.Add(lines(`{"id":1,"method":"status"}`, `{"id":2,"method":"subscribe"}`, `{"id":3,"method":"radio.set","params":{"on":false}}`,
		`{"id":4,"method":"radio.set","params":{"on":true}}`, `{"id":5,"method":"data.set","params":{"on":true}}`,
		`{"id":6,"method":"roaming.set","params":{"on":true,"national":false}}`, `{"id":7,"method":"apn.list"}`,
		`{"id":8,"method":"apn.set","params":{"op":"save","apn":{"id":"cmnet","name":"CMNET","apn":"cmnet.test","types":["default"],"ip_type":"ipv4"}}}`,
		`{"id":9,"method":"apn.mms"}`, `{"id":10,"method":"mms.connect"}`, `{"id":11,"method":"mms.disconnect"}`))
	f.Add(lines(`{"id":1,"method":"dial","params":{"number":"13800000001"}}`, `{"id":2,"method":"calls"}`,
		`{"id":3,"method":"dtmf","params":{"call_id":"1","tones":"123#"}}`, `{"id":4,"method":"hold","params":{"call_id":"1","on":true}}`,
		`{"id":5,"method":"mute","params":{"call_id":"1","on":true}}`, `{"id":6,"method":"sim.ring","params":{"number":"13700000000"}}`,
		`{"id":7,"method":"answer","params":{"call_id":"2"}}`, `{"id":8,"method":"sim.hangup","params":{"number":"13700000000"}}`,
		`{"id":9,"method":"hangup","params":{"call_id":"1","blocked":true}}`, `{"id":10,"method":"log"}`))
	f.Add(lines(`{"id":1,"method":"sms.send","params":{"to":"10086","text":"caf\u00e9 \ud83d\ude00","id":"o1"}}`,
		`{"id":2,"method":"sim.sms","params":{"from":"10086","text":"held","held":true}}`, `{"id":3,"method":"sms.pending"}`,
		`{"id":4,"method":"sms.ack","params":{"keys":["m1@failed","nothing"]}}`, `{"id":5,"method":"sms.legacy"}`,
		`{"id":6,"method":"sms.legacy_drop"}`, `{"id":7,"method":"sim.sms","params":{"from":"10086","data":"0041","class":0}}`,
		`{"id":8,"method":"sim.cb","params":{"channel":4371,"serial":12288,"text":"Flood warning"}}`))
	f.Add(lines(`{"id":1,"method":"ussd.initiate","params":{"code":"*101#"}}`, `{"id":2,"method":"ussd.respond","params":{"text":"1"}}`,
		`{"id":3,"method":"ussd.cancel"}`, `{"id":4,"method":"sim.ussd","params":{"text":"Your plan renews tomorrow.","request":false}}`,
		`{"id":5,"method":"sim.network","params":{"sim_mcc":"334","net_mcc":"334","nitz_offset":-360,"nitz_dst":1,"spn":"x"}}`,
		`{"id":6,"method":"sim.roam","params":{"net_mcc":"262","net_mnc":"02","operator":"Vodafone.de"}}`,
		`{"id":7,"method":"sim.lock","params":{"pin":"1234"}}`, `{"id":8,"method":"sim.unlock","params":{"pin":"12"}}`,
		`{"id":9,"method":"sim.unlock","params":{"pin":"1234"}}`, `{"id":10,"method":"sim.pin_lock","params":{"pin":"1234","on":true}}`,
		`{"id":11,"method":"sim.change_pin","params":{"pin":"1234","new_pin":"2468"}}`, `{"id":12,"method":"phonebook.read"}`,
		`{"id":13,"method":"callwaiting.set","params":{"on":false}}`, `{"id":14,"method":"callwaiting.get"}`,
		`{"id":15,"method":"callwaiting.set","params":{"on":"no"}}`))
	f.Add(lines(`{"id":1,"method":"log.import","params":{"entries":[{"number":"13800000001","dir":"in","result":"answered","at":1700000000,"duration":30},{"number":"x"}]}}`,
		`{"id":2,"method":"log.delete","params":{"ids":["i1","nope",3]}}`, `{"id":3,"method":"sim.slow","params":{"dial_ms":3000,"answer_ms":5000}}`,
		`{"id":4,"method":"dial","params":{"number":"10086"}}`, `{"id":5,"method":"nope"}`, `not json`, `[1]`, ``,
		`{"id":"x","method":7,"params":[]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "telephonyd-rpc")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1:max_allocation_size_mb=64", "TMPDIR=" + t.TempDir()}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// stateFiles is telephonyd/test/state_files.cpp's input: the byte saying
// which files there are, then each one's bytes, NUL between them.
func stateFiles(files map[int]string) []byte {
	b := []byte{0}
	for i := 0; i < 8; i++ {
		if i > 0 {
			b = append(b, 0)
		}
		if f, ok := files[i]; ok {
			b[0] |= 1 << i
			b = append(b, f...)
		}
	}
	return b
}

// FuzzTelephonydState is what phone-telephonyd reads from its state
// directory when it starts (telephony.json, radio.json, the user's
// apns.json, each with its copy) and its data files (the simulated
// network's, the carriers' APNs): a damaged or tampered file is read as
// far as it is sound, within the service's bounds, and written out again
// it reads back the same (telephonyd/test/state_files.cpp).
func FuzzTelephonydState(f *testing.F) {
	const (
		telephony = iota
		telephonyBak
		radio
		radioBak
		apns
		apnsBak
		network
		db
	)
	log := `{"log":[{"number":"13800000001","dir":"in","result":"answered","at":1700000300,"duration":30},` +
		`{"number":"10086","dir":"out","result":"outgoing","at":1700000000,"duration":0,"id":"i3","imported":true}],` +
		`"pending":[{"event":"sms","key":"m1","sms":{"id":"m1","peer":"10086","dir":"in","text":"caf\u00e9","at":6}},` +
		`{"event":"cb","key":"c1","cb":{"id":"c1","channel":4370,"serial":1,"text":"x"}}],"sms":[{"from":"10086","text":"old"}]}`
	user := `{"carriers":{"46000":{"selected":"u1","next":2,"apns":[{"id":"u1","name":"Office","apn":"corp.example","types":["default"],` +
		`"ip_type":"ipv4","auth":"pap","user":"me","password":"pw","edited":true},{"id":"mms","name":"MMS","apn":"cmwap","types":["mms"],` +
		`"mmsc":"http://mmsc.example","mms_proxy":"10.0.0.172","mms_port":80}]},"46001":{"selected":"3gnet","next":1}}}`
	carriers := `{"carriers":[{"name":"China Mobile","mcc":"460","mnc":["00","02"],"apns":[{"id":"cmnet","name":"CMNET","apn":"cmnet","types":["default","ia"]}]}]}`
	f.Add(stateFiles(map[int]string{telephony: log, telephonyBak: log, radio: `{"radio":false,"data":true,"roaming":true,"national":false}`,
		radioBak: `{"radio":true}`, apns: user, apnsBak: user, db: carriers}))
	f.Add(stateFiles(map[int]string{telephony: log[:len(log)/2], telephonyBak: log, radio: `{"radio":`, apns: user[:40], apnsBak: user}))
	f.Add(stateFiles(map[int]string{telephony: `[]`, telephonyBak: `{"log":{}}`, radio: ``, radioBak: `{"radio":1}`, apns: `{"carriers":[]}`}))
	f.Add(stateFiles(map[int]string{network: `{"operator":"Kario Mobile","sim_mcc":"460","net_mcc":"460","nitz_offset":480,"nitz_dst":0,` +
		`"sim_contacts":[{"name":"A","number":"10086"}],"sms_replies":{"ping":"pong"}}`, db: carriers}))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "telephonyd-state")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1:max_allocation_size_mb=64", "TMPDIR=" + t.TempDir()}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// FuzzTelephonydMM is what a modem says to phone-telephonyd in text: an
// SMS's or the network's time, the phone book's AT answers, the EF_ADN
// records and the IMS registration the board's programs print,
// ModemManager's /proc status; read
// within what telephonyd promises (telephonyd/test/mm_text.cpp). The first
// byte picks the reader; for an EF_ADN record the rest is its bytes.
func FuzzTelephonydMM(f *testing.F) {
	const (
		times = iota
		cpbrRange
		cpbr
		ucs2
		cscs
		adn
		simBook
		sigCgt
		ucs2Book   = cpbr | 8
		bookFailed = simBook | 8
		imsFailed  = sigCgt | 8
	)
	in := func(how byte, s string) []byte { return append([]byte{how}, s...) }
	record := func(h string) []byte {
		b, err := hex.DecodeString(h)
		if err != nil {
			f.Fatal(err)
		}
		return in(adn, string(b))
	}
	f.Add(in(times, "2026-11-09T10:20:30+08:00"))
	f.Add(in(times, "2026-11-09T02:20:30.250Z"))
	f.Add(in(times, "2026-11-09T07:50:30+0530"))
	f.Add(in(cpbrRange, "\r\n+CPBR: (1-250),40,14\r\n\r\nOK"))
	f.Add(in(ucs2Book, "+CPBR: 1,\"13800138000\",129,\"59885988\"\r\n+CPBR: 2,\"00310030003000380036\",129,\"004F00660066006900630065\"\r\n"+
		"+CPBR: 3,\"861088886666\",145,\"0042006F0062\"\r\n+CPBR: 4,\"\",129,\"\"\r\nOK\r\n"))
	f.Add(in(cpbr, "+CPBR: 7,\"10086\",129,\"Say \"\"hi\"\", Bob\"\r\n+CPBR: 8,\"10010\",129,\"a\\22b\"\r\nOK"))
	f.Add(in(ucs2, "D83DDE00598800410042"))
	f.Add(in(cscs, "+CSCS: \"UCS2\"\r\nOK"))
	f.Add(record("4d756dffffffffffffffffffffff0891683108108300f0ffffffffff"))
	f.Add(record("8059885988FFFFFFFFFFFFFFFFFF07813108108300F0FFFFFFFFFFFF"))
	f.Add(record("81040898b2b0bdffffffffffffff04811a00fbffffffffffffffffff"))
	f.Add(record("8203598088d041ffffffffffffff05815985c8f1ffffffffffffffff"))
	f.Add(record("611b65ffffffffffffffffffffff03914402ffffffffffffffffffff"))
	f.Add(in(simBook, "1 4d756dffffffffffffffffffffff0891683108108300f0ffffffffff\n12 04810180f6ffffffffffffffffff\r\nsim-phonebook: a note\n"))
	f.Add(in(bookFailed, "sim-phonebook: no phone book on the card\nerror: more\n"))
	f.Add(in(sigCgt, "Name:\tModemManager\nSigIgn:\t0000000000001000\nSigCgt:\t0000000000014a02\nCapEff:\t0\n"))
	f.Add(in(sigCgt, " registered\r\n"))
	f.Add(in(imsFailed, "phone-qcom-ims: no IMSA service\nmore\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "telephonyd-mm")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1:max_allocation_size_mb=64"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// FuzzWebSocketFrames is what a WebSocket server sends a TypeScript app:
// kario-jsrt's frame reader (jsrt/src/wsframe.c) takes it apart in pieces
// and checks its invariants (fuzz_ws.c); the first byte picks the pieces.
func FuzzWebSocketFrames(f *testing.F) {
	frame := func(op byte, p string) string {
		b := []byte{0x80 | op}
		switch n := len(p); {
		case n < 126:
			b = append(b, byte(n))
		case n < 65536:
			b = append(b, 126, byte(n>>8), byte(n))
		default:
			b = append(b, 127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		}
		return string(append(b, p...))
	}
	f.Add([]byte("\x07" + frame(1, "hello") + frame(2, "\x00\x01") + frame(9, "p") + frame(10, "") + frame(8, "\x03\xe8bye")))
	f.Add([]byte("\x03" + "\x01\x03caf" + frame(9, "x") + "\x80\x02\xc3\xa9" + frame(1, strings.Repeat("y", 300))))
	f.Add([]byte("\x00" + frame(2, strings.Repeat("z", 70000)) + frame(8, "")))
	f.Add([]byte("\x05\x82\x7f\x7f\xff\xff\xff\xff\xff\xff\xff"))
	f.Add([]byte("\x02" + frame(1, "\xc3\x28") + frame(8, "\x03")))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "ws-frames")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// FuzzWebSocketAnswer is a WebSocket server's answer to the opening
// handshake: kario-jsrt's check of it (jsrt/src/wsframe.c) against the
// harness's own reading (fuzz_ws_answer.c); the first byte picks the
// protocols the client offered.
func FuzzWebSocketAnswer(f *testing.F) {
	const accept = "Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n"
	ok := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" + accept
	f.Add([]byte("\x00" + ok + "\r\n\x81\x02hi"))
	f.Add([]byte("\x01" + ok + "Sec-WebSocket-Protocol: chat\r\n\r\n"))
	f.Add([]byte("\x02" + "HTTP/1.1 101 Switching Protocols\r\nupgrade:WebSocket \r\nconnection: keep-alive, Upgrade\r\n" + accept + "sec-websocket-protocol:\tsuperchat\r\n\r\n"))
	f.Add([]byte("\x03" + ok + "Sec-WebSocket-Protocol: v3.kario\r\n\r\n"))
	f.Add([]byte("\x00" + ok + "Sec-WebSocket-Extensions: permessage-deflate\r\n\r\n"))
	f.Add([]byte("\x00HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"))
	f.Add([]byte("\x00HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "ws-answer")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// FuzzFetchHead is a server's response headers as libcurl hands them to
// fetch, line by line: kario-jsrt's check of each line and its split of
// them into the app's headers (jsrt/src/fetchhead.c) against the
// harness's own reading (fuzz_fetch_head.c).
func FuzzFetchHead(f *testing.F) {
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nSet-Cookie: a=1\r\nset-cookie: b=2\r\n__proto__: p\r\nConstructor: c\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 301 Moved Permanently\r\nLocation: /next\r\nSet-Cookie: a=1\r\n\r\nHTTP/1.1 200 OK\r\nX-A: 1\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nA:  b \r\nA:\r\nA:\t c\r\nb: \xc3\xa9\xff\r\n\r\n"))
	f.Add([]byte("HTTP/2 200\r\nx-a: 1\r\nx-a: 2\r\ncontent-length: 2\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 200 OK\r\n" + strings.Repeat("a:x\n", 2000) + "\n"))
	f.Add([]byte("HTTP/1.1 200 OK\r\n" + strings.Repeat("a:x\n", 2100) + "\n")) // past the harness's 8 KB
	f.Add([]byte("HTTP/1.1 200 OK\r\nX: a\x00b\r\nY: c\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 200 OK\r\nA: 1\r\n fold\r\nno colon\r\n:empty\r\nb@d: x\r\nv: \x7f\r\nw: a\rb\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nX-Trailer: 1\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 204 No Content\r\n\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "fetch-head")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}

// A line nested deeper than any message is refused, not followed down
// until the stack runs out.
func TestDeepNesting(t *testing.T) {
	deep := strings.Repeat("[", 300000)
	t.Run("telephonyd", func(t *testing.T) {
		bin := harness(t, "telephonyd-json")
		cmd := exec.Command(bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=0"}
		cmd.Stdin, cmd.Stderr = strings.NewReader(deep+"\n"), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
	t.Run("phoneui", func(t *testing.T) {
		phoneUI(t, []byte(`{"t":"action","fields":`+deep+"}\n"))
	})
}
