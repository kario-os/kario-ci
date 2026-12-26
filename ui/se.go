package ui

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// The secure element for apps (30-nfc.md §10), after GlobalPlatform's Open
// Mobile API: se.readers lists the elements the phone has (OMAPI's
// readers, "eSE1"), se.open opens a session to one, se.channel a logical
// channel in a session to an applet by AID (with the applet's answer to
// its SELECT), se.transmit sends an APDU through a channel, se.close
// closes a channel or a session with its channels. An app reaches the
// AIDs its manifest declares (se_aids, with the secure_element
// permission) and of those the ones the element's own access rules let it
// (GlobalPlatform SEAC); its sessions end when it ends.
const (
	CapSEReaders  = "se.readers"
	CapSEOpen     = "se.open"
	CapSEChannel  = "se.channel"
	CapSETransmit = "se.transmit"
	CapSEClose    = "se.close"

	// PermSE lets an app declare se_aids; granted with the installation.
	PermSE = "secure_element"

	MaxSEAIDs = 16
	// MaxSESessions are the sessions an app may have open at once.
	MaxSESessions = 4

	// SEImageApp is how the access rules name an app of the system image
	// whose build recorded no developer key: SEImageApp + its ID (any
	// other app: its developer key's SHA-256, 22-developer-api.md).
	SEImageApp = "image:"

	// The readers a manifest's se card may name (NFCCard's SEReader): the
	// embedded element and the SIM.
	SEReaderESE = "eSE1"
	SEReaderSIM = "SIM1"
)

// The refusals, as OMAPI's: no such reader (se.open), the manifest or the
// element's rules do not let the app reach the applet (SecurityException),
// no such applet in the element (NoSuchElementException), every logical
// channel in use (openLogicalChannel's null), a command an app may not
// send through a channel (MANAGE CHANNEL, SELECT by name: SecurityException)
// and a session or channel closed (IllegalStateException; also every one
// once phone-nfcd restarted).
const (
	ErrSENoReader   = "no such secure element"
	ErrSEUndeclared = "the manifest does not declare this AID (se_aids)"
	ErrSEDenied     = "the secure element's access rules do not let this app reach the applet"
	ErrSENoApplet   = "no such applet in the secure element"
	ErrSENoChannel  = "the secure element has no logical channel free"
	ErrSEForbidden  = "an app may not send MANAGE CHANNEL or SELECT by name on a channel"
	ErrSEClosed     = "the session or channel is closed"
	ErrSESessions   = "too many sessions open"
)

// SEReader is one secure element: Name as OMAPI's readers are named
// ("eSE1", "SIM1"), Present: it answers (OMAPI's isSecureElementPresent).
type SEReader struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
}

type SEOpenArgs struct {
	Reader string `json:"reader"`
}

type SESession struct {
	Session string `json:"session"`
}

// SEChannelArgs: a channel in Session to the applet AID (hex).
type SEChannelArgs struct {
	Session string `json:"session"`
	AID     string `json:"aid"`
}

// SEChannel is a logical channel and the applet's answer to its SELECT
// (hex, ending in the status word: OMAPI's getSelectResponse).
type SEChannel struct {
	Channel string `json:"channel"`
	Select  string `json:"select"`
}

// SETransmitArgs: a command (hex) for Channel's applet; the system puts
// the channel's number into its class byte.
type SETransmitArgs struct {
	Channel string `json:"channel"`
	APDU    string `json:"apdu"`
}

type SETransmitRes struct {
	APDU string `json:"apdu"`
}

// SECloseArgs closes Channel, or Session and every channel in it.
type SECloseArgs struct {
	Session string `json:"session,omitempty"`
	Channel string `json:"channel,omitempty"`
}

// CheckSE is the installer's and the store's check of a manifest's
// se_aids.
func CheckSE(aids []string, permissions []string) error {
	if len(aids) == 0 {
		return nil
	}
	declared := false
	for _, p := range permissions {
		declared = declared || p == PermSE
	}
	if !declared {
		return fmt.Errorf("se_aids need the %q permission", PermSE)
	}
	if len(aids) > MaxSEAIDs {
		return fmt.Errorf("at most %d se_aids", MaxSEAIDs)
	}
	seen := map[string]bool{}
	for _, a := range aids {
		b, err := ParseAID(a)
		if err != nil {
			return fmt.Errorf("se_aids: %w", err)
		}
		k := strings.ToUpper(hex.EncodeToString(b))
		if seen[k] {
			return fmt.Errorf("se_aids: %s twice", k)
		}
		seen[k] = true
	}
	return nil
}
