package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"runtime/metrics"
	"strconv"
	"sync"
	"time"
)

// Client is a JSON-RPC style client over a Unix socket; calls may be issued
// concurrently and are matched to responses by id.
type Client struct {
	conn    *Conn
	mu      sync.Mutex
	next    int
	pending map[int]chan reply
	closed  error
	done    chan struct{}
}

type reply struct {
	rpc   RPC
	files []*os.File
}

func Dial(path string) (*Client, error) {
	nc, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: New(nc), pending: map[int]chan reply{}, done: make(chan struct{})}
	go c.readLoop()
	return c, nil
}

func (c *Client) readLoop() {
	for {
		var r RPC
		if err := c.conn.Recv(&r); err != nil {
			c.mu.Lock()
			c.closed = fmt.Errorf("service connection lost: %w", err)
			for id, ch := range c.pending {
				ch <- reply{rpc: RPC{ID: id, Err: c.closed.Error()}}
				delete(c.pending, id)
			}
			c.mu.Unlock()
			// Nothing reads it any more: the socket and the files that came
			// on it go now, not at the caller's next call.
			c.conn.Close()
			close(c.done)
			return
		}
		var files []*os.File
		if r.FDs > 0 {
			files = c.conn.TakeFiles(r.FDs)
		}
		c.mu.Lock()
		ch := c.pending[r.ID]
		delete(c.pending, r.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- reply{rpc: r, files: files}
		} else {
			closeAll(files)
		}
	}
}

// Lost: the service closed the connection (it exited); a call on it would
// fail without reaching the service.
func (c *Client) Lost() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed != nil
}

// Done is closed once the connection is lost (Lost): what lives in the
// service process for this client went with it.
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Call(method string, params any, out any) error {
	files, err := c.CallFiles(method, params, out)
	closeAll(files)
	return err
}

// ErrTimeout is returned by CallTimeout when the service does not answer.
var ErrTimeout = errors.New("service did not answer in time")

// CallTimeout is Call for callers that must not hang on a stuck service
// (the Shell's key path); a late answer is dropped.
func (c *Client) CallTimeout(method string, params any, out any, d time.Duration) error {
	files, err := c.callFiles(method, params, nil, out, d)
	closeAll(files)
	return err
}

// CallFiles is Call for methods that answer with open files; the caller
// owns them.
func (c *Client) CallFiles(method string, params any, out any) ([]*os.File, error) {
	return c.callFiles(method, params, nil, out, 0)
}

// CallWith is Call handing the service open files (only services started
// with ServeFiles take them); the caller still owns and closes them.
func (c *Client) CallWith(method string, params any, send []*os.File, out any) error {
	files, err := c.callFiles(method, params, send, out, 0)
	closeAll(files)
	return err
}

// CallFilesWith hands the service files and takes the ones it answers with.
func (c *Client) CallFilesWith(method string, params any, send []*os.File, out any) ([]*os.File, error) {
	return c.callFiles(method, params, send, out, 0)
}

// CallFilesTimeout is CallFilesWith failing with ErrTimeout after d (0: no
// deadline); files of a late answer are closed.
func (c *Client) CallFilesTimeout(method string, params any, send []*os.File, out any, d time.Duration) ([]*os.File, error) {
	return c.callFiles(method, params, send, out, d)
}

func (c *Client) callFiles(method string, params any, send []*os.File, out any, timeout time.Duration) ([]*os.File, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.closed != nil {
		c.mu.Unlock()
		return nil, c.closed
	}
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.conn.SendFiles(RPC{ID: id, Method: method, Params: raw, FDs: len(send)}, send...); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	var r reply
	if timeout > 0 {
		select {
		case r = <-ch:
		case <-time.After(timeout):
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
			return nil, ErrTimeout
		}
	} else {
		r = <-ch
	}
	if !r.rpc.OK {
		closeAll(r.files)
		return nil, errors.New(r.rpc.Err)
	}
	if out != nil && len(r.rpc.Result) > 0 {
		if err := json.Unmarshal(r.rpc.Result, out); err != nil {
			closeAll(r.files)
			return nil, err
		}
	}
	return r.files, nil
}

func closeAll(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}

// Files is a handler result that carries open files to the client; they are
// closed once sent.
type Files struct {
	Result any
	Files  []*os.File
}

func (c *Client) Close() error { return c.conn.Close() }

type Handler func(method string, params json.RawMessage) (any, error)

// FileHandler is a Handler that also gets the files the request carried;
// it owns them.
type FileHandler func(method string, params json.RawMessage, files []*os.File) (any, error)

// listen takes the socket systemd passed (socket activation: the service
// starts when a client first connects), or makes it (mode 0600).
func listen(path string) (net.Listener, error) {
	if os.Getenv("LISTEN_PID") == strconv.Itoa(os.Getpid()) && os.Getenv("LISTEN_FDS") != "" && os.Getenv("LISTEN_FDS") != "0" {
		// Not for the processes this one starts.
		os.Unsetenv("LISTEN_PID")
		os.Unsetenv("LISTEN_FDS")
		os.Unsetenv("LISTEN_FDNAMES")
		f := os.NewFile(3, path)
		defer f.Close()
		return net.FileListener(f)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return ln, os.Chmod(path, 0o600)
}

// Serve listens on a Unix socket (or takes systemd's) and handles every
// request in its own goroutine so slow methods do not block the connection.
func Serve(path string, h Handler) error {
	ln, err := listen(path)
	if err != nil {
		return err
	}
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		go serveConn(New(nc), h)
	}
}

