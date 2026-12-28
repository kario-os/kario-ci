package nfcd

import (
	"fmt"
	"io"
	"log"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/ui"
)

// The eSE behind a real controller (30-nfc.md §6.4): NXP's JCOP on the
// SN220's die, which the controller routes readers to and nfcd reaches
// over the eSE's own SPI (hal/se's T1 through kario-bsp's p73 driver, the
// board's nfc_ese). Apps see it as eSE1, as the simulated one, and its
// access rules are its own ARA-M's, read as SIM1's and the simulated
// one's are (hal/se's UICC).
// Not run on hardware yet.
type spiReader struct {
	card *se.ESE
	u    *se.UICC
}

// withESE gives the apps eSE1 over the link t.
func (h *seApps) withESE(t *se.T1) {
	h.mu.Lock()
	defer h.mu.Unlock()
	card := se.NewESE(t)
	h.spi = &spiReader{card: card, u: se.NewUICC(ui.SEReaderESE, card)}
}

// eseFailed logs why eSE1 did not answer, which an app hears only as no
// such element or a closed channel; a refusal of the card's is not logged.
func eseFailed(err error) {
	switch err {
	case nil, se.ErrDenied, se.ErrNoApplet, se.ErrNoChannel, se.ErrForbidden, se.ErrClosed:
		return
	}
	log.Printf("eSE1: %v", err)
}

// probeESE is phone-nfcd --probe-ese, the bring-up's check of the eSE's
// link (46-qcm6490-checklist.md §11): its ATR and its issuer security
// domain's answer to a SELECT, with nfcd itself stopped (the device has
// one opener at a time).
func probeESE(t *se.T1, out io.Writer) error {
	defer t.Close()
	atr, err := t.ATR()
	if err != nil {
		return fmt.Errorf("the eSE's ATR: %w", err)
	}
	fmt.Fprintf(out, "ATR %X\n", atr)
	e := se.NewESE(t)
	ch, sel, err := e.OpenChannel(se.ISDAID)
	if err != nil {
		return fmt.Errorf("the ISD's SELECT: %w", err)
	}
	e.CloseChannel(ch)
	fmt.Fprintf(out, "ISD %X\n", sel)
	return nil
}
