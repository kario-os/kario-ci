// phone-mediad is the media service: camera capture, call media sessions,
// the QR scanner and video playback (player.go). Apps never talk to it directly; the shell brokers control
// requests and subscribes to frames only for surfaces that are on screen.
package mediad

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// demo-merchant.txt is the payment code on the synthetic camera's table, as
// a shop's code carries it: PAY|merchant|its name|amount in fen.
//
//go:embed demo-merchant.txt
var demoMerchantFile string

var demoMerchantCode = strings.TrimSpace(demoMerchantFile)

type call struct {
	ID, App, Peer string
	Mic, Cam      bool
	Started       time.Time
}

type server struct {
	started time.Time
	mu      sync.Mutex
	streams map[string]media.Source
	calls   map[string]*call
	scans   map[string]*scan
	players map[string]*player
	seq     int
	// facing is the side camera.open asked for, by cam_id.
	facing map[string]string
	// card is the code held up to the scanner's camera (scan.go).
	card     *media.Card
	stats    scanStats
	decoding sync.Mutex
	// export makes a surface's slots dmabufs for a subscriber that asks
	// (nil: the kernel makes none, noDmabuf says why).
	export   media.DmabufExporter
	noDmabuf error
}

// serve takes files only for player.* (the shell's video and audio ring)
// and picture.decode (the photo).
func (s *server) serve(method string, params json.RawMessage, files []*os.File) (any, error) {
	if strings.HasPrefix(method, "player.") {
		return s.handlePlayer(method, params, files)
	}
	if method == svc.MediaPictureDecode {
		return s.decodePicture(params, files)
	}
	for _, f := range files {
		f.Close()
	}
	return s.handle(method, params)
}

