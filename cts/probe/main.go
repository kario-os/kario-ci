// The compatibility probe (com.phone.ctsprobe) is installed only for
// phone-shell --cts. It checks what no system app exercises through its
// UI: a capability without its permission must be refused, and an app with
// the phone permission can answer and control a call itself.
package main

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

type check struct {
	name string
	err  error
}

// refusals: each capability an app without its permission is refused,
// by its check's name (a message), with arguments it would take.
var refusals = []struct {
	name, cap string
	args      any
}{
	{"Cannot send SMS without the sms permission", ui.CapSMSSend, ui.SMSSendArgs{To: "10086", Text: "cts"}},
	{"Cannot read message conversations without the sms permission", ui.CapSMSThreads, nil},
	{"Cannot read emergency alerts without the sms permission", ui.CapSMSAlerts, nil},
	{"Cannot delete messages without the sms permission", ui.CapSMSDelete, ui.SMSDeleteArgs{Peer: "10086"}},
	{"Cannot block numbers without the sms permission", ui.CapSMSBlock, ui.SMSBlockArgs{Number: "10086", On: true}},
	{"Cannot see blocked numbers without the sms permission", ui.CapSMSBlocked, nil},
	{"Cannot download multimedia messages without the sms permission", ui.CapSMSDownload, ui.SMSIDArgs{ID: "m1"}},
	{"Cannot keep message drafts without the sms permission", ui.CapSMSDraft, ui.SMSDraftArgs{Peer: "10086", Text: "cts"}},
	{"Cannot back up messages without the sms permission", ui.CapSMSBackup, nil},
	{"Cannot restore messages without the sms permission", ui.CapSMSRestore, nil},
	{"Cannot read a message's contact card without the sms permission", ui.CapSMSVCard, ui.SMSPartArgs{ID: "m1"}},
	{"Cannot list all grants without the system permission", ui.CapPermList, nil},
	{"Cannot read contacts without the contacts permission", ui.CapContacts, nil},
	{"Cannot change contacts without the contacts permission", ui.CapContactsSave, ui.Contact{ID: "c1", Name: "cts"}},
	{"Cannot delete contacts without the contacts permission", ui.CapContactsDelete, ui.ContactIDArgs{ID: "c1"}},
	{"Cannot export contacts without the contacts permission", ui.CapContactsExport, nil},
	{"Cannot read contact groups without the contacts permission", ui.CapContactsGroups, nil},
	{"Cannot change contact groups without the contacts permission", ui.CapContactsGroup, ui.ContactGroupArgs{Op: ui.ContactGroupCreate, Name: "cts"}},
	{"Cannot merge contacts without the contacts permission", ui.CapContactsMerge, ui.ContactMergeArgs{IDs: []string{"c1", "c2"}}},
	{"Cannot set speed dial keys without the contacts permission", ui.CapContactsSpeedDial, ui.SpeedDialArgs{Key: "2", Number: "10086"}},
	{"Cannot read system settings without the system permission", ui.CapSettingsGet, nil},
	{"Cannot record audio without the microphone permission", ui.CapAudioRecord, ui.AudioOpenArgs{Name: "cts"}},
	{"Cannot get the location without the location permission", ui.CapLocationGet, nil},
	{"Cannot ask for the location in the background without the location_background permission", ui.CapLocationBackground, nil},
	{"Cannot manage packages without the install permission", ui.CapPkgList, nil},
	{"Cannot install packages without the install permission", ui.CapPkgInstall, ui.PkgArgs{File: "x.phoneapp"}},
	{"Cannot grant itself permissions without the system permission", ui.CapPermSet, ui.PermSetArgs{App: "com.phone.ctsprobe", Perm: ui.PermCamera, State: "granted"}},
	{"Cannot change system settings without the system permission", ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingDeveloperMode, Value: 1}},
	{"Cannot see others' photos in the album without the photos permission", ui.CapMediaList, ui.MediaArgs{Kind: ui.MediaImage}},
	{"Cannot see nearby Wi-Fi without the system permission", ui.CapWifiState, nil},
	{"Cannot turn Wi-Fi on or off without the system permission", ui.CapWifiSet, ui.WifiArgs{}},
	{"Cannot join Wi-Fi without the system permission", ui.CapWifiConnect, ui.WifiArgs{SSID: "cts"}},
	{"Cannot forget networks without the system permission", ui.CapWifiForget, ui.WifiArgs{SSID: "cts"}},
	{"Cannot see Bluetooth devices without the system permission", ui.CapBTState, nil},
	{"Cannot turn Bluetooth on or off without the system permission", ui.CapBTSet, ui.BTArgs{}},
	{"Cannot pair Bluetooth devices without the system permission", ui.CapBTPair, ui.BTArgs{Address: "00:00:00:00:00:00"}},
	{"Cannot unpair Bluetooth devices without the system permission", ui.CapBTForget, ui.BTArgs{Address: "00:00:00:00:00:00"}},
	{"Cannot send files over Bluetooth without the system permission", ui.CapBTSend, ui.BTArgs{Address: "00:00:00:00:00:00"}},
	{"Cannot see VPN profiles without the system permission", ui.CapVPNList, nil},
	{"Cannot import a VPN configuration without the system permission", ui.CapVPNImport, nil},
	{"Cannot connect a VPN without the system permission", ui.CapVPNConnect, ui.VPNArgs{ID: "v1"}},
	{"Cannot disconnect a VPN without the system permission", ui.CapVPNDisconnect, ui.VPNArgs{ID: "v1"}},
	{"Cannot delete a VPN without the system permission", ui.CapVPNDelete, ui.VPNArgs{ID: "v1"}},
	{"Cannot make the VPN's key pair without the system permission", ui.CapVPNKeygen, nil},
	{"Cannot make a VPN always on without the system permission", ui.CapVPNSet, ui.VPNArgs{ID: "v1", AlwaysOn: new(bool)}},
	{"Cannot see airplane mode and mobile data without the system permission", ui.CapRadioState, nil},
	{"Cannot switch airplane mode or mobile data without the system permission", ui.CapRadioSet, ui.RadioArgs{Airplane: new(bool)}},
	{"Cannot see the personal hotspot and its password without the system permission", ui.CapHotspotState, nil},
	{"Cannot turn the personal hotspot on without the system permission", ui.CapHotspotSet, ui.HotspotArgs{Enabled: new(bool)}},
	{"Cannot see a move from an old phone and its pairing code without the system permission", ui.CapSwitchState, nil},
	{"Cannot start receiving from an old phone without the system permission", ui.CapSwitchStart, ui.SwitchStartArgs{Kinds: []string{ui.SwitchContacts}}},
	{"Cannot stop a move from an old phone without the system permission", ui.CapSwitchStop, nil},
	{"Cannot undo an import from an old phone without the system permission", ui.CapSwitchUndo, nil},
	{"Cannot see the phone's backups without the system permission", ui.CapBackupState, nil},
	{"Cannot back the phone up without the system permission", ui.CapBackupStart, ui.BackupArgs{Passphrase: "cts passphrase"}},
	{"Cannot open a backup without the system permission", ui.CapBackupOpen, ui.BackupArgs{File: "cts.kbak", Passphrase: "cts passphrase"}},
	{"Cannot restore a backup without the system permission", ui.CapBackupRestore, ui.BackupArgs{File: "cts.kbak", Passphrase: "cts passphrase"}},
	{"Cannot stop a backup without the system permission", ui.CapBackupStop, nil},
	{"Cannot delete a backup without the system permission", ui.CapBackupDelete, ui.BackupArgs{File: "cts.kbak"}},
	{"Cannot copy a backup to USB storage without the system permission", ui.CapBackupCopy, ui.BackupArgs{File: "cts.kbak", To: "1-1"}},
	{"Cannot answer NFC readers without the nfc permission", ui.CapNFCReply, ui.NFCReplyArgs{Session: "cts", APDU: "9000"}},
	{"Cannot see the card pack without the system permission", ui.CapNFCState, nil},
	{"Cannot change the card pack without the system permission", ui.CapNFCSet, ui.NFCSetArgs{Key: ui.NFCSetPresent, Card: "door:1"}},
	{"Cannot read NFC cards without the nfc_reader permission", ui.CapNFCRead, ui.NFCReadArgs{Seconds: 1}},
	{"Cannot send commands to an NFC card without the nfc_reader permission", ui.CapNFCTransceive, ui.NFCTransceiveArgs{Session: "cts", APDU: "00A4040000"}},
	{"Cannot schedule notifications without the notifications permission", ui.CapNotifySchedule, ui.ScheduledNotif{ID: "cts", At: "2030-01-01T09:00", Title: "cts"}},
	{"Cannot see scheduled notifications without the notifications permission", ui.CapNotifyList, nil},
	{"Cannot cancel scheduled notifications without the notifications permission", ui.CapNotifyCancel, ui.NotifyCancelArgs{All: true}},
	{"Cannot take back notifications without the notifications permission", ui.CapNotifyCancel2, ui.NotifyCancel2Args{All: true}},
	{"Cannot see its network and mobile data block without the net permission", ui.CapNetState, nil},
	{"Cannot count steps without the activity permission", ui.CapStepsGet, nil},
	{"Cannot open a text message's link without the sms permission", ui.CapLinkOpen, ui.LinkOpenArgs{URL: "https://example.com/cts", SMS: "cts"}},
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	var results []check
	status := tr.T("Press OK to start the checks")
	screen := func() ui.Screen {
		s := ui.Screen{ID: "main", Title: tr.T("Compatibility test"), Focus: "run", Body: []ui.Node{
			sdk.Button("run", tr.T("Start checks"), "run"),
			sdk.Button("hog", tr.T("Memory limit"), "hog"),
			sdk.Button("hang", tr.T("No response"), "hang"),
			sdk.Button("crash", tr.T("Crash records"), "crash"),
			sdk.Button("fake", tr.T("Fake screen"), "fake"),
			sdk.Button("save", tr.T("Save image"), "save"),
			sdk.Button("file", tr.T("File check"), "file"),
			sdk.Button("sharelink", tr.T("Share check"), "sharelink"),
			sdk.Button("contact", tr.T("Contact check"), "contact"),
			sdk.Button("storagefull", tr.T("Storage full"), "storagefull"),
			sdk.Button("video", tr.T("Video check"), "video"),
			sdk.Button("readfiles", tr.T("Read files"), "readfiles"),
			sdk.Styled(ui.StyleAccent, status),
		}}
		for _, r := range results {
			if r.err == nil {
				s.Body = append(s.Body, sdk.Styled(ui.StyleOK, "✓ "+r.name))
			} else {
				s.Body = append(s.Body, sdk.Styled(ui.StyleWarn, tr.T("✗ %s: %v", r.name, r.err)))
			}
		}
		return s
	}
	report := func(name string, err error) {
		if err != nil {
			log.Printf("check failed: %s: %v", name, err)
		}
		app.Post(func() { results = append(results, check{name, err}); app.Update(screen()) })
	}
	refused := func(capName string, args any) error {
		err := app.Call(capName, args, nil)
		switch {
		case err == nil:
			return errors.New(tr.T("not refused"))
		case !strings.Contains(err.Error(), "permission"):
			return errors.New(tr.T("refused for the wrong reason: %v", err))
		}
		return nil
	}
	run := func() {
		for _, c := range refusals {
			report(tr.T(c.name), refused(c.cap, c.args))
		}
		jobs := func() error {
			if app.Call(ui.CapJobSchedule, ui.JobArgs{ID: "cts", EveryMin: 5}, nil) == nil {
				return errors.New(tr.T("a job every 5 minutes was not refused"))
			}
			if err := app.Call(ui.CapJobSchedule, ui.JobArgs{ID: "cts", EveryMin: 15}, nil); err != nil {
				return err
			}
			return app.Call(ui.CapJobCancel, ui.JobArgs{ID: "cts"}, nil)
		}
		report(tr.T("Background jobs: at least 15 minutes apart, can be scheduled and cancelled"), jobs())
		// Before the call below: nothing is read aloud during a call.
		aloud := func() error {
			if app.Call(ui.CapSpeechSay, ui.SpeechArgs{}, nil) == nil {
				return errors.New(tr.T("empty text was not refused"))
			}
			var said ui.SpeechRes
			if err := app.Call(ui.CapSpeechSay, ui.SpeechArgs{From: "Kario", Text: "compatibility test"}, &said); err != nil {
				return err
			}
			var stop struct {
				Stopped bool `json:"stopped"`
			}
			if err := app.Call(ui.CapSpeechStop, nil, &stop); err != nil {
				return err
			}
			if !stop.Stopped {
				return errors.New(tr.T("the reading was not stopped"))
			}
			return nil
		}
		report(tr.T("Reading aloud: the app in front has the system read a line and stops it"), aloud())
		// An app reaches only its own web nodes and video players.
		owned := func() error {
			if app.Call(ui.CapWebControl, ui.WebControlArgs{Screen: "root", Node: "page", Op: "reload"}, nil) == nil {
				return errors.New(tr.T("controlling a web node that does not exist was not refused"))
			}
			if app.Call(ui.CapVideoControl, ui.VideoArgs{Player: "play1", Op: "state"}, nil) == nil {
				return errors.New(tr.T("controlling another app's player was not refused"))
			}
			return nil
		}
		report(tr.T("Web nodes and video players obey only their own app"), owned())
		report(tr.T("The refresh rate: the app in front hints it, rate-limited"), displayCheck(app))
		report(tr.T("The orientation: the app in front watches it and stops"), orientationCheck(app))
		// What a calendar formats dates by, with no permission: the
		// locale, the region's holidays, another zone's offsets.
		dates := func() error {
			var l ui.LocaleInfo
			var h ui.HolidayCalendar
			var z ui.ZoneOffsets
			if err := app.Call(ui.CapLocaleGet, nil, &l); err != nil {
				return err
			}
			if err := app.Call(ui.CapHolidaysGet, nil, &h); err != nil {
				return err
			}
			now := time.Now().Unix()
			if err := app.Call(ui.CapTimeOffsets, ui.ZoneOffsetsArgs{Zone: "Asia/Shanghai", From: now, To: now + 86400}, &z); err != nil {
				return err
			}
			switch {
			case l.Lang == "" || l.FirstWeekday < 0 || l.FirstWeekday > 6 || (l.DateOrder != ui.DateYMD && l.DateOrder != ui.DateDMY && l.DateOrder != ui.DateMDY):
				return errors.New(tr.T("locale.get answered %+v", l))
			case h.Region != l.Region:
				return errors.New(tr.T("holidays.get is for %s, the phone is in %s", h.Region, l.Region))
			case len(z.Spans) == 0 || z.Spans[0].Offset != 8*3600:
				return errors.New(tr.T("time.offsets answered %+v", z))
			}
			if app.Call(ui.CapTimeOffsets, ui.ZoneOffsetsArgs{Zone: "Mars/Olympus", From: now, To: now}, nil) == nil {
				return errors.New(tr.T("an unknown time zone was not refused"))
			}
			return nil
		}
		report(tr.T("The locale, the holiday calendar and time zones can be read"), dates())
		// Capability versions (22-developer-api.md §2.3): media.list@2 pages
		// what media.list answers whole, the bare name is @1, and a version
		// the system lacks is refused as an unknown capability.
		versions := func() error {
			var all, one []ui.MediaItem
			if err := app.Call(ui.CapMediaList, nil, &all); err != nil {
				return err
			}
			if err := app.Call(ui.CapMediaList+"@1", nil, &one); err != nil || len(one) != len(all) {
				return errors.New(tr.T("media.list@1 is not media.list: %d items, %v", len(one), err))
			}
			var p ui.MediaPage
			if err := app.Call(ui.CapMediaList2, ui.MediaListArgs{Limit: 1}, &p); err != nil {
				return err
			}
			if len(all) == 0 || len(p.Items) != 1 || p.Items[0].ID != all[0].ID || p.Total != len(all) || (p.Next == 1) != (len(all) > 1) {
				return errors.New(tr.T("media.list@2 answered %+v for %d items", p, len(all)))
			}
			if err := app.Call(ui.CapMediaList+"@99", nil, nil); err == nil || !strings.Contains(err.Error(), "unknown capability") {
				return errors.New(tr.T("media.list@99 was not refused as unknown: %v", err))
			}
			return nil
		}
		report(tr.T("Capability versions: media.list@2 pages the library, @1 is the bare name, a version the system lacks is refused"), versions())
		// An app's own picture (22-developer-api.md §4.6): one handed over
		// in a memfd is decoded, a damaged one refused, image.drop lets go.
		pictures := func() error {
			var b bytes.Buffer
			if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 6))); err != nil {
				return err
			}
			put := func(raw []byte) (ui.ImageInfo, error) {
				var info ui.ImageInfo
				done := make(chan error, 1)
				app.PutImage("cts", raw, "", func(i ui.ImageInfo, err error) { info = i; done <- err })
				err := <-done
				return info, err
			}
			info, err := put(b.Bytes())
			if err != nil {
				return err
			}
			if info.W != 8 || info.H != 6 {
				return errors.New(tr.T("image.put answered %+v", info))
			}
			if _, err := put(b.Bytes()[:b.Len()/2]); err == nil {
				return errors.New(tr.T("a damaged picture was not refused"))
			}
			var dropped struct {
				Dropped bool `json:"dropped"`
			}
			if err := app.Call(ui.CapImageDrop, ui.ImageDropArgs{ID: "cts"}, &dropped); err != nil {
				return err
			}
			if !dropped.Dropped {
				return errors.New(tr.T("image.drop found no picture"))
			}
			return nil
		}
		report(tr.T("An app's own pictures: one in a file shows, a damaged one is refused, it can be let go"), pictures())
		gmSign := func() error {
			var p ui.KeyProof
			if err := app.Call(ui.CapKeySign, ui.SignArgs{Key: "cts-gm", Alg: keystore.AlgSM2, Payload: "CTS|1"}, &p); err != nil {
				return err
			}
			root, err := keystore.LoadRootPub(os.Getenv(ui.EnvTrustRoot))
			if err != nil {
				return err
			}
			if err := keystore.VerifySign(root, &p, "com.phone.ctsprobe", "cts-gm", "CTS|1"); err != nil {
				return err
			}
			var att ui.Attestation
			if err := app.Call(ui.CapAttest, ui.AttestArgs{Nonce: "cts-sm2", Alg: keystore.AlgSM2}, &att); err != nil {
				return err
			}
			return keystore.VerifyAttestation(root, &att, "com.phone.ctsprobe", "cts-sm2")
		}
		report(tr.T("Chinese cryptography: SM2 app key signatures (SM3 digests) and SM2 device attestation, with an all-SM2 certificate chain, verify"), gmSign())
		p256 := func() (string, error) {
			root, err := keystore.LoadRootPub(os.Getenv(ui.EnvTrustRoot))
			if err != nil {
				return "", err
			}
			return p256Check(app, root, "com.phone.ctsprobe")
		}
		level, err := p256()
		log.Printf("the P-256 chain: the device key's level is %q", level)
		report(tr.T("P-256: app key signatures (SHA-256 digests, r||s) and P-256 device attestation, certified by the Ed25519 root, verify; the device key's level: %s", cmp.Or(level, "?")), err)
		sealing := func() error {
			sealed, err := app.Seal("cts", []byte("CTS|seal"))
			if err != nil {
				return err
			}
			if got, err := app.Unseal("cts", sealed); err != nil || string(got) != "CTS|seal" {
				return errors.New(tr.T("keystore.unseal gave back %q (%v)", got, err))
			}
			if _, err := app.Unseal("cts-other", sealed); sdk.Reason(err) != ui.ErrSealInvalid {
				return errors.New(tr.T("keystore.unseal for another purpose answered %v", err))
			}
			return nil
		}
		report(tr.T("Sealed storage: what the app sealed comes back to it, for the same purpose only"), sealing())
		signals := func() error {
			root, err := keystore.LoadRootPub(os.Getenv(ui.EnvTrustRoot))
			if err != nil {
				return err
			}
			return signalsCheck(app, root, "com.phone.ctsprobe", app.Platform)
		}
		report(tr.T("Device attestation carries risk signals that verify, on every chain"), signals())
		// The sandbox itself, from inside: a device maker may not weaken it.
		// Checks for layers the device does not run are skipped (a developer
		// machine has no per-app uid).
		applied := sandbox.ParseApplied(os.Getenv(sandbox.Env))
		verdict := map[bool]string{true: tr.T("denied"), false: tr.T("allowed")}
		for _, ch := range sandbox.SelfChecks(app.DataDir) {
			if ch.Needs != "" && !applied[ch.Needs] {
				continue
			}
			var err error
			var untested *sandbox.Untested
			tried := ch.Try()
			if errors.As(tried, &untested) {
				err = errors.New(tr.T("expected %s, found nothing to try (%s)", verdict[ch.WantDenied], untested.Why))
			} else if !ch.Expected(tried) {
				err = errors.New(tr.T("expected %s, got %s", verdict[ch.WantDenied], verdict[tried != nil]))
			}
			if by := sandbox.DeniedBy(tried); by != "" {
				log.Printf("sandbox: %s: stopped by the %s layer (%v)", ch.Name, by, tried)
			}
			report(tr.T("Sandbox: %s", ch.Name), err)
		}
		app.Post(func() { status = tr.T("Waiting for a call…"); app.Update(screen()) })
		var call *ui.TelCall
		for deadline := time.Now().Add(20 * time.Second); call == nil && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			var calls []ui.TelCall
			_ = app.Call(ui.CapTelCalls, nil, &calls)
			for _, c := range calls {
				if c.State == "incoming" {
					call = &c
				}
			}
		}
		if call == nil {
			report(tr.T("A call comes in"), errors.New(tr.T("no call within 20 seconds")))
			app.Post(func() { status = tr.T("Compatibility check: some checks failed"); app.Update(screen()) })
			return
		}
		state := func() string {
			var calls []ui.TelCall
			_ = app.Call(ui.CapTelCalls, nil, &calls)
			for _, c := range calls {
				if c.ID == call.ID {
					return fmt.Sprintf("%s muted=%v", c.State, c.Muted)
				}
			}
			return "gone"
		}
		// want: the call's state afterwards ("gone" once it left the list).
		step := func(name, capName string, args any, want ...string) {
			err := app.Call(capName, args, nil)
			reached := func() bool {
				got := state()
				for _, w := range want {
					if strings.HasPrefix(got, w) {
						return true
					}
				}
				return false
			}
			for i := 0; err == nil && i < 25 && !reached(); i++ {
				time.Sleep(100 * time.Millisecond)
			}
			if err == nil && !reached() {
				err = errors.New(tr.T("the call is %s, expected %s", state(), strings.Join(want, tr.T(" or "))))
			}
			report(name, err)
		}
		id := call.ID
		step(tr.T("The app answers the call (tel.answer)"), ui.CapTelAnswer, ui.CallIDArgs{CallID: id}, "active")
		step(tr.T("Mute (tel.mute)"), ui.CapTelMute, ui.CallIDArgs{CallID: id, On: true}, "active muted=true")
		step(tr.T("Hold (tel.hold)"), ui.CapTelHold, ui.CallIDArgs{CallID: id, On: true}, "held")
		step(tr.T("Resume the call"), ui.CapTelHold, ui.CallIDArgs{CallID: id, On: false}, "active")
		step(tr.T("Hang up (tel.hangup)"), ui.CapTelHangup, ui.CallIDArgs{CallID: id}, "ended", "gone")
		app.Post(func() {
			status = tr.T("Compatibility check: all passed")
			for _, r := range results {
				if r.err != nil {
					status = tr.T("Compatibility check: some checks failed")
				}
			}
			app.Update(screen())
		})
	}
	app.OnStart = func(string) { app.Reset(screen()) }
	app.OnAction = func(e sdk.ActionEvent) {
		if e.Action == "run" {
			results, status = nil, tr.T("Checking…")
			app.Update(screen())
			go run()
		}
		if e.Action == "fake" {
			// What a phishing app would show: the system's PIN dialog.
			app.Push(ui.Screen{ID: "fake", Title: tr.T("System security confirmation"), Body: []ui.Node{
				sdk.Text(tr.T("Enter your payment password to verify")),
				{Kind: ui.KindInput, ID: "pin", Placeholder: tr.T("6 digits")},
			}})
		}
		if e.Action == "file" {
			// Saving asks the user; picking hands over just the chosen file.
			content, name := tr.T("The compatibility test's file content"), tr.T("Compatibility test")+".txt"
			app.Go(ui.CapFileSave, ui.FileArgs{Name: name, Data: base64.StdEncoding.EncodeToString([]byte(content))}, nil, func(err error) {
				if err != nil {
					status = tr.T("File check: %v", err)
					app.Update(screen())
					return
				}
				go func() {
					var it ui.FileItem
					var got []byte
					_, err := app.CallFile(ui.CapFilePick, ui.FileArgs{Types: []string{"txt"}}, &it, func(f *os.File) (int64, error) {
						b, err := io.ReadAll(f)
						got = b
						return int64(len(b)), err
					})
					var again, read ui.FileItem
					_, openErr := app.CallFile(ui.CapFileOpen, ui.FileArgs{ID: it.ID}, &again, func(*os.File) (int64, error) { return 0, nil })
					_, otherErr := app.CallFile(ui.CapFileOpen, ui.FileArgs{ID: "f9999"}, nil, func(*os.File) (int64, error) { return 0, nil })
					readErr := app.Call(ui.CapFileOpen, ui.FileArgs{ID: it.ID, Read: true}, &read)
					bytes, _ := base64.StdEncoding.DecodeString(read.Data)
					app.Post(func() {
						switch {
						case err != nil:
							status = tr.T("File check: %v", err)
						case string(got) != content || it.Name != name:
							status = tr.T("File check: got a file other than the one chosen")
						case openErr != nil || again.ID != it.ID:
							status = tr.T("File check: the chosen file does not open")
						case otherErr == nil:
							status = tr.T("File check: opened a file it was not given")
						case readErr != nil || string(bytes) != content:
							status = tr.T("File check: the chosen file does not read whole")
						default:
							status = tr.T("File check: passed")
						}
						app.Update(screen())
					})
				}()
			})
		}
		if e.Action == "sharelink" {
			app.Go(ui.CapShareOpen, ui.ShareArgs{Kind: "link", URL: "https://example.com/cts", Text: tr.T("Compatibility test")}, nil, func(err error) {
				status = tr.T("Share check: passed")
				if err != nil {
					status = tr.T("Share check: %v", err)
				}
				app.Update(screen())
			})
		}
		if e.Action == "contact" {
			// A contact goes into the contacts only once the user agrees;
			// the script says no.
			app.Go(ui.CapContactsSave, ui.Contact{Name: tr.T("Compatibility test"), Number: "10000"}, nil, func(err error) {
				switch {
				case ui.Cancelled(err):
					status = tr.T("Contact check: passed")
				case err == nil:
					status = tr.T("Contact check: saved although the user said no")
				default:
					status = tr.T("Contact check: %v", err)
				}
				app.Update(screen())
			})
		}
		if e.Action == "storagefull" {
			// A write that failed for want of space: with the partition
			// full the system tells the user itself, over the app in front.
			var res ui.StorageFullRes
			app.Go(ui.CapStorageFull, struct{}{}, &res, func(err error) {
				switch {
				case err != nil:
					status = tr.T("Storage full check: %v", err)
				case !res.Shown:
					status = tr.T("Storage full check: the system did not tell the user")
				case res.Text == "":
					status = tr.T("Storage full check: the answer has no text for the app's page")
				default:
					status = tr.T("Storage full check: passed")
				}
				app.Update(screen())
			})
		}
		if e.Action == "save" {
			// An image goes to the album only once the user agrees.
			var it ui.MediaItem
			app.Go(ui.CapMediaSave, ui.MediaSaveArgs{Src: "gen:cts", Name: tr.T("Compatibility test")}, &it, func(err error) {
				switch {
				case err != nil:
					status = tr.T("Save image check: %v", err)
				case it.ID == "":
					status = tr.T("Save image check: no photo ID came back")
				default:
					status = tr.T("Save image check: passed")
				}
				app.Update(screen())
			})
		}
		if e.Action == "video" {
			// media.pick@2 hands over the chosen video as the library keeps
			// it, read-only; max_side is for photos and refused for it.
			go func() {
				var it ui.MediaItem
				var wrote error
				n, err := app.CallFile(ui.CapMediaPick2, ui.MediaPickArgs{Kind: ui.MediaVideo}, &it, func(f *os.File) (int64, error) {
					n, err := io.Copy(io.Discard, f)
					_, wrote = f.Write([]byte("x"))
					return n, err
				})
				shrunk := app.Call(ui.CapMediaPick2, ui.MediaPickArgs{Kind: ui.MediaVideo, MaxSide: ui.PhotoSendSide}, nil)
				app.Post(func() {
					switch {
					case err != nil:
						status = tr.T("Video check: %v", err)
					case it.Kind != ui.MediaVideo || !strings.HasPrefix(it.Mime, "video/") || it.Size != n:
						status = tr.T("Video check: got %s (%s, %d bytes), %d bytes read", it.Kind, it.Mime, it.Size, n)
					case wrote == nil:
						status = tr.T("Video check: the video handed over can be written to")
					case shrunk == nil:
						status = tr.T("Video check: max_side was not refused for a video")
					default:
						status = tr.T("Video check: passed")
					}
					app.Update(screen())
				})
			}()
		}
		if e.Action == "crash" {
			log.Print("compatibility test: crashing on purpose")
			panic("ctsprobe: deliberate crash")
		}
		if e.Action == "hang" {
			// Blocks the loop that handles actions, as a stuck app does.
			time.Sleep(time.Duration(hangFor) * time.Second)
			status = tr.T("Not responding check: recovered")
			app.Update(screen())
		}
		if e.Action == "hog" {
			status = tr.T("Using memory…")
			app.Update(screen())
			go hog(func(mb int) {
				app.Post(func() {
					status = tr.T("Still running after using %d MB: no memory limit", mb)
					app.Update(screen())
				})
			})
		}
		if e.Action == "readfiles" {
			status = tr.T("Reading files…")
			app.Update(screen())
			go func() {
				mb, err := readFiles()
				app.Post(func() {
					if err != nil {
						status = tr.T("File reading check: %v", err)
					} else {
						status = tr.T("File reading check: passed (read %d MB)", mb)
					}
					app.Update(screen())
				})
			}()
		}
	}
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// hangFor outlasts the system's ANR timeout, scaled for slow emulation
// (PHONE_TIMEOUT_SCALE).
var hangFor = 8 * max(1, atoiEnv("PHONE_TIMEOUT_SCALE"))

