package wire

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func dialWait(t *testing.T, path string) *Client {
	t.Helper()
	for i := 0; i < 50; i++ {
		if c, err := Dial(path); err == nil {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no service at %s", path)
	return nil
}

// A limited connection holds at most that many files no message took, in
// the order they came; the ones past it are closed as they arrive, and a
// file taken frees its place.
func TestLimitFiles(t *testing.T) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	send, recv := New(os.NewFile(uintptr(pair[0]), "a")), New(os.NewFile(uintptr(pair[1]), "b"))
	defer send.Close()
	defer recv.Close()
	recv.LimitFiles(2)
	dir := t.TempDir()
	open := func(name string) *os.File {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	read := func(f *os.File) string {
		raw, _ := io.ReadAll(f)
		f.Close()
		return string(raw)
	}
	var m map[string]int
	for i, names := range [][]string{{"one", "two", "three"}, {"four"}} {
		var files []*os.File
		for _, n := range names {
			files = append(files, open(n))
		}
		if err := send.SendFiles(map[string]int{"fds": len(files)}, files...); err != nil {
			t.Fatal(err)
		}
		if err := recv.Recv(&m); err != nil {
			t.Fatal(err)
		}
		got := recv.TakeFiles(m["fds"])
		switch {
		case i == 0 && (len(got) != 2 || read(got[0]) != "one" || read(got[1]) != "two"):
			t.Fatalf("kept %d of three", len(got))
		case i == 1 && (len(got) != 1 || read(got[0]) != "four"):
			t.Fatalf("after two were taken: %d", len(got))
		}
	}
}

// A Recv waiting on a Unix socket fails with what ended the wait: the read's
// deadline or the connection closed under it. Before, it failed with
// bufio.ErrBadReadCount (with an error ReadMsgUnix returns -1 bytes), and
// the bytes counted for the files went back by one.
func TestRecvFailsWithWhatEndedIt(t *testing.T) {
	for _, want := range []error{os.ErrDeadlineExceeded, net.ErrClosed} {
		t.Run(want.Error(), func(t *testing.T) {
			pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			send, recv := New(os.NewFile(uintptr(pair[0]), "a")), New(os.NewFile(uintptr(pair[1]), "b"))
			defer send.Close()
			defer recv.Close()
			p := filepath.Join(t.TempDir(), "photo")
			if err := os.WriteFile(p, []byte("pixels"), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := send.SendFiles(map[string]int{"fds": 1}, f); err != nil {
				t.Fatal(err)
			}
			var m map[string]int
			if err := recv.Recv(&m); err != nil {
				t.Fatal(err)
			}
			got := recv.TakeFiles(m["fds"])
			if len(got) != 1 {
				t.Fatalf("%d files with the message", len(got))
			}
			raw, _ := io.ReadAll(got[0])
			got[0].Close()
			if string(raw) != "pixels" {
				t.Fatalf("the file holds %q", raw)
			}
			if want == net.ErrClosed {
				time.AfterFunc(50*time.Millisecond, func() { recv.Close() })
			} else {
				_ = recv.uc.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			}
			if err := recv.Recv(&m); !errors.Is(err, want) {
				t.Errorf("Recv: %v, want %v", err, want)
			}
			recv.fmu.Lock()
			read, end := recv.read, recv.end
			recv.fmu.Unlock()
			if read != end {
				t.Errorf("%d bytes counted read, %d were", read, end)
			}
		})
	}
}

func TestServeFilesTakesRequestFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "files.sock")
	go func() {
		_ = ServeFiles(path, func(method string, _ json.RawMessage, files []*os.File) (any, error) {
			defer closeAll(files)
			if len(files) != 1 {
				return map[string]int{"files": len(files)}, nil
			}
			raw, err := io.ReadAll(files[0])
			return map[string]string{"read": string(raw)}, err
		})
	}()
	plain := filepath.Join(dir, "plain.sock")
	go func() {
		_ = Serve(plain, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}()
	src := filepath.Join(dir, "video")
	if err := os.WriteFile(src, []byte("frames"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got struct {
		Read  string `json:"read"`
		Files int    `json:"files"`
	}
	if err := dialWait(t, path).CallWith("read", nil, []*os.File{f}, &got); err != nil || got.Read != "frames" {
		t.Fatalf("ServeFiles read %q, %v", got.Read, err)
	}
	if err := dialWait(t, plain).CallWith("read", nil, []*os.File{f}, nil); err != nil {
		t.Fatalf("a plain service failed a call carrying a file: %v", err)
	}
}