func (s *server) handle(method string, params json.RawMessage) (any, error) {
	var p struct {
		App    string `json:"app"`
		Peer   string `json:"peer"`
		Video  bool   `json:"video"`
		CallID string `json:"call_id"`
		Mic    *bool  `json:"mic"`
		Cam    *bool  `json:"cam"`
		ScanID string `json:"scan_id"`
		CamID  string `json:"cam_id"`
		Text   string `json:"text"`
		Facing string `json:"facing"`
	}
	_ = json.Unmarshal(params, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch method {
	case svc.MediaCallStart:
		s.seq++
		c := &call{ID: fmt.Sprintf("call%d", s.seq), App: p.App, Peer: p.Peer, Mic: true, Cam: p.Video, Started: time.Now()}
		s.calls[c.ID] = c
		local := camera
		if lc != nil {
			local = lc.Source("front")
		}
		s.streams[c.ID+".local"] = func(t float64, f *media.Frame) {
			s.mu.Lock()
			on := c.Cam
			s.mu.Unlock()
			if on {
				local(t, f)
			} else {
				media.Off(t, f)
			}
		}
		s.streams[c.ID+".remote"] = media.Peer
		log.Printf("call %s started app=%s peer=%s", c.ID, c.App, c.Peer)
		return map[string]string{"call_id": c.ID, "local": c.ID + ".local", "remote": c.ID + ".remote"}, nil
	case svc.MediaCallControl:
		c := s.calls[p.CallID]
		if c == nil {
			return nil, errors.New("no such call")
		}
		if p.Mic != nil {
			c.Mic = *p.Mic
		}
		if p.Cam != nil {
			c.Cam = *p.Cam
		}
		return map[string]bool{"mic": c.Mic, "cam": c.Cam}, nil
	case svc.MediaCallEnd:
		c := s.calls[p.CallID]
		if c == nil {
			return nil, errors.New("no such call")
		}
		delete(s.calls, c.ID)
		delete(s.streams, c.ID+".local")
		delete(s.streams, c.ID+".remote")
		log.Printf("call %s ended after %s", c.ID, time.Since(c.Started).Round(time.Second))
		return map[string]int{"seconds": int(time.Since(c.Started).Seconds())}, nil
	case svc.MediaCameraOpen:
		// The viewfinder of a still capture: the camera stream until
		// camera.capture or camera.close. facing (back, front) picks a
		// libcamera camera; the others have one.
		if p.Facing != "" && p.Facing != "back" && p.Facing != "front" {
			return nil, fmt.Errorf("no %q camera", p.Facing)
		}
		s.seq++
		id := fmt.Sprintf("cam%d", s.seq)
		s.streams[id] = camera
		if lc != nil {
			s.streams[id] = lc.Source(p.Facing)
		}
		if p.Facing != "" {
			if s.facing == nil {
				s.facing = map[string]string{}
			}
			s.facing[id] = p.Facing
		}
		return map[string]string{"cam_id": id, "stream": id}, nil
	case svc.MediaCameraCapture:
		if s.streams[p.CamID] == nil {
			return nil, errors.New("no such camera")
		}
		facing := s.facing[p.CamID]
		w, h := photoW, photoH
		var f *os.File
		var err error
		if l := lc; l != nil {
			s.mu.Unlock()
			f, w, h, err = still(l, facing)
			s.mu.Lock()
		} else {
			f, err = capturePNG(s.stillTime())
		}
		if err != nil {
			return nil, err
		}
		delete(s.streams, p.CamID)
		delete(s.facing, p.CamID)
		return wire.Files{Result: map[string]int{"w": w, "h": h}, Files: []*os.File{f}}, nil
	case svc.MediaInfo:
		info := map[string]any{"camera": cameraName, "scan": s.scanInfo(), "dmabuf": "yes"}
		switch {
		case s.noDmabuf != nil:
			info["dmabuf"] = "no: " + s.noDmabuf.Error()
		case s.export == nil:
			info["dmabuf"] = "no"
		}
		if cam != nil {
			info["frames"] = cam.Frames()
		}
		if lc != nil {
			lc.info(info)
		}
		return info, nil
	case svc.MediaCameraClose:
		delete(s.streams, p.CamID)
		delete(s.facing, p.CamID)
		return map[string]bool{"closed": true}, nil
	case svc.MediaScanOpen:
		sc, err := s.openScan()
		if err != nil {
			log.Printf("scan for %s refused: %v", p.App, err)
			return nil, err
		}
		return map[string]string{"scan_id": sc.id, "stream": sc.id}, nil
	case svc.MediaScanWait:
		return s.waitScan(p.ScanID)
	case svc.MediaScanClose:
		s.closeScan(p.ScanID)
		return map[string]bool{"closed": true}, nil
	case svc.MediaSimCode:
		return s.holdCode(p.Text)
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// camera is what the viewfinder, photos and the local side of video calls
// show: the back camera through libcamera (lc) when phone-camerad finds
// one, else a V4L2 camera (vivid on the emulator), else the synthetic
// scene.
var (
	camera     media.Source = media.Camera
	cameraName              = "synthetic"
	cam        *media.V4L2
)

// v4l2Devices are the V4L2 cameras tried, in order.
var v4l2Devices = "/dev/video*"

// openCamera picks the service's camera. It reports whether the helper is
// there but listed none: relist then asks it again and tries V4L2 only once
// it gives up, since a V4L2 camera opened streams until the service exits.
func openCamera(helper camerad.Config, ok bool) (again bool) {
	if !ok {
		openV4L2()
		return false
	}
	cams, err := camerad.List(helper, listWait)
	if err != nil {
		log.Printf("camera: %v", err)
	}
	if len(cams) == 0 {
		log.Printf("camera: phone-camerad found none yet, using the synthetic scene")
		return true
	}
	useLibcamera(helper, cams)
	return false
}

// openV4L2 makes the first V4L2 camera that opens the service's.
func openV4L2() bool {
	devs, _ := filepath.Glob(v4l2Devices)
	for _, d := range devs {
		c, err := media.OpenCamera(d, 640, 480)
		if err != nil {
			log.Printf("camera %s: %v", d, err)
			continue
		}
		camera, cameraName, cam = c.Source(), "v4l2:"+c.Driver, c
		log.Printf("camera: %s (%s, %s)", d, c.Driver, c.Card)
		return true
	}
	log.Printf("camera: none, using the synthetic scene")
	return false
}

// Still photos: what the camera sees now, at a photo's resolution rather than
// the preview's (libcamera's: its whole frame), as JPEG (what a camera
// pipeline produces) in a memfd the caller reads.
const photoW, photoH = 480, 360

// fixedStills (--test-stills): every photo of the synthetic scene is the
// one at stillAt seconds, for a selftest that compares the snapshots that
// show it; the viewfinder stays live.
var fixedStills bool

const stillAt = 1.0

func (s *server) stillTime() float64 {
	if fixedStills && cam == nil {
		return stillAt
	}
	return time.Since(s.started).Seconds()
}

func capturePNG(t float64) (*os.File, error) {
	fr := media.NewFrame(photoW, photoH)
	camera(t, fr)
	return jpegFile(fr)
}

// still is a photo from l's camera facing that side.
func still(l *lcCamera, facing string) (*os.File, int, int, error) {
	fr, err := l.Still(facing)
	if err != nil {
		return nil, 0, 0, err
	}
	f, err := jpegFile(fr)
	return f, fr.W, fr.H, err
}

func jpegFile(fr *media.Frame) (*os.File, error) {
	img := image.NewRGBA(image.Rect(0, 0, fr.W, fr.H))
	for i := 0; i < fr.W*fr.H; i++ {
		copy(img.Pix[4*i:4*i+3], fr.Pix[3*i:3*i+3])
		img.Pix[4*i+3] = 255
	}
	fd, err := unix.MemfdCreate("photo", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "photo")
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, 0); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s *server) source(name string) media.Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[name]
}

// framesSock is where the frames socket is made: in the runtime directory
// systemd makes for mediad's user (RuntimeDirectory=; /run/phone is
// root's), which phone-tmpfiles.conf links it to by its old name; in the
// run directory where there is none (the Shell's own mediad).
func framesSock(runDir string) string {
	if d, _, _ := strings.Cut(os.Getenv("RUNTIME_DIRECTORY"), ":"); d != "" {
		return filepath.Join(d, svc.MediadFramesSock)
	}
	return filepath.Join(runDir, svc.MediadFramesSock)
}

func (s *server) serveFrames(path string) error {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.stream(nc)
	}
}