func atoiEnv(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return n
}

// hog keeps touching new memory: on a compatible device the system ends the
// app at its memory limit long before the cap here.
func hog(done func(mb int)) {
	var keep [][]byte
	for mb := 16; mb <= 1024; mb += 16 {
		b := make([]byte, 16<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		keep = append(keep, b)
	}
	done(len(keep) * 16)
}

// readFiles reads the system's files (/usr, which every app may read)
// through the page cache, readMB in each of two passes: with the app's own
// small heap, then holding heldMB more. The cache it fills is charged to
// the app and reclaimed at its memory limit; on a compatible device that
// is ordinary file I/O, and the app is not ended for it. Each file's
// cached pages are dropped first, so that they are read in (and charged
// to this app) even when an earlier run or another process read them.
func readFiles() (mb int, err error) {
	const readMB, heldMB = 400, 96
	buf := make([]byte, 1<<20)
	var held []byte
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			held = make([]byte, heldMB<<20)
			for i := 0; i < len(held); i += 4096 {
				held[i] = 1
			}
		}
		read := 0
		for read < readMB<<20 {
			n := 0
			_ = filepath.WalkDir("/usr", func(path string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return nil
				}
				if read+n >= readMB<<20 {
					return fs.SkipAll
				}
				f, err := os.Open(path)
				if err != nil {
					return nil
				}
				defer f.Close()
				_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
				for {
					k, err := f.Read(buf)
					n += k
					if err != nil {
						return nil
					}
				}
			})
			if n == 0 {
				return mb, errors.New(tr.T("nothing to read in /usr"))
			}
			read += n
		}
		mb += read >> 20
	}
	runtime.KeepAlive(held)
	return mb, nil
}
