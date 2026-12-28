package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The user image's SSH server for the developer account (phone-devssh,
// 27-usb-typec.md §4.2): dropbear for the account alone (-G dev), never
// root (-w) and never a password (-s), with no keys but the remembered
// computers' (devkeys.go), on the cable's address and bound to its link
// (phone-devssh@IFNAME.service). The Shell starts it while developer mode
// is on, the computer is trusted for network sharing and the phone is not
// locked with its PIN, and stops it otherwise, which ends its sessions: no
// SSH server listens before, and none on Wi-Fi or mobile data. An image
// without the unit (a development image, whose own dropbear listens from
// boot) keeps its own.

// devSSHUnitFile is the unit's template, devSystemctl what runs systemctl;
// tests stand in for both before a Core starts.
var (
	devSSHUnitFile = "/usr/lib/systemd/system/phone-devssh@.service"
	devSystemctl   = func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), devSSHWait)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
)

const devSSHWait = 30 * time.Second

type devSSHServer struct {
	once sync.Once
	have bool
	// want is the link the server is to serve ("" none), on the loop;
	// reqs carries the latest to the worker that runs systemctl.
	want string
	reqs chan devSSHReq
}

// devSSHReq: serve link ("" none); restart, ending its sessions.
type devSSHReq struct {
	link    string
	restart bool
}

func devSSHUnit(link string) string { return "phone-devssh@" + link + ".service" }

// devSSHServe has the server serve link, "" for none. On the loop.
func (c *Core) devSSHServe(link string) {
	s := c.devSSH()
	if s == nil || link == s.want {
		return
	}
	s.want = link
	s.send(devSSHReq{link: link})
}

// restartDevSSH ends the server's sessions, then serves the link again.
func (c *Core) restartDevSSH() {
	if s := c.devSSH(); s != nil && s.want != "" {
		s.send(devSSHReq{link: s.want, restart: true})
	}
}

// devSSH is the server where the image has it (nil elsewhere), its
// worker started the first time.
func (c *Core) devSSH() *devSSHServer {
	s := &c.dev.ssh
	s.once.Do(func() {
		if _, err := os.Stat(devSSHUnitFile); err != nil {
			return
		}
		s.have = true
		s.reqs = make(chan devSSHReq, 1)
		go c.devSSHWorker(s.reqs, devSystemctl)
	})
	if !s.have {
		return nil
	}
	return s
}

// send replaces a request the worker has not taken yet: the latest wins.
func (s *devSSHServer) send(r devSSHReq) {
	for {
		select {
		case s.reqs <- r:
			return
		default:
		}
		select {
		case <-s.reqs:
		default:
		}
	}
}

// devSSHWorker runs systemctl off the loop. It first stops what a Shell
// before it left running: a new Shell starts with no computer trusted.
func (c *Core) devSSHWorker(reqs <-chan devSSHReq, run func(args ...string) error) {
	logf := func(format string, a ...any) { c.Post(func() { c.log.Printf(format, a...) }) }
	if err := run("stop", devSSHUnit("*")); err != nil {
		logf("dev ssh: %v", err)
	}
	cur := ""
	for r := range reqs {
		if cur != "" && cur != r.link {
			if err := run("stop", devSSHUnit(cur)); err != nil {
				logf("dev ssh: %v", err)
			}
			logf("dev ssh: off (%s)", devSSHUnit(cur))
			cur = ""
		}
		if r.link == "" || cur == r.link && !r.restart {
			continue
		}
		verb, said := "start", "on"
		if cur == r.link {
			verb, said = "restart", "restarted, its sessions ended"
		}
		if err := run(verb, devSSHUnit(r.link)); err != nil {
			logf("dev ssh: %v", err)
			continue
		}
		cur = r.link
		logf("dev ssh: %s for the developer account on %s (%s)", said, r.link, devSSHUnit(r.link))
	}
}
