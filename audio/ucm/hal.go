package ucm

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/wire"
)

// CallHAL takes a cellular call's route to the vendor's audio HAL (the
// HAL host's phone-hal-audio, 24-sku-framework.md section 8.10.4), on a
// board whose calls need what only that HAL sets up (the call's session
// in the DSP, the vendor's calibration): the profile then has no call
// verb and keeps the card in Media's set-up, and the HAL gets the call's
// mode, output, microphone mute and volume.
type CallHAL interface {
	SetCall(c HALCall) error
}

// HALCall is the call as the HAL gets it: its output (route's IDs:
// earpiece, speaker, wired), muted, and that output's call volume (0 to
// 1), nil while the Shell has given none.
type HALCall struct {
	InCall bool     `json:"in_call"`
	Output string   `json:"output,omitempty"`
	Muted  bool     `json:"muted"`
	Volume *float64 `json:"volume,omitempty"`
}

func (c HALCall) same(o HALCall) bool {
	return c.InCall == o.InCall && c.Output == o.Output && c.Muted == o.Muted &&
		(c.Volume == nil) == (o.Volume == nil) && (c.Volume == nil || *c.Volume == *o.Volume)
}

// halVolume stands for the HAL's voice volume among CallVolumes' controls.
const halVolume = "the audio HAL's voice volume"

// HALBridge is phone-hal-audio on its socket: a connection a call, as a
// call's changes are few and the bridge may have restarted between them.
type HALBridge struct {
	Sock string
}

func (b HALBridge) SetCall(c HALCall) error {
	params, err := json.Marshal(c)
	if err != nil {
		return err
	}
	nc, err := net.DialTimeout("unix", b.Sock, 2*time.Second)
	if err != nil {
		return fmt.Errorf("phone-hal-audio: %w", err)
	}
	conn := wire.New(nc)
	defer conn.Close()
	// The module answers each step at once; a stuck one holds audiod's
	// call routing no longer than this.
	_ = nc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := conn.Send(wire.RPC{ID: 1, Method: "call", Params: params}); err != nil {
		return fmt.Errorf("phone-hal-audio: %w", err)
	}
	var resp wire.RPC
	if err := conn.Recv(&resp); err != nil {
		return fmt.Errorf("phone-hal-audio: %w", err)
	}
	if !resp.OK {
		return fmt.Errorf("phone-hal-audio: %s", resp.Err)
	}
	return nil
}

// Watch holds a connection to the bridge, which sends nothing on it, and
// calls back each time one is made: after the first, the bridge has
// restarted and has nothing of what it was told. Without one it dials
// again every retry, until stop is closed.
func (b HALBridge) Watch(back func(), retry time.Duration, stop <-chan struct{}) {
	for {
		if nc, err := net.DialTimeout("unix", b.Sock, 2*time.Second); err == nil {
			done := make(chan struct{})
			go func() {
				select {
				case <-stop:
					nc.Close()
				case <-done:
				}
			}()
			back()
			_, _ = io.Copy(io.Discard, nc)
			close(done)
			nc.Close()
		}
		select {
		case <-stop:
			return
		case <-time.After(retry):
		}
	}
}

// HALBack is the bridge there again (HALBridge.Watch): the call as it is
// now goes to it, which takes over what the module holds of it.
func (r *Router) HALBack() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.halSent = nil
	if !r.known {
		return nil
	}
	return r.halCall()
}

// halOutput is the output of a call through the HAL; mu held.
func (r *Router) halOutput() string {
	switch {
	case r.speaker:
		return route.Speaker
	case r.jack.Call:
		return route.Wired
	}
	return route.Earpiece
}

// halCall gives the HAL the cellular call as it is now, once it changed
// or the last try failed; mu held.
func (r *Router) halCall() error {
	if r.HAL == nil {
		return nil
	}
	var c HALCall
	if r.inCall {
		c = HALCall{InCall: true, Output: r.halOutput(), Muted: r.muted()}
		if v, ok := r.callVol[c.Output]; ok {
			c.Volume = &v
		}
	}
	if r.halSent != nil && r.halSent.same(c) {
		return nil
	}
	if err := r.HAL.SetCall(c); err != nil {
		r.halSent = nil
		return fmt.Errorf("audio HAL: %w", err)
	}
	r.halSent = &c
	return nil
}
