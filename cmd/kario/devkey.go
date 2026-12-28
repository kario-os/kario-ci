package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kario-os/kario/devctl"
)

// The computer's key for the phone's developer account (27-usb-typec.md
// §4.2), kept as adb keeps ~/.android/adbkey: made the first time, offered
// to a phone that refuses it (the phone shows its fingerprint, printed
// here too, and asks the person holding it), then what ssh logs in with.

// devKeyTimeout bounds the wait for the phone's answer, which waits two
// minutes for the person holding it.
const devKeyTimeout = 3 * time.Minute

// defaultDevKey is the key kario device logs in with; none (the ssh
// command's own) without a configuration directory, rather than a private
// key in a directory other users share.
func defaultDevKey() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "kario", "devkey")
}

// devKeyURL is where a phone takes a key: on its address on the cable.
var devKeyURL = func(host string) string { return "http://" + host + devctl.KeyPath }

// sshLimits keep ssh from waiting for TCP to give up on a phone that is
// not there (a connection: minutes; a session whose link went: hours).
// ssh keeps the first value it gets for an option, so these come after
// the ssh command's own options, which still decide.
var sshLimits = []string{"-oConnectTimeout=10", "-oServerAliveInterval=15", "-oServerAliveCountMax=4"}

// sshArgs are the ssh command's options, sshLimits, then the key's and
// opts.
func (d device) sshArgs(opts ...string) []string {
	argv := append(append([]string{}, d.ssh[1:]...), sshLimits...)
	if d.key != "" {
		argv = append(argv, "-i"+d.key, "-oIdentitiesOnly=yes", "-oPasswordAuthentication=no", "-oKbdInteractiveAuthentication=no")
	}
	return append(argv, opts...)
}

// ensureKey makes the key, and its .pub beside it, the first time.
func (d device) ensureKey() error {
	if d.key == "" {
		return nil
	}
	if _, err := os.Stat(d.key); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.key), 0o700); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	comment := keyComment()
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return err
	}
	if err := writeKeyFile(d.key+".pub", []byte(devctl.KeyOf(pub, comment).Line()+"\n"), 0o644); err != nil {
		return err
	}
	if err := writeKeyFile(d.key, pem.EncodeToMemory(block), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(d.stderr, "made this computer's key for the phone's developer account: %s\n", d.key)
	return nil
}

// keyComment names the computer in the phone's Settings, as ssh-keygen's
// comment does: user@host.
func keyComment() string {
	name := "kario"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		name += "@" + h
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x7f && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@._-", r)) {
			return r
		}
		return '_'
	}, name)
	if len(name) > devctl.MaxKeyComment {
		name = name[:devctl.MaxKeyComment]
	}
	return name
}

func writeKeyFile(path string, raw []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".kario-key-*")
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// keyRefused: ssh failed because the phone did not take the key (OpenSSH
// and dbclient both say so).
func keyRefused(err error, stderr string) bool {
	return sshExit(err) && strings.Contains(stderr, "Permission denied (publickey")
}

// offerKey offers the computer's key to the phone, which asks the person
// holding it; it returns once they answered, nil if they allowed it.
func (d device) offerKey() error {
	if d.key == "" {
		return errors.New("the phone refused the login, and there is no key to offer it (-key)")
	}
	raw, err := os.ReadFile(d.key + ".pub")
	if err != nil {
		return err
	}
	k, err := devctl.ParseKey(string(raw))
	if err != nil {
		return fmt.Errorf("%s.pub: %v", d.key, err)
	}
	host := d.to[strings.LastIndex(d.to, "@")+1:]
	fmt.Fprintf(d.stderr, "The phone does not know this computer's key yet. On the phone, check that the fingerprint is\n  %s\nand choose Allow (developer mode on, the computer trusted for network sharing).\n", k.Fingerprint())
	client := http.Client{Timeout: devKeyTimeout, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Post(devKeyURL(host), "text/plain", strings.NewReader(k.Line()+"\n"))
	if err != nil {
		return fmt.Errorf("offering this computer's key to %s: %v (is the computer trusted for network sharing, not file transfer?)", host, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the phone did not take this computer's key: %s", strings.TrimSpace(string(body)))
	}
	fmt.Fprintln(d.stderr, "The phone allowed this computer.")
	return nil
}

// rewind makes a standard input sent once readable again for a second
// try; one that cannot seek (a pipe) went unread, as ssh reads it only
// once logged in.
func rewind(r io.Reader) {
	if s, ok := r.(io.Seeker); ok {
		_, _ = s.Seek(0, io.SeekStart)
	}
}
