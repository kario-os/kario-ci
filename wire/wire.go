// Package wire implements newline-delimited JSON framing used by phone.Ui and
// the system service control sockets.
//
// On Unix sockets a message may also carry open files (SCM_RIGHTS), e.g. the
// shared-memory ring of an audio stream. The message says how many it
// carries ("fds"); the receiver queues files in arrival order and takes that
// many when it handles the message, so read-ahead cannot mismatch them.
// The sender sends the files with the message's first bytes, so the read
// that brings them ends inside the message: a message takes only files
// that came by its end, and those it left are closed as the next is read.
package wire

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"syscall"
)

const (
	maxLine     = 4 << 20
	maxFDsInMsg = 8
)

// MaxLine is the longest message a connection reads; Recv fails with
// bufio.ErrTooLong on a longer one, and the connection is unusable after it.
const MaxLine = maxLine

type Conn struct {
	rw  io.ReadWriteCloser
	uc  *net.UnixConn
	sc  *bufio.Scanner
	n   int
	end int64 // where the last line Recv read ends in the stream
	wmu sync.Mutex

	fmu   sync.Mutex
	files []*os.File
	// at: where in the stream the read that brought each file ended;
	// read: the bytes read so far.
	at   []int64
	read int64
	keep int // most files held for messages not yet read; < 0: no limit
}

// RefuseFiles makes the connection close every file the peer sends: for
// peers that have no business passing files, which could otherwise fill
// this process's descriptor table.
func (c *Conn) RefuseFiles() { c.LimitFiles(0) }

// LimitFiles makes the connection hold at most n of the files the peer
// sent and no message has taken yet, closing the others as they come: for
// peers that pass a file now and then (an app's own picture or video to
// the shell).
func (c *Conn) LimitFiles(n int) {
	c.fmu.Lock()
	c.keep = n
	for _, f := range c.files[min(n, len(c.files)):] {
		f.Close()
	}
	c.files, c.at = c.files[:min(n, len(c.files))], c.at[:min(n, len(c.at))]
	c.fmu.Unlock()
}

// New frames rw. A Unix socket (or an *os.File holding one, like the fd an
// app inherits) can also carry files.
// File duplicates the connection's socket (to hand it to another process).
func (c *Conn) File() (*os.File, error) {
	if c.uc == nil {
		return nil, errors.New("not a Unix socket connection")
	}
	return c.uc.File()
}

func New(rw io.ReadWriteCloser) *Conn {
	c := &Conn{rw: rw, keep: -1}
	if f, ok := rw.(*os.File); ok {
		if nc, err := net.FileConn(f); err == nil {
			if uc, ok := nc.(*net.UnixConn); ok {
				f.Close()
				c.rw, c.uc = uc, uc
			} else {
				nc.Close()
			}
		}
	} else if uc, ok := rw.(*net.UnixConn); ok {
		c.uc = uc
	}
	var r io.Reader = c.rw
	if c.uc != nil {
		r = &fdReader{c: c, oob: make([]byte, syscall.CmsgSpace(4*maxFDsInMsg))}
	}
	c.sc = bufio.NewScanner(r)
	c.sc.Buffer(make([]byte, 64<<10), maxLine)
	c.sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		n, line, err := bufio.ScanLines(data, atEOF)
		c.end += int64(n)
		return n, line, err
	})
	return c
}

type fdReader struct {
	c   *Conn
	oob []byte
}

