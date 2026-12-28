package shell

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// svcSock is the socket a system service serves on: phone-<name> on
// <name>.sock in the run directory.
func (c *Core) svcSock(service string) string {
	return filepath.Join(c.cfg.RunDir, strings.TrimPrefix(service, "phone-")+".sock")
}

// sockPeer is the process listening on a Unix socket. On a phone a
// socket-activated service's is the service manager.
func sockPeer(path string) (int, error) {
	nc, err := net.Dial("unix", path)
	if err != nil {
		return 0, err
	}
	defer nc.Close()
	raw, err := nc.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	cerr := raw.Control(func(fd uintptr) {
		cred, err = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cerr != nil {
		return 0, cerr
	}
	if err != nil {
		return 0, err
	}
	return int(cred.Pid), nil
}

// canKillService: the run's supervisor can end the service, and it runs.
func (r *Runner) canKillService(service string) bool {
	if r.KillService == nil {
		return false
	}
	_, err := os.Stat(r.C.svcSock(service))
	return err == nil
}

// svcKill is the step svc-kill <service> [nowait]: the service ends
// abruptly, as a crash ends it (SIGKILL, from its supervisor), in the
// middle of whatever it was doing; the step goes on once the supervisor's
// next process serves its socket, with nowait at once, while the service
// is away. What the service did since the last input or audio step no
// longer counts for audio.
func (r *Runner) svcKill(arg string) error {
	service, mode, _ := strings.Cut(arg, " ")
	if mode = strings.TrimSpace(mode); mode != "" && mode != "nowait" {
		return errors.New("usage: svc-kill <service> [nowait]")
	}
	if !r.canKillService(service) {
		return fmt.Errorf("svc-kill: %s is not a service this run can end", service)
	}
	sock := r.C.svcSock(service)
	old, err := sockPeer(sock)
	if err != nil {
		return fmt.Errorf("svc-kill %s: %w", service, err)
	}
	if old <= 1 || old == os.Getpid() {
		return errors.New("svc-kill: " + service + "'s socket belongs to another process")
	}
	if err := r.KillService(service); err != nil {
		return err
	}
	r.heard = nil
	if mode == "nowait" {
		fmt.Fprintf(r.Out, "PHONE-SVC-KILLED %s (pid %d)\n", service, old)
		return nil
	}
	now := 0
	if _, ok := r.waitFor(func(string) bool {
		p, err := sockPeer(sock)
		now = p
		return err == nil && p != old
	}, 15000); !ok {
		return fmt.Errorf("%s (process %d) did not come back", service, old)
	}
	fmt.Fprintf(r.Out, "PHONE-SVC-KILLED %s (pid %d → %d)\n", service, old, now)
	return nil
}