// maxSubscribe bounds a frames socket's request line.
const maxSubscribe = 4 << 10

func (s *server) stream(nc net.Conn) {
	defer nc.Close()
	line, err := bufio.NewReader(io.LimitReader(nc, maxSubscribe)).ReadBytes('\n')
	if err != nil {
		return
	}
	var req media.SubscribeReq
	if json.Unmarshal(line, &req) != nil || req.W <= 0 || req.H <= 0 || req.W > 1920 || req.H > 1080 {
		return
	}
	start := time.Now()
	tick := time.NewTicker(time.Second / 15)
	defer tick.Stop()
	f := media.NewFrame(req.W, req.H)
	// "surface": frames go into shared memory handed over once; the
	// connection then carries only frame numbers.
	var surf *media.Surface
	if req.T == "surface" {
		uc, ok := nc.(*net.UnixConn)
		var err error
		if surf, err = s.newSurface(req); !ok || err != nil || media.ServeSurface(uc, surf) != nil {
			log.Printf("surface %s: %v", req.Stream, err)
			if surf != nil {
				surf.Close()
			}
			return
		}
		defer surf.Close()
	}
	w := bufio.NewWriterSize(nc, len(f.Pix)+16)
	for range tick.C {
		src := s.source(req.Stream)
		if src == nil {
			return
		}
		src(time.Since(start).Seconds(), f)
		f.Seq++
		if surf != nil {
			surf.Publish(f)
			if f.Seq == 1 && surf.SyncErr() != nil {
				log.Printf("surface %s: %v", req.Stream, surf.SyncErr())
			}
			if media.Notify(w, f.Seq) != nil || w.Flush() != nil {
				return
			}
			continue
		}
		if err := media.WriteFrame(w, f); err != nil || w.Flush() != nil {
			return
		}
	}
}

// newSurface is a subscription's surface: laid out for import, its slots
// dmabufs, for a subscriber that asks where the kernel makes them; else
// the RGB one, which every renderer taking surfaces reads.
func (s *server) newSurface(req media.SubscribeReq) (*media.Surface, error) {
	if req.Dmabuf && s.export != nil {
		surf, err := media.NewDmabufSurface(req.W, req.H, s.export)
		if err == nil {
			return surf, nil
		}
		log.Printf("surface %s: no dmabufs (%v): shared memory only", req.Stream, err)
	}
	return media.NewSurface(req.W, req.H)
}

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for service sockets")
	flag.BoolVar(&anyCameraCodes, "test-codes", false, "let the selftest hold QR codes up to any camera, not only the synthetic one or vivid")
	flag.BoolVar(&fixedStills, "test-stills", false, "photos of the synthetic camera are all the same picture (a selftest comparing snapshots)")
	helper := flag.String("camera-helper", "", "phone-camerad, the libcamera camera's helper (default: lib/phone/bin's in the install prefix; none: no libcamera)")
	socket := flag.String("camera-socket", "", "phone-camerad.socket, whose instances run the helper as root for a mediad that is not (default: mediad runs it itself)")
	flag.IntVar(&timeoutScale, "timeout-scale", 1, "multiply how long ffprobe and the still's ffmpeg may read a video, and the CPU time a playback's ffmpeg may use (a selftest's --timeout-scale)")
	flag.Parse()
	log.SetPrefix("phone-mediad: ")
	if err := os.MkdirAll(*runDir, 0o755); err != nil {
		log.Fatal(err)
	}
	decoders = decoder.Find()
	log.Printf("decoders: ffprobe and ffmpeg (probe, still, playback): %s", decoders)
	cfg, ok := cameraConfig(*helper, *socket)
	again := openCamera(cfg, ok)
	s := &server{started: time.Now(), streams: map[string]media.Source{}, calls: map[string]*call{}, scans: map[string]*scan{}, players: map[string]*player{}}
	if cam == nil && lc == nil {
		var err error
		if s.card, err = media.NewCard(demoMerchantCode); err != nil {
			log.Printf("the table's code: %v", err)
		}
	}
	if s.noDmabuf = media.ProbeDmabufs(media.Udmabuf); s.noDmabuf == nil {
		s.export = media.Udmabuf
		log.Printf("frames as dmabufs: yes (%s)", media.UdmabufPath)
	} else {
		log.Printf("frames as dmabufs: no (%v): shared memory only", s.noDmabuf)
	}
	if again {
		go s.relist(cfg)
	}
	go func() { log.Fatal(s.serveFrames(framesSock(*runDir))) }()
	log.Printf("listening in %s", *runDir)
	sdwatch.Watch(s.probe)
	log.Fatal(wire.ServeFiles(filepath.Join(*runDir, svc.MediadSock), s.serve))
}

// probe passes where the requests pass, for systemd's watchdog.
func (s *server) probe() {
	s.mu.Lock()
	s.mu.Unlock()
}
