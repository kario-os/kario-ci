// Package sdwatch pets systemd's watchdog (WatchdogSec= in a service's
// unit) for a system service, from where its requests or its engine loop
// pass: a service held up there stops petting, and systemd ends it and
// starts it again (docs/17 §5.6). A ticker petting on its own, whatever
// the service does, would keep a deadlocked service as it is for good.
package sdwatch

import (
	"errors"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Notify sends a state ("WATCHDOG=1") to systemd over $NOTIFY_SOCKET.
func Notify(state string) error {
	sock := os.Getenv("NOTIFY_SOCKET")
	if sock == "" {
		return errors.New("NOTIFY_SOCKET not set")
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	// "@" is the abstract namespace.
	return syscall.Sendto(fd, []byte(state), 0, &syscall.SockaddrUnix{Name: sock})
}

// Timeout is systemd's WatchdogSec for this process, 0 when systemd does
// not watch it: no WATCHDOG_USEC, or a WATCHDOG_PID of another process
// (the one this one inherited its environment from).
func Timeout() time.Duration {
	usec, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64)
	if err != nil || usec <= 0 {
		return 0
	}
	if pid := os.Getenv("WATCHDOG_PID"); pid != "" && pid != strconv.Itoa(os.Getpid()) {
		return 0
	}
	return time.Duration(usec) * time.Microsecond
}

// Watch pets systemd's watchdog for as long as probe keeps returning, when
// systemd watches this process (else probe is never called). probe passes
// where the service's requests or its engine loop pass: it takes their
// lock, or waits for a turn of the loop. It runs at once and then every
// beat, a quarter of the timeout (15 s of WatchdogSec=60s), each pet sent
// once it has returned: a probe held up for less than three beats never
// makes a pet late, one held up for the whole timeout always does, and
// systemd ends the service (SIGABRT first, on which the Go runtime prints
// every goroutine's stack to the journal) and starts it again. The beats
// fall on whole beats of the monotonic clock, the same moments in every
// service, so the CPU wakes once for them all (docs/28 §3); that clock
// stands still in suspend, as systemd's timeout does. stop ends the watch
// once the probe running, if any, returns.
func Watch(probe func()) (stop func()) {
	return watch(probe, 0)
}

// Steady is how long a service runs before WatchSteady has its restarts
// counted from naught again, as the Shell's main loop does
// (shell/loopwatch.go).
const Steady = time.Minute

// WatchSteady is Watch for a service whose unit lengthens its restarts
// (RestartSteps=): with the first pet at or past steady after the watch
// began it also sends RESTART_RESET=1, once, and systemd counts the
// service's automatic restarts from naught again. systemd counts them over
// the whole boot (systemd 259's service_start), so without it every restart
// after a few crashes in a boot waits RestartMaxDelaySec, however long the
// service ran well in between. The unit lets the message through
// (NotifyAccess=main, or WatchdogSec= making it the default;
// scripts/yocto-check.py's RESTARTS_RESET).
func WatchSteady(probe func(), steady time.Duration) (stop func()) {
	return watch(probe, steady)
}

func watch(probe func(), steady time.Duration) (stop func()) {
	beat := Timeout() / 4
	if beat <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		begun, reset := monotonic(), steady <= 0
		for {
			probe()
			select {
			case <-done:
				return
			default:
			}
			_ = Notify("WATCHDOG=1")
			now := monotonic()
			if !reset && now-begun >= steady {
				reset = true
				_ = Notify("RESTART_RESET=1")
			}
			t := time.NewTimer(untilBeat(now, beat))
			select {
			case <-done:
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// monotonic is the time on the monotonic clock, the same in every process.
func monotonic() time.Duration {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts) != nil {
		return 0
	}
	return time.Duration(ts.Nano())
}

// untilBeat is the time from now to the next whole beat.
func untilBeat(now, beat time.Duration) time.Duration {
	return beat - now%beat
}
