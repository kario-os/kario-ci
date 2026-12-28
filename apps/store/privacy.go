package main

import (
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

func permName(p string) string {
	switch p {
	case ui.PermCamera:
		return tr.T("Camera")
	case ui.PermMicrophone:
		return tr.T("Microphone")
	case ui.PermContacts:
		return tr.T("Contacts")
	case ui.PermPhotos:
		return tr.T("Photos")
	case ui.PermLocation:
		return tr.T("Location")
	case ui.PermNFCReader:
		return tr.T("Reading NFC cards")
	case ui.PermNet:
		return tr.T("Network")
	case ui.PermKeepalive:
		return tr.T("Its own connection in the background")
	case ui.PermNotify:
		return tr.T("Notifications")
	case ui.PermVoIP:
		return tr.T("Internet calls (answered in the background)")
	case ui.PermPhone:
		return tr.T("Phone calls (confirmed before each call)")
	case ui.PermSMS:
		return tr.T("SMS (confirmed before each message)")
	case ui.PermKeystore:
		return tr.T("App keys")
	case ui.PermAttest:
		return tr.T("Device attestation")
	case ui.PermNFC:
		return tr.T("Contactless cards (NFC)")
	case ui.PermPurchase:
		return tr.T("In-app purchases")
	case ui.PermActivity:
		return tr.T("Physical activity")
	}
	return p
}

// permissionNodes list what the app asks for, a runtime permission with
// the developer's purpose (the one the system's dialog shows).
func permissionNodes(e entry) []ui.Node {
	out := []ui.Node{sdk.Section(tr.T("Permissions"))}
	for _, p := range e.Permissions {
		text := permName(p)
		if why := e.Purposes[p]; why != "" {
			text = tr.T("%s: %s", text, why)
		}
		out = append(out, ui.Node{Kind: ui.KindText, Text: text})
	}
	if len(e.Permissions) == 0 {
		out = append(out, sdk.Styled(ui.StyleDim, tr.T("None")))
	}
	return out
}

// nativeNodes say that the app brings native code, which the store reviews
// as a native app's; the system confines it as the rest of the app.
func nativeNodes(e entry) []ui.Node {
	if !e.Native {
		return nil
	}
	return []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Contains native code: reviewed as a native app, confined like the rest of it"))}
}

// privacyNodes are the app's privacy label as the store has it.
func privacyNodes(e entry) []ui.Node {
	return sdk.PrivacyNodes(e.Permissions, e.Privacy, tr.T("Declared by the developer and checked in the store's review"))
}
