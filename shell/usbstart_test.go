package shell

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// usbStartCore is a Shell with its own loop and a stand-in sharing helper,
// whose wait for the link's address is listen.
func usbStartCore(t *testing.T, listen func(addr string, wait time.Duration) (net.Listener, error)) (*Core, *[]string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the helper runs without phone-sandbox, which root refuses")
	}
	bin := t.TempDir()
	standIn(t, filepath.Join(bin, usbHelperProgram), "", "exec "+lookPath(t, "cat")+" <&4 >/dev/null\n")
	c := loopCore(t, bin)
	toasts := &[]string{}
	_ = c.onLoop(func() error {
		c.usb.listen = listen
		c.onToast = func(s string) { *toasts = append(*toasts, s) }
		return nil
	})
	return c, toasts
}

// sharingNotified: the notification with the computer's password is up.
func sharingNotified(c *Core) bool {
	for _, n := range c.notifs {
		if n.app == c.sys && n.n.ID == "usb-sharing" {
			return true
		}
	}
	return false
}

// Trusting the computer sets the link up and waits for its address off
// the loop, which keeps turning meanwhile (keys, frames, a call coming
// in); a start that takes a while says so, and sharing comes on with the
// address. Before, the loop stood still for the whole wait, up to 15 s,
// and the loop watchdog logged a stall after 5.
func TestUSBSharingStartsOffTheLoop(t *testing.T) {
	c, toasts := usbStartCore(t, func(addr string, wait time.Duration) (net.Listener, error) {
		time.Sleep(2 * time.Second)
		return listenWhenUp(addr, wait)
	})
	start := time.Now()
	if err := c.onLoop(func() error { return trustComputer(c, "") }); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("trusting the computer held the loop for %v", took)
	}
	for range 5 {
		asked := time.Now()
		var on bool
		_ = c.onLoop(func() error { on = c.usb.ln != nil; return nil })
		if took := time.Since(asked); took > 200*time.Millisecond {
			t.Fatalf("the loop answered after %v while sharing started", took)
		}
		if on {
			t.Fatal("sharing on before the link's address")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var addr, pass string
	var shown []string
	for end := time.Now().Add(10 * time.Second); addr == ""; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("sharing not on 10s after the trust")
		}
		_ = c.onLoop(func() error {
			addr, pass = c.USBSharing()
			shown = slices.Clone(*toasts)
			return nil
		})
	}
	if pass == "" || !slices.Contains(shown, tr.T("Starting file sharing…")) {
		t.Fatalf("sharing on: password %q, toasts %q", pass, shown)
	}
	_ = c.onLoop(func() error {
		if c.usb.helper == nil || c.usb.start != nil || !sharingNotified(c) {
			t.Errorf("sharing on: helper %v, start %v, notification %v", c.usb.helper != nil, c.usb.start != nil, sharingNotified(c))
		}
		return nil
	})
}

// The cable out while a start waits for the link's address ends the trust
// at once; the start, when it ends, closes the socket it got, and sharing
// stays off.
func TestUSBSharingStartOvertakenByTheCable(t *testing.T) {
	gate := make(chan struct{})
	var mu sync.Mutex
	var got net.Listener
	c, toasts := usbStartCore(t, func(addr string, wait time.Duration) (net.Listener, error) {
		<-gate
		ln, err := listenWhenUp(addr, wait)
		mu.Lock()
		got = ln
		mu.Unlock()
		return ln, err
	})
	if err := c.onLoop(func() error { return trustComputer(c, "") }); err != nil {
		t.Fatal(err)
	}
	var done chan struct{}
	_ = c.onLoop(func() error {
		if err := c.PlugUSB(false); err != nil {
			return err
		}
		if c.usb.trusted || c.usb.start != nil {
			t.Errorf("the cable out: trusted %v, start %v", c.usb.trusted, c.usb.start != nil)
		}
		done = c.usb.netDone
		return nil
	})
	close(gate)
	<-done
	_ = c.onLoop(func() error {
		if addr, _ := c.USBSharing(); addr != "" || c.usb.ln != nil || c.usb.helper != nil || sharingNotified(c) {
			t.Errorf("a start the cable overtook: sharing on %q, helper %v", addr, c.usb.helper != nil)
		}
		if slices.Contains(*toasts, tr.T("Starting file sharing…")) {
			t.Errorf("toasts %q: the start's note after the cable came out", *toasts)
		}
		return nil
	})
	mu.Lock()
	ln := got
	mu.Unlock()
	if ln == nil {
		t.Fatal("the start got no socket")
	}
	if conn, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		conn.Close()
		t.Fatalf("the overtaken start's socket %s still takes connections", ln.Addr())
	}
}

// The link's changes off the loop run one after the other in the order
// asked: a take-down never overtakes the start it undoes.
func TestUSBNetOpsInOrder(t *testing.T) {
	c := &Core{}
	gate := make(chan struct{})
	var mu sync.Mutex
	var order []int
	ran := func(n int) func() {
		return func() {
			mu.Lock()
			order = append(order, n)
			mu.Unlock()
		}
	}
	c.usbNetOp(func() { <-gate; ran(1)() })
	c.usbNetOp(ran(2))
	c.usbNetOp(ran(3))
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	early := slices.Clone(order)
	mu.Unlock()
	if len(early) != 0 {
		t.Fatalf("ran before the change asked first ended: %v", early)
	}
	close(gate)
	<-c.usb.netDone
	if !slices.Equal(order, []int{1, 2, 3}) {
		t.Fatalf("order %v", order)
	}
}
