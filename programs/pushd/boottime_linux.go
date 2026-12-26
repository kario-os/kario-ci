package pushd

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// sinceBoot counts the time suspended too (CLOCK_BOOTTIME), which Go's
// monotonic clock leaves out; unlike the wall clock, it is never set.
func sinceBoot() time.Duration {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts)
	return time.Duration(ts.Nano())
}

// bootTimer runs its function once its time has passed counting the time
// suspended, as the phone wakes past it (a Go timer stops while the phone
// sleeps): a timerfd on CLOCK_BOOTTIME, which never wakes the phone itself.
type bootTimer struct {
	fd   int
	file *os.File
}

func newBootTimer(d time.Duration, f func()) watchdog {
	fd, err := unix.TimerfdCreate(unix.CLOCK_BOOTTIME, unix.TFD_NONBLOCK|unix.TFD_CLOEXEC)
	if err != nil {
		return goTimer{time.AfterFunc(d, f)}
	}
	t := &bootTimer{fd: fd, file: os.NewFile(uintptr(fd), "boottime timer")}
	t.Reset(d)
	go func() {
		var n [8]byte
		for {
			if _, err := t.file.Read(n[:]); err != nil {
				return
			}
			f()
		}
	}()
	return t
}

// Reset arms the timer d from now; called before Stop only.
func (t *bootTimer) Reset(d time.Duration) {
	spec := unix.ItimerSpec{Value: unix.NsecToTimespec(max(d.Nanoseconds(), 1))}
	_ = unix.TimerfdSettime(t.fd, 0, &spec, nil)
}

func (t *bootTimer) Stop() { _ = t.file.Close() }
