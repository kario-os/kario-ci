package shell

import (
	"image"
	"os"
	"slices"
	"sync"
	"time"
)

// Thumbnails of the photos media.add takes (the camera's, a computer's
// over USB, a backup's, an MMS's, media.save's). add checks the photo's
// header and writes its file on the loop; its thumbnail was made there
// too: a decode, reduced by the DCT, of 30 ms for 12 megapixels on the
// host and about 135 for 48 (0.3 s on the 6T), no key taken and no frame
// drawn meanwhile, half a minute for a hundred copied in or brought back
// at once. They are made off the loop instead, on a goroutine of their
// own, one at a time, the newest first, from the files: what waits is
// paths, not pictures. Until a photo's is stored its grid tile is a photo
// cell without pixels; the thumbnail loader and a computer asking for it
// (MTP's GetThumb) wait for it, which is made next, rather than decode
// the photo again. A photo deleted meanwhile leaves no thumbnail.

// addedThumb is the thumbnail of the photo at photo to store at thumb,
// side × side; fails are the library's photos that are no picture.
type addedThumb struct {
	photo, thumb string
	side         int
	fails        *photoFails
}

// make decodes the photo with decode (nil: fails.decode) and stores its
// thumbnail; whether it did.
func (j addedThumb) make(decode func(path string, w, h int) (image.Image, error)) bool {
	if decode == nil {
		decode = j.fails.decode
	}
	img, err := decode(j.photo, thumbSide, thumbSide)
	if err != nil {
		return false
	}
	thumbWrite{path: j.thumb, old: legacyThumb(j.thumb), f: thumbOf(img, j.side)}.do()
	return true
}

// addedThumbs makes the thumbnails of photos just added on a goroutine of
// its own, started when one is added and ending when none is left; wake is
// called after each stored.
type addedThumbs struct {
	mu      sync.Mutex
	queue   []addedThumb // not begun, the newest last
	making  string       // the photo whose thumbnail is being made
	dropped bool         // and it was deleted meanwhile
	running bool
	ended   chan struct{} // closed when one is made or dropped
	wake    func()
	// decode is photoFails.decode; a test's stand-in.
	decode func(path string, w, h int) (image.Image, error)
}

func (a *addedThumbs) add(j addedThumb) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queue = append(a.queue, j)
	if !a.running {
		a.running = true
		go a.run()
	}
}

// wakeWith has f called after each thumbnail stored.
func (a *addedThumbs) wakeWith(f func()) {
	a.mu.Lock()
	a.wake = f
	a.mu.Unlock()
}

// waiting: the thumbnail of the photo at photo is still to be made.
func (a *addedThumbs) waiting(photo string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.at(photo) >= -1
}

// at is where the photo's thumbnail is in the queue, -1 being made, -2
// neither.
func (a *addedThumbs) at(photo string) int {
	if i := slices.IndexFunc(a.queue, func(j addedThumb) bool { return j.photo == photo }); i >= 0 {
		return i
	}
	if photo != "" && a.making == photo {
		return -1
	}
	return -2
}

// wait returns once the thumbnail of the photo at photo is stored or will
// not be (deleted, flushed), at once when it is not to be made; one not
// begun is made next. a nil: none is.
func (a *addedThumbs) wait(photo string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for {
		i := a.at(photo)
		if i == -2 {
			return
		}
		if i >= 0 {
			j := a.queue[i]
			a.queue = append(slices.Delete(a.queue, i, i+1), j)
		}
		if a.ended == nil {
			a.ended = make(chan struct{})
		}
		ended := a.ended
		a.mu.Unlock()
		<-ended
		a.mu.Lock()
	}
}

// drop forgets the thumbnail of the photo at photo, deleted: one being
// made is removed once stored.
func (a *addedThumbs) drop(photo string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch i := a.at(photo); {
	case i >= 0:
		a.queue = slices.Delete(a.queue, i, i+1)
	case i == -1:
		a.dropped = true
	}
	a.signal()
}

func (a *addedThumbs) signal() {
	if a.ended != nil {
		close(a.ended)
		a.ended = nil
	}
}

func (a *addedThumbs) run() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for n := len(a.queue); n > 0; n = len(a.queue) {
		j := a.queue[n-1]
		a.queue = slices.Delete(a.queue, n-1, n)
		a.making, a.dropped = j.photo, false
		decode := a.decode
		a.mu.Unlock()
		made := j.make(decode)
		a.mu.Lock()
		if made && a.dropped {
			_ = os.Remove(j.thumb)
		}
		wake := a.wake
		if !made || a.dropped {
			wake = nil
		}
		a.making, a.dropped = "", false
		a.signal()
		if wake != nil {
			a.mu.Unlock()
			wake()
			a.mu.Lock()
		}
	}
	a.running = false
}

// flush forgets the thumbnails not begun, each made again from its photo
// when a grid shows it (findThumb), and waits up to d for the one being
// made; whether none is.
func (a *addedThumbs) flush(d time.Duration) bool {
	a.mu.Lock()
	a.queue = nil
	a.signal()
	a.mu.Unlock()
	for end := time.Now().Add(d); ; time.Sleep(2 * time.Millisecond) {
		a.mu.Lock()
		busy := a.running
		a.mu.Unlock()
		if !busy {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

// flushThumbs waits up to d for the thumbnails being made and written:
// the loader's and the one of a photo just added (addedThumbs.flush).
func (c *Core) flushThumbs(d time.Duration) bool {
	end := time.Now().Add(d)
	added := c.media == nil || c.media.added.flush(d)
	return c.thumbs.flush(time.Until(end)) && added
}