func (r *fdReader) Read(p []byte) (int, error) {
	n, oobn, flags, _, err := r.c.uc.ReadMsgUnix(p, r.oob)
	// With an error ReadMsgUnix returns recvmsg's -1, which bufio.Scanner
	// reports as ErrBadReadCount in place of the error.
	n = max(n, 0)
	r.c.fmu.Lock()
	r.c.read += int64(n)
	at := r.c.read
	r.c.fmu.Unlock()
	if oobn > 0 {
		msgs, perr := syscall.ParseSocketControlMessage(r.oob[:oobn])
		for _, m := range msgs {
			fds, ferr := syscall.ParseUnixRights(&m)
			if perr != nil || ferr != nil {
				continue
			}
			r.c.fmu.Lock()
			for _, fd := range fds {
				if r.c.keep >= 0 && len(r.c.files) >= r.c.keep {
					syscall.Close(fd)
					continue
				}
				syscall.CloseOnExec(fd)
				r.c.files = append(r.c.files, os.NewFile(uintptr(fd), "received"))
				r.c.at = append(r.c.at, at)
			}
			r.c.fmu.Unlock()
		}
	}
	if flags&syscall.MSG_CTRUNC != 0 {
		r.c.fmu.Lock()
		limited := r.c.keep >= 0
		r.c.fmu.Unlock()
		// Files over a limit are closed however many come; noting each
		// read would let an app add a line to the log with every message.
		if !limited {
			log.Printf("wire: more than %d files in one read, some were dropped", maxFDsInMsg)
		}
	}
	return n, err
}

// Send is safe for concurrent use.
func (c *Conn) Send(v any) error { return c.SendFiles(v) }

// SendFiles sends v with files attached; the caller still owns (and should
// close) its copies.
func (c *Conn) SendFiles(v any, files ...*os.File) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if len(files) == 0 {
		_, err = c.rw.Write(b)
		return err
	}
	if c.uc == nil {
		return errors.New("wire: this connection cannot carry files")
	}
	if len(files) > maxFDsInMsg {
		return errors.New("wire: too many files in one message")
	}
	fds := make([]int, len(files))
	for i, f := range files {
		fds[i] = int(f.Fd())
	}
	n, _, err := c.uc.WriteMsgUnix(b, syscall.UnixRights(fds...), nil)
	if err == nil && n < len(b) {
		_, err = c.uc.Write(b[n:])
	}
	return err
}

// TakeFiles returns the next n files that came with the message the last
// Recv read, in order; call it from the goroutine that calls Recv.
func (c *Conn) TakeFiles(n int) []*os.File {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	n = min(n, c.came())
	out := c.files[:n:n]
	c.files, c.at = c.files[n:], c.at[n:]
	return out
}

// came counts the files queued that came by the end of the last line Recv
// read (under fmu).
func (c *Conn) came() int {
	n := 0
	for n < len(c.files) && c.at[n] <= c.end {
		n++
	}
	return n
}

// Recv must be called from a single goroutine.
func (c *Conn) Recv(v any) error {
	c.fmu.Lock()
	n := c.came()
	closeAll(c.files[:n])
	c.files, c.at = c.files[n:], c.at[n:]
	c.fmu.Unlock()
	if !c.sc.Scan() {
		if err := c.sc.Err(); err != nil {
			return err
		}
		return io.EOF
	}
	c.n = len(c.sc.Bytes())
	return json.Unmarshal(c.sc.Bytes(), v)
}

// LastLen is the length in bytes of the message the last Recv read; call
// it from the goroutine that calls Recv.
func (c *Conn) LastLen() int { return c.n }

func (c *Conn) Close() error {
	c.fmu.Lock()
	for _, f := range c.files {
		f.Close()
	}
	c.files, c.at = nil, nil
	c.fmu.Unlock()
	return c.rw.Close()
}

// CloseWrite ends what this side sends: the peer reads the end of the
// connection (other copies of the socket open, as one handed to another
// process, included), and what it still sends can be read. A connection
// that is not a Unix socket is closed.
func (c *Conn) CloseWrite() error {
	if c.uc == nil {
		return c.Close()
	}
	return c.uc.CloseWrite()
}

// CloseRead ends what this side reads: what the peer sent before is still
// read, then the end of the connection, and the peer can send no more. A
// connection that is not a Unix socket is closed.
func (c *Conn) CloseRead() error {
	if c.uc == nil {
		return c.Close()
	}
	return c.uc.CloseRead()
}

// RPC is a request/response envelope for service control sockets.
type RPC struct {
	ID     int             `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	OK     bool            `json:"ok,omitempty"`
	Err    string          `json:"err,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	FDs    int             `json:"fds,omitempty"`
}