// ServeFiles is Serve for a service whose clients may hand it open files
// (the shell giving mediad a video to decode). Other services refuse them,
// so that a client cannot fill their descriptor table.
func ServeFiles(path string, h FileHandler) error {
	ln, err := listen(path)
	if err != nil {
		return err
	}
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		go serveConnFiles(New(nc), nil, h)
	}
}

// Gate decides whether the caller may make a request before the handler
// sees it: peer is who opened the connection (nil where the kernel would
// not say); an error is the request's answer.
type Gate func(peer *Peer, method string, params json.RawMessage) error

// ServeGated is Serve for a service that answers each caller by who it is
// (keystored, docs/17 §5.8): it reads the peer of each connection once, as
// it accepts it, and every request on it, GoRuntime's too, goes through
// gate first.
func ServeGated(path string, gate Gate, h Handler) error {
	ln, err := listen(path)
	if err != nil {
		return err
	}
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		peer, _ := PeerOf(nc)
		c := New(nc)
		c.RefuseFiles()
		go serveConnFiles(c, func(method string, params json.RawMessage) error { return gate(peer, method, params) },
			func(method string, params json.RawMessage, _ []*os.File) (any, error) { return h(method, params) })
	}
}

// Subscribe is the method a client of a Hub calls to receive its events.
const Subscribe = "subscribe"

// Hub is a Serve that also pushes events: a client that calls "subscribe"
// receives every Broadcast as its own line (no id).
type Hub struct {
	mu   sync.Mutex
	subs map[*Conn]bool
}

func ServeHub(path string, h Handler) (*Hub, error) {
	ln, err := listen(path)
	if err != nil {
		return nil, err
	}
	hub := &Hub{subs: map[*Conn]bool{}}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := New(nc)
			go func() {
				gone := false // under hub.mu
				serveConn(c, func(method string, params json.RawMessage) (any, error) {
					if method == Subscribe {
						hub.mu.Lock()
						defer hub.mu.Unlock()
						// Each request has its goroutine: this one may
						// come after the end of the connection.
						if gone {
							return nil, net.ErrClosed
						}
						hub.subs[c] = true
						return map[string]bool{"ok": true}, nil
					}
					return h(method, params)
				})
				// Gone with its connection, not at the next Broadcast,
				// which a quiet service may not send for hours.
				hub.mu.Lock()
				gone = true
				delete(hub.subs, c)
				hub.mu.Unlock()
			}()
		}
	}()
	return hub, nil
}

func (h *Hub) Broadcast(v any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		if c.Send(v) != nil {
			delete(h.subs, c)
		}
	}
}

// malformed: Recv read a whole line that is not a request; the connection
// can go on.
func malformed(err error) bool {
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	return errors.As(err, &syntax) || errors.As(err, &typ)
}

// GoRuntime is the method every Go service answers before its handler sees
// it (ServeGated's to the callers its gate lets through): its pid, how many
// goroutines it has and the heap its last collection kept (GoStats), for
// the soak run's samplers (phone-shell --service-goroutines, the Shell's
// TestSoak).
const GoRuntime = "go.runtime"

type GoStats struct {
	PID        int    `json:"pid"`
	Goroutines int    `json:"goroutines"`
	LiveHeap   uint64 `json:"live_heap,omitempty"` // bytes
}

func goStats() GoStats {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	st := GoStats{PID: os.Getpid(), Goroutines: runtime.NumGoroutine()}
	if s[0].Value.Kind() == metrics.KindUint64 {
		st.LiveHeap = s[0].Value.Uint64()
	}
	return st
}

// ServeConn serves one connection as Serve does, until the peer closes it
// (tests: wire/rpcfuzz).
func ServeConn(c *Conn, h Handler) { serveConn(c, h) }

func serveConn(c *Conn, h Handler) {
	c.RefuseFiles()
	serveConnFiles(c, nil, func(method string, params json.RawMessage, _ []*os.File) (any, error) { return h(method, params) })
}

// serveConnFiles answers c's requests, each in a goroutine of its own; a
// request gate refuses (nil: none) is answered by its refusal.
func serveConnFiles(c *Conn, gate func(method string, params json.RawMessage) error, h FileHandler) {
	defer c.Close()
	for {
		var req RPC
		if err := c.Recv(&req); err != nil {
			if !malformed(err) {
				return
			}
			if req.FDs > 0 {
				closeAll(c.TakeFiles(req.FDs))
			}
			if c.Send(RPC{ID: req.ID, Err: "malformed request: " + err.Error()}) != nil {
				return
			}
			continue
		}
		var in []*os.File
		if req.FDs > 0 {
			in = c.TakeFiles(req.FDs)
		}
		go func(req RPC) {
			var res any
			var err error
			if gate != nil {
				err = gate(req.Method, req.Params)
			}
			switch {
			case err != nil:
				closeAll(in)
			case req.Method == GoRuntime:
				closeAll(in)
				res = goStats()
			default:
				res, err = h(req.Method, req.Params, in)
			}
			resp := RPC{ID: req.ID}
			var files []*os.File
			if fr, ok := res.(Files); ok {
				res, files = fr.Result, fr.Files
				defer closeAll(files)
			}
			if err != nil {
				resp.Err = err.Error()
				files = nil
			} else {
				resp.OK = true
				resp.Result, _ = json.Marshal(res)
				resp.FDs = len(files)
			}
			_ = c.SendFiles(resp, files...)
		}(req)
	}
}
