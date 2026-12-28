package ui

import "strings"

// The vocabulary apps and the system share besides capabilities: one place,
// so that both sides spell a word the same.

// Lifecycle states (MsgLifecycle).
const (
	StateForeground = "foreground"
	StateBackground = "background"
)

// NotifUnusedPerms: the system's notice, in Settings' name, that grants of
// apps left unused were taken back; opening it shows Settings › App
// permissions.
const NotifUnusedPerms = "unused-perms"

// Action IDs the system gives a meaning to (22-developer-api.md §3).
const (
	ActionOpen   = "open"   // OK on an item that leads somewhere; → opens it too
	ActionCall   = "call"   // the call key
	ActionDial   = "dial"   // the call key on a number
	ActionHangup = "hangup" // the end key
	// ActionHide: the system puts the app in the background, its page kept
	// (a call screen while the call goes on), and shows what was in front
	// before it; Back on a page with it does the same. The app is not sent
	// the action.
	ActionHide = "hide"
	// ActionLeave: Back on a page with it, once nothing on the page goes
	// back first (its web page's history), is this action, sent to the
	// app, instead of leaving the page: the app leaves it or shows what
	// Back leads to in its place (a browser closing a page opened from
	// another shows that one). The end key still goes to standby.
	ActionLeave = "leave"
)

// KeyLongOK is an action's key (Action.Key) for OK held: a long OK on the
// focus runs the focused node's or the page's action with it, and a short
// OK does what OK does (22-developer-api.md §3).
const KeyLongOK = "long-ok"

// Media kinds (media.list, media.pick) and media IDs ("media:p4").
const (
	MediaAudio  = "audio"
	MediaImage  = "image"
	MediaVideo  = "video"
	MediaPrefix = "media:"
)

// ContactPhotoPrefix + a contact's Photo is an image src the system draws
// from the contacts store (the contacts permission); on an item with an
// Icon it takes the icon's place.
const ContactPhotoPrefix = "contact:"

// ImagePrefix + an ID the app put (image.put) is an image src showing that
// picture, on the app's own pages only.
const ImagePrefix = "image:"

// Playback states of audio streams and video players.
const (
	PlayPlaying = "playing"
	PlayPaused  = "paused"
	PlayEnded   = "ended"
	PlayFailed  = "failed"
	PlayStopped = "stopped"
	// The player of an app's own video would play but waits for bytes.
	PlayBuffering = "buffering"
)

// Ops of audio.control and video.control.
const (
	OpPause  = "pause"
	OpResume = "resume"
	OpStop   = "stop"
	OpSeek   = "seek"
	OpState  = "state"
	OpClose  = "close"
	// video.control: the byte ranges of the app's own video that have
	// arrived (VideoArgs.Ranges).
	OpRanges = "ranges"
	// Music only: the track to play after this one (Next, "" for none),
	// and the output options (ReplayGain, DSD).
	OpQueue   = "queue"
	OpOptions = "options"
)

// ErrCancelled ends the error of a request the user declined (a system
// dialog, a picker); Cancelled tells it from a failure.
const ErrCancelled = "cancelled"

// ErrNoHandler: no app handles the intent's action.
const ErrNoHandler = "no app handles this"

// Intents the system's apps handle (intent.invoke): the Contacts app saves
// a number as a new contact (payload: a Contact, its number at least;
// result {"id"}), Messages opens the conversation with a number to write
// in (payload: a Contact).
const (
	IntentContactSave    = "contact.save"
	IntentMessageCompose = "message.compose"
)

// ErrNeedPassphrase: wifi.connect to a protected network the phone does not
// know yet, or whose saved passphrase the network turned down, without its
// passphrase.
const ErrNeedPassphrase = "the network needs its passphrase"

// ErrNeedCredentials: wifi.connect to an enterprise (802.1X) network the
// phone does not know yet, without the user's name, password and domain.
const ErrNeedCredentials = "the network needs a user name, password and domain"

// A Wi-Fi network's metered choice (WifiNet.MeteredChoice, wifi.set's
// metered): automatic, or the user's; and why automatic detection takes a
// network as metered (WifiNet.MeteredHint): its DHCP server says so, or
// its addresses are a phone's hotspot's (package metered).
const (
	MeteredAuto        = "auto"
	MeteredYes         = "metered"
	MeteredNo          = "unmetered"
	MeteredHintDHCP    = "dhcp"
	MeteredHintHotspot = "hotspot"
)

// ErrVPNNeedsKey: vpn.import of a file without a PrivateKey while the
// phone has no key pair of its own waiting (vpn.keygen).
const ErrVPNNeedsKey = "the configuration has no PrivateKey and the phone has no key pair waiting"

// ErrNeedsUser: a background update (PkgArgs.Auto) the system will not
// install by itself (new permissions, the app in use); the user updates.
const ErrNeedsUser = "the update needs the user"

// ErrBusy: the app has too many requests the system has not answered yet,
// or a system dialog of its own is still open (22-developer-api.md §8.1);
// it may ask again once they are answered.
const ErrBusy = "too many requests in flight"

// ErrCapNotServed ends the answer to a capability the system lists but no
// part of it serves, a fault of the system's: `unknown capability "…":
// not served by this system`, which an app takes as it takes a capability
// the system lacks (22-developer-api.md §2.1).
const ErrCapNotServed = "not served by this system"

// ErrTooBig: the result would make a message longer than an app reads
// (4 MB, 22-developer-api.md §8.1); a paged version of the capability, or
// narrower arguments, ask for less.
const ErrTooBig = "the answer is over 4 MB"

// ErrUnencodable: the result held a value JSON cannot carry (a number
// that is NaN or infinite), a fault of the system's; asking again may
// answer once the value is a number again.
const ErrUnencodable = "the answer could not be encoded"

func Cancelled(err error) bool { return err != nil && strings.HasSuffix(err.Error(), ErrCancelled) }

// The sound modes, Android's ringer modes: calls and notifications ring,
// only vibrate, or do neither; alarms sound in all three. A hardware sound
// switch's positions are these (a OnePlus alert slider: top silent, middle
// vibrate, bottom ring), and while the phone has one its position is the
// mode (settings.get's "sound").
const (
	SoundRing    = "ring"
	SoundVibrate = "vibrate"
	SoundSilent  = "silent"
)

// settings.set keys (system apps; 22-developer-api.md §4.5).
const (
	SettingAutoLock       = "auto_lock"
	SettingScreenOff      = "screen_off"
	SettingRingVolume     = "ring_volume"
	SettingMediaVolume    = "media_volume"
	SettingNotifyVolume   = "notify_volume"
	SettingSilent         = "silent"
	SettingIMEFuzzy       = "ime_fuzzy"
	SettingDeveloperMode  = "developer_mode"
	SettingDeviceUnlocked = "device_unlocked"
	SettingCrashSend      = "crash_send"
	// SettingSpeechVolume is the speech service's voice (the screen reader,
	// a reading aloud), never below MinSpeechVolume: a reader turned down to
	// nothing could not be heard finding its way back.
	SettingSpeechVolume = "speech_volume"
	MinSpeechVolume     = 0.2
	// The problem reports (NotifReports): the value is the report's ID.
	SettingReportSave   = "report_save"
	SettingReportShare  = "report_share"
	SettingReportDelete = "report_delete"
	SettingTheme        = "theme"
	// SettingLargeText is Settings › Large text, the index in
	// LargeTextZooms: 0 off, 1 large, 2 larger.
	SettingLargeText = "large_text"
	// The status bar: the battery's percentage beside its icon (on unless
	// turned off) and the network's speed right now (off unless turned on).
	SettingBatteryPercent = "battery_percent"
	SettingNetSpeed       = "net_speed"
	// SettingBrightness is the backlight in percent, from MinBrightness (the
	// screen never looks off) to 100.
	SettingBrightness = "brightness"
	MinBrightness     = 10
	// SettingAutoBrightness: the backlight follows the light sensor; the
	// brightness set is then its level in an ordinary room.
	SettingAutoBrightness = "auto_brightness"
	// SettingMotion is Settings › Animations: 0 standard, 1 reduced (no
	// transitions), 2 off (nothing moves), 3 springy (standard, the focus,
	// pages and menus on springs: 26-design-system.md §8).
	SettingMotion         = "motion"
	MotionReduced         = "reduced"
	MotionOff             = "off"
	MotionSpringy         = "springy"
	SettingWallpaperClear = "wallpaper_clear"
	SettingSimPinLock     = "sim_pin_lock"
	SettingSimPinChange   = "sim_pin_change"
	// SettingSoftKeypadT9: on a phone that types on its touchscreen, text
	// fields get the on-screen 9-key pad instead of the full keyboard
	// (1); settings.get has it only on such a phone.
	SettingSoftKeypadT9 = "soft_keypad_t9"
	// SettingLidAnswer and SettingLidHangup: on a flip, opening the lid
	// answers a ringing call, closing it ends the call (unless it is on
	// the speaker, a headset or Bluetooth); 1 on, 0 off, both on unless
	// the user turns them off. settings.get has them only on a phone with
	// a lid.
	SettingLidAnswer = "lid_answer"
	SettingLidHangup = "lid_hangup"
	// Language, region and time zone take the 1-based index in the lists
	// settings.get gives (languages, regions, zones), 0 for automatic;
	// auto_time 1 follows network time, 0 lets the user set it with time:
	// the wall-clock date and time in the zone in force, as seconds since
	// 1970-01-01 00:00 of that wall clock.
	SettingLanguage = "language"
	SettingRegion   = "region"
	SettingTimeZone = "time_zone"
	SettingAutoTime = "auto_time"
	SettingTime     = "time"
	SettingClock24  = "clock_24h"
	// Emergency alerts by level, 1 shown, 0 not (32-messaging.md): the
	// highest level (AlertPresidential) has no key, it is always shown.
	SettingAlertExtreme = "alert_extreme"
	SettingAlertSevere  = "alert_severe"
	SettingAlertAmber   = "alert_amber"
	SettingAlertTest    = "alert_test"
	// SettingSMSApp is Settings › Apps › Default apps › SMS: the text is
	// the app ID (one with the sms permission), "" the system's Messages;
	// settings.get's "roles" lists the choices.
	SettingSMSApp = "sms_app"
	// SettingRingtone and SettingNotifySound are Settings › Sound and
	// vibration's ringtone and notification sound: the text is a music
	// library track's media ID ("music:..."), "" the system's tone;
	// settings.get's "sound" has them under the same names.
	SettingRingtone    = "ringtone"
	SettingNotifySound = "notify_sound"
	// The SOS (the power key pressed five times, 31-lock-and-biometrics.md
	// §14): sos 1 on (the default), 0 off; sos_alarm 1 the countdown's
	// alarm (the default), 0 a silent countdown; sos_emergency_first 1
	// calls the emergency number before the contacts; sos_number the
	// emergency number it calls, 0 the region's (settings.get's "sos"
	// lists the choices); sos_contact sets emergency contact number value
	// (1-3) to the text, a phone number, "" removing it; sos_name and
	// sos_medical set the owner's name and the medical notes the lock
	// screen's emergency information shows to the text, "" clearing it
	// (settings.get's "sos" has their length limits). In minor mode each
	// takes the parental PIN.
	SettingSOS        = "sos"
	SettingSOSAlarm   = "sos_alarm"
	SettingSOSFirst   = "sos_emergency_first"
	SettingSOSNumber  = "sos_number"
	SettingSOSContact = "sos_contact"
	SettingSOSName    = "sos_name"
	SettingSOSMedical = "sos_medical"
)

// Settings › USB (27-usb-typec.md §3.3): what a trusted computer gets,
// settings.set usb_mode 1 file transfer (MTP), 0 network sharing (the
// default); settings.get's "usb" says which in "mode".
const (
	SettingUSBMode = "usb_mode"
	USBModeMTP     = "mtp"
	USBModeNetwork = "network"
)

// Settings › Developer options (28-battery.md §4.1), set only while
// developer mode is on, and switched off with it: stay_awake keeps the
// screen on while external power is in; usb_awake keeps the phone from
// sleeping while a trusted computer is on the cable; no_deep_standby keeps
// the screen-off phone in light standby (28-battery.md §13.3), to compare
// measurements. settings.get's "developer" says which are on and which
// hold now.
const (
	SettingStayAwake     = "stay_awake"
	SettingUSBAwake      = "usb_awake"
	SettingNoDeepStandby = "no_deep_standby"
)

// SettingAppStandbyExempt is an app's "Not held back in standby"
// (28-battery.md §13.3; text is the app's ID): 1 keeps light standby's
// rules for it in deep standby (its own connection's heartbeats, its
// jobs' deadlines, its background location where allowed all the time),
// 0 (the default) lets deep standby hold them back. settings.get's
// "settings" lists the exempt apps in "standby_exempt".
const SettingAppStandbyExempt = "app_standby_exempt"

// SettingOEMUnlock is Settings › Developer options' "Allow OEM unlocking"
// (43-phone-partitions.md §8.2): 1 asks for the lock-screen PIN and the
// system's confirmation, then allows it; 0 no longer allows it. Only where
// settings.get's "developer" has "oem_unlock" (an frp partition).
const SettingOEMUnlock = "oem_unlock"

// SettingDevKeysRevoke is Settings › Developer options' "Revoke computers"
// (27-usb-typec.md §4.2): any value forgets every computer allowed to log
// in to the developer account and ends their sessions. settings.get's
// "developer" lists them in "computers" (name, fingerprint).
const SettingDevKeysRevoke = "dev_keys_revoke"

// Settings › Battery › Battery saver (28-battery.md §11): battery_saver 1
// turns it on, 0 off; battery_saver_at is the battery level it turns on
// by itself at, one of settings.get's "saver" "at_choices", 0 never.
// settings.get's "saver" says whether it is on, in force (not on external
// power) and why.
const (
	SettingBatterySaver   = "battery_saver"
	SettingBatterySaverAt = "battery_saver_at"
)

// SettingStorageCount: Settings › Storage › What takes the space asks the
// Shell to count the data partition by kind; the reply's "storage" "use"
// has the count, at most a minute old.
const SettingStorageCount = "storage_count"

// SettingStorageClean: Settings › Storage › Clean up caches has the Shell
// delete the caches (what apps and the system make again when needed),
// count the partition again and reply with "storage" "cleaned", the
// bytes it freed.
const SettingStorageClean = "storage_clean"

// settings.set keys of Settings › Security (31-lock-and-biometrics.md).
// The PIN is never in them: lock_pin (1 set or change, 0 remove),
// pay_pin (1 change the payment PIN) and fingerprint_auth /
// fingerprint_enroll raise the system's own screens and the reply waits
// for them. fingerprint_rename takes the finger's ID as the value and the
// name as the text; fingerprint_delete the ID.
const (
	SettingLockPIN           = "lock_pin"
	SettingPayPIN            = "pay_pin"
	SettingLockGrace         = "lock_grace"
	SettingLockShowContent   = "lock_show_content"
	SettingFingerprintAuth   = "fingerprint_auth"
	SettingFingerprintEnroll = "fingerprint_enroll"
	SettingFingerprintRename = "fingerprint_rename"
	SettingFingerprintDelete = "fingerprint_delete"
	SettingFingerprintUnlock = "fingerprint_unlock"
	SettingFingerprintPay    = "fingerprint_pay"
)

// settings.set keys of Settings › Screen time and Minor mode
// (19-core-apps.md): screen_limit takes the app ID as the text and the
// minutes a day as the value (0: no limit); downtime 1 on, 0 off;
// downtime_start and downtime_end the minutes after midnight;
// downtime_now 1 starts downtime now, until its end, 0 ends it;
// downtime_app and minor_app the app ID as the text, 1 allowed, 0 not;
// minor_contact the number as the text, 1 allowed, 0 not. minor_mode (1
// on, 0 off) and parent_pin (change it) raise the system's parental PIN
// screen, which every change asks for while minor mode is on; the PIN is
// never in them. parent_link 1 asks the account server for a code a
// parent enters on its web page, 0 ends that or the binding;
// parent_confirm 1 lets the parent who entered it manage the phone, 0
// refuses; parent_reset 1 asks that parent to confirm a reset of a
// forgotten parental PIN, or, confirmed, raises the system's screen for
// the new one, 0 withdraws it. settings.get's "screen_time" and "minor"
// (its "remote") show them.
const (
	SettingParentLink    = "parent_link"
	SettingParentConfirm = "parent_confirm"
	SettingParentReset   = "parent_reset"
	SettingScreenLimit   = "screen_limit"
	SettingDowntime      = "downtime"
	SettingDowntimeStart = "downtime_start"
	SettingDowntimeEnd   = "downtime_end"
	SettingDowntimeNow   = "downtime_now"
	SettingDowntimeApp   = "downtime_app"
	SettingMinorMode     = "minor_mode"
	SettingMinorApp      = "minor_app"
	SettingMinorContact  = "minor_contact"
	SettingParentPIN     = "parent_pin"
)

// settings.set keys of Settings › Minor mode's purchases (19-core-apps.md
// §1.2): purchase_ask takes a purchase request's ID as the text, 1
// approves it (the parental PIN, then the purchase page and the payment;
// the answer comes once the purchase ended), 0 declines it;
// minor_month_limit is what purchases may spend in a month without
// asking a parent, in fen (0: every purchase asks), one of settings.get's
// minor "month_choices". settings.get's minor "asks" lists the requests.
const (
	SettingPurchaseAsk     = "purchase_ask"
	SettingMinorMonthLimit = "minor_month_limit"
)

// Settings › More settings › Factory reset (31-lock-and-biometrics.md §11):
// factory_reset 1 erases the phone, 2 erases it keeping the anti-theft
// lock on. The system asks for the lock-screen PIN (the parental one in
// minor mode) and a last confirmation on its own screens; the reply comes
// if the user stops there, else the phone restarts. settings.get's
// "reset" shows what the reset page needs.
const (
	SettingFactoryReset = "factory_reset"
	ResetKeepLock       = 2
)

// Settings › Privacy and security › Data encryption
// (43-phone-partitions.md §11.9): on a board that encrypts its user data,
// a data partition made before it did stays unencrypted until the owner
// asks. datacrypt_move asks, after the system's own confirmation; a later
// restart moves the data. settings.get's "datacrypt", absent where there
// is nothing to ask or show, has the state, one of DataCrypt*, and where
// a start refused, why (DataCryptTrial: a new system's trial; Other: the
// other slot's system is not known to read encrypted folders; Tune2fs:
// the file system could not get the features; Room: no room, with "need"
// and "free" in bytes). Where a restart would move the data or go on with
// it, "restart" is true and datacrypt_restart restarts the phone, after
// the confirmation the power menu's restart asks for.
const (
	SettingDataCryptMove    = "datacrypt_move"
	SettingDataCryptRestart = "datacrypt_restart"

	DataCryptAsk       = "ask"
	DataCryptRequested = "requested"
	DataCryptRefused   = "refused"
	DataCryptMoving    = "moving"
	DataCryptDone      = "done"

	DataCryptTrial   = "trial"
	DataCryptOther   = "other"
	DataCryptTune2fs = "tune2fs"
	DataCryptRoom    = "room"
)

// wallpaper.set targets.
const (
	WallpaperIdle = "idle"
	WallpaperLock = "lock"
	WallpaperBoth = "both"
)

// system.update actions. UpdateTonight installs the offer tonight (an
// update installed already: restarts into it tonight), UpdateCancelTonight
// drops that (25-system-update.md §10).
const (
	UpdateStatus        = "status"
	UpdateCheck         = "check"
	UpdateInstall       = "install"
	UpdatePause         = "pause"
	UpdateReboot        = "reboot"
	UpdateTonight       = "tonight"
	UpdateCancelTonight = "cancel_tonight"
)

// SettingAutoSystemUpdate (settings.set): 1 lets system updates download
// and install by themselves, then ask to restart (25-system-update.md §6).
const SettingAutoSystemUpdate = "auto_system_update"

// web.control ops.
const (
	WebReload    = "reload"
	WebBack      = "back"
	WebForward   = "forward"
	WebStop      = "stop"
	WebZoom      = "zoom"
	WebFind      = "find"
	WebFindNext  = "find_next"
	WebFindPrev  = "find_prev"
	WebFindEnd   = "find_end"
	WebClearData = "clear_data"
	// WebSites: the system lists the sites that keep data for this app
	// (cookies, storage, cache) and deletes the one the user picks; the
	// app sees neither the list nor the data.
	WebSites = "sites"
	// WebFullscreen: a video of the page shown alone (the one the focus is
	// on, else the one playing), or no longer; the system says when the
	// page has none.
	WebFullscreen = "fullscreen"
	// WebScroll scrolls the page to Text (ScrollUp, ScrollDown: a screen
	// at a time, as the arrows page; ScrollTop, ScrollBottom: its ends).
	// The focus ring the arrows move goes off what it was on, so the
	// arrows go on from the screen shown.
	WebScroll = "scroll"
)

// Where web.control's WebScroll scrolls the page (its Text).
const (
	ScrollUp     = "up"
	ScrollDown   = "down"
	ScrollTop    = "top"
	ScrollBottom = "bottom"
)

// The system's calendar app takes a calendar file (.ics) of Files the
// system granted it with the deep link LinkCalendarImport + the file's ID:
// it adds the events it does not have yet, marked with the file, and
// LinkCalendarUndo + the ID takes exactly those out again (with
// LinkCalendarAccount + an account's ID: the events that came from the
// account). LinkCalendarSync: the account's calendar sync has changes for
// the app, or wants all its events (calendar.pull).
const (
	LinkCalendarImport  = "calendar.import:"
	LinkCalendarUndo    = "calendar.undo:"
	LinkCalendarSync    = "calendar.sync:"
	LinkCalendarAccount = "account:"
)

// Settings takes the deep link LinkSettingsPage + "wifi" (+ ":" and a
// network's name: joining it), "zone" or "accounts" from the setup wizard:
// the Wi-Fi, time zone or accounts page as its only page, whose Back
// leaves Settings; leaving puts its root back. A deep link without it
// focuses the row where it lives.
const LinkSettingsPage = "page:"

// LinkSettingsRoot puts Settings back at its root, the first row focused:
// the system sends it in minor mode as Settings leaves the front with a
// parent's PIN entered there, so that whoever opens Settings next (the
// child the phone went back to) does not find the parent's page.
const LinkSettingsRoot = "root"

// LinkPrefix starts the deep link an app is opened with for a link it
// declared (manifest "links", 22-developer-api.md §1.1) once the user
// chose it: LinkPrefix followed by a Link's JSON.
const LinkPrefix = "link:"

// Link is a link the user opened with the app. From is where it came
// from, as the system saw it: a web page's origin ("https://shop.example"),
// the app's ID for a page without one or for a link it asked to open
// (link.open), LinkFromTag, or LinkFromSMS and a number; FromName says it
// to the user.
type Link struct {
	URL      string `json:"url"`
	From     string `json:"from"`
	FromName string `json:"from_name"`
}

// LinkFromTag is a Link's From for a link on an NFC tag held to the phone
// (30-nfc.md §8.4): anyone may have written it, and nobody vouches for it.
const LinkFromTag = "nfc:tag"

// LinkFromSMS starts a Link's From for a link in a text message the user
// opened (link.open), the sender's number following as the message has
// it: anyone can send one, and nobody vouches for it either.
const LinkFromSMS = "sms:"

// Events the system sends apps (MsgEvent; 22-developer-api.md §5).
const (
	EventOpen = "open"
	// EventTimeZone: the time zone changed (value: its IANA name); the SDKs
	// put it in force (TZ) before the app hears of it.
	EventTimeZone = "time.zone"
	// EventClock: the system clock moved away from the machine's (value:
	// how far ahead it is in milliseconds, negative behind; "0" again
	// with the machine's). Only a selftest moves it (timeshift,
	// clock-at); the SDKs' clocks (sdk.Now, JavaScript's Date) follow it
	// before the app hears of it, EnvClockOffset at the start.
	EventClock    = "time.clock"
	EventPush     = "push"
	EventAudio    = "audio"
	EventMedia    = "media"
	EventSettings = "settings"
	EventAlarm    = "alarm.fire"
	EventJob      = "job"
	// EventJobStop: a job of the app's that runs must stop (a JobStop):
	// the unmetered network or the charger it asked for went away. The
	// system ends the job's wake a few seconds later and runs it again
	// once the network or the charger is back.
	EventJobStop = "job.stop"
	// EventKeepalive is about the app's own connection (net.keepalive),
	// thawed for it: KeepaliveBeat, send the heartbeat now; KeepaliveData,
	// data arrived on it; KeepaliveClosed, the server closed it (or it
	// broke) and the system let its copy go; KeepaliveLost, a restarted
	// system could not take its copy over: the connection may still work,
	// but nothing wakes the app for it any more until it calls
	// net.keepalive again. The message's text says why (KeepaliveLostFull,
	// ...).
	EventKeepalive  = "keepalive"
	EventSMS        = "sms"
	EventContacts   = "contacts" // the contacts changed: read them again
	EventWeb        = "web"
	EventVideo      = "video"       // a player of the app's own video buffers, plays again, needs a byte, ended, failed (VideoState)
	EventTelCall    = "tel.call"    // the dialer: a cellular call changed
	EventTelOpen    = "tel.open"    // the dialer: show this call
	EventTelLog     = "tel.log"     // the dialer: telephonyd answers (again): read the call log again
	EventUSSD       = "tel.ussd"    // the dialer: the network sent USSD (ui.USSDReply)
	EventCallResume = "call.resume" // back to a call from the system menu
	// EventTelEnding: the dialer: the system asked telephonyd to hang a
	// call up (the end key, the power key or the lid away from the call
	// screen, the notification centre, an SOS call nobody answered), a
	// CallIDArgs with On; telephonyd refused that hang-up, the same
	// without On. Until the call's end the dialer counts it as one hung
	// up on its own call screen. At the dialer's start, every call still
	// being hung up, before any word on it.
	EventTelEnding = "tel.ending"
	// EventCallEnded: a call of the app's (media.call.start) ended without
	// the app ending it: the media service that carried it went away
	// (value: the call's ID; text: why, for the user). The app closes its
	// call screen; media.call.end for it would fail.
	EventCallEnded = "call.ended"
	// EventCallHint: the dialer: how the call is hung up and whether touch
	// works on this phone now, a line each, for the call screen ("" none).
	EventCallHint = "call.hint"
	// EventCallRoute: the dialer: where the call's sound is (RouteEarpiece,
	// RouteSpeaker), at its start in a call and as it changes, the system
	// having moved it too (the SOS under a flip's shut lid).
	EventCallRoute = "call.route"
	// EventAudioRoute: an app with a call of its own (media.call.start):
	// where its call's sound is now (RouteEarpiece, RouteSpeaker,
	// RouteHeadset, RouteBluetooth), each time it moves but at the app's
	// own audio.route, whose answer says so: the system took the route
	// back or gave the call back with the sound elsewhere, the dialer
	// moved it, a headset came or went. A call starts on the earpiece as
	// far as its app knows. RouteSpeaker is the speakerphone: a phone
	// without an earpiece plays RouteEarpiece on its speaker.
	EventAudioRoute = "audio.route"
	// The keystore was cleared (device unlocked or locked again): the app's
	// push key is new, its server must get it before sealing again.
	EventPushKeyChanged = "push.key_changed"
	// EventFocus: a system dialog or menu came over the app's screen, or the
	// screen went off (FocusLost), and the keys are the app's again
	// (FocusGained); Android's onWindowFocusChanged. A game pauses on lost.
	EventFocus = "focus"
	// EventLocation is a fix of the app's location.watch (a Location).
	// EventLocationOff: the user turned location off in Settings; the
	// watch stays, silent, until it is turned on again.
	EventLocation    = "location"
	EventLocationOff = "location.off"
	// EventLocationStopped: the user stopped the app's location in the
	// background (the system's notification of it); its watch stays,
	// silent, and its requests out of the foreground are refused, until
	// it is in the foreground again.
	EventLocationStopped = "location.stopped"
	// EventNotifyFired: one of the app's scheduled notifications was shown
	// (a NotifyFired); sent to an app that runs, never waking or starting
	// one for it.
	EventNotifyFired = "notify.fired"
	// EventNetState: the block on the app's mobile data changed, the phone
	// moved to another network, or the app starts or thaws without one or
	// after a move (a NetState); sent to an app with the net permission
	// that runs and is not frozen.
	EventNetState = "net.state"
	// EventStopping: the low-memory killer is about to end the app in the
	// background; the end of the connection follows at once, and the
	// process is killed if it is still there a second later. The SDKs
	// hand the app the event, then ask for its state again (Go's OnSave,
	// TypeScript's "save") and send it once what it stored is on disk.
	EventStopping = "stopping"
	// EventView: the nodes of the app's top page that show changed (a
	// ViewState); only for a page with Screen.View.
	EventView = "view"
	// EventKeypad: the keys the phone types with outside a text field
	// changed (value: EnvKeypad's new value, "" for none): a keyboard was
	// plugged in or paired, or the last one went. The Go SDK's Keypad
	// follows it before the app hears of it.
	EventKeypad = "keypad"
)

// Where a call's sound is besides RouteEarpiece and RouteSpeaker
// (EventAudioRoute): a wired headset or headphones (the jack, USB audio),
// a Bluetooth one. audio.route does not take them: a call goes there as
// the device connects.
const (
	RouteHeadset   = "headset"
	RouteBluetooth = "bluetooth"
)

// The values of EventKeepalive.
const (
	KeepaliveBeat   = "beat"
	KeepaliveData   = "data"
	KeepaliveClosed = "closed"
	KeepaliveLost   = "lost"
)

// Why a KeepaliveLost came (the event's text): KeepaliveLostFull, the
// system's fd store, which keeps sockets over a crash of the Shell, had
// no room for its copy (other apps used theirs more recently);
// KeepaliveLostDropped, its copy did not come along (it had hung up, or
// the store refused it); KeepaliveLostUnsaved, its copy came without the
// schedule the system keeps for it.
const (
	KeepaliveLostFull    = "full"
	KeepaliveLostDropped = "dropped"
	KeepaliveLostUnsaved = "unsaved"
)

// The network the phone is on (NetState.Network).
const (
	NetWifi   = "wifi"
	NetMobile = "mobile"
	NetNone   = "none"
)

// Why an app's mobile data is blocked (NetState.Blocked,
// TrafficApp.Blocked): App permissions keeps it to Wi-Fi, its own limit
// for the billing cycle is used up, or it is not on the screen while its
// background data is off (its own switch, or Data Saver).
const (
	NetBlockedWifiOnly   = "wifi_only"
	NetBlockedLimit      = "app_limit"
	NetBlockedBackground = "background_data"
)

// The code of fetch's TypeError, and of a WebSocket's error event
// (22-developer-api.md §9.4): FetchErrorOffline, the app has no network it
// may use (NetState.Offline), at the call or before the response's headers
// came; FetchErrorNetworkChanged, the phone moved to another network
// (NetState.Moved) before they came; FetchErrorCertificate, TLS refused
// the server's certificate (its reason one of Cert*; platform level 2).
const (
	FetchErrorOffline        = "offline"
	FetchErrorNetworkChanged = "network_changed"
	FetchErrorCertificate    = "certificate"
)

// Why TLS refused a server's certificate (FetchErrorCertificate's reason):
// CertUntrusted, no authority the phone trusts signed it (signed by itself,
// or by an authority not in the system's CAs); CertExpired, its validity
// ended before the phone's date; CertNotYetValid, it starts after the
// phone's date (most likely the phone's clock is behind); CertName, it is
// for another name than the URL's host; CertOther, any other fault
// (revoked, a weak key or signature, a chain that breaks the rules). A
// certificate with several faults gives the one TLS found first. A later
// platform level may split CertOther: an app takes a reason it does not
// know as CertOther.
const (
	CertUntrusted   = "untrusted"
	CertExpired     = "expired"
	CertNotYetValid = "not_yet_valid"
	CertName        = "name"
	CertOther       = "other"
)

// Errors of location.get and location.watch; ErrLocationWhileInUse, of
// location.background: the location while in use comes first.
const (
	ErrLocationOff         = "location is off in Settings"
	ErrLocationBackground  = "location is for the foreground app only"
	ErrLocationSaver       = "location is for the foreground app only while battery saver is on"
	ErrLocationStandby     = "location is for the foreground app only in deep standby"
	ErrLocationTimeout     = "no location fix in time"
	ErrLocationUnavailable = "this phone has no location receiver"
	ErrLocationWhileInUse  = "the location must be allowed while in use first"
)

// Settings › Location (settings.set): location 1 on (the default), 0 off
// for every app; location_approximate 1 gives the app named by text (its
// permission key) only its approximate location, 0 the precise one;
// location_network 1 (the default) lets the network location service the
// product names place the phone by Wi-Fi and the mobile cell while the
// satellites give no fix, 0 never asks it.
const (
	SettingLocation        = "location"
	SettingLocationApprox  = "location_approximate"
	SettingLocationNetwork = "location_network"
)

// Where a Location came from: the satellites, or the network location
// service (nearby Wi-Fi and the mobile cell).
const (
	LocationSourceGNSS    = "gnss"
	LocationSourceNetwork = "network"
)

// NotifBgLocation: the system's reminder, in Settings' name, that apps used
// the location in the background; opening it shows Settings › Location.
const NotifBgLocation = "background-location"

// NotifBgLocationUse begins the ID of the system's notification, in
// Settings' name, that an app uses the location in the background now:
// its permission key follows a colon; it offers to stop that, and opening
// it shows Settings › Location.
const NotifBgLocationUse = "background-location-use"

// NotifSOSLocation: the system's notice, in Settings' name, that the SOS
// ran the location receiver while location was off, when and how long;
// opening it shows Settings › Location.
const NotifSOSLocation = "sos-location"

// NotifDataUsage: the system's notice, in Settings' name, that the mobile
// data plan's warning or allowance was reached; opening it shows Settings ›
// Data usage. NotifHotspotLimit: the same for the hotspot's daily limit,
// opening Settings › Personal hotspot.
const (
	NotifDataUsage    = "data-usage"
	NotifHotspotLimit = "hotspot-limit"
)

// NotifAppDataLimit begins the ID of the system's notice, in Settings'
// name, that an app neared or used up its own mobile data limit: the
// app's ID follows a colon; opening it shows the app's data usage page.
const NotifAppDataLimit = "app-data-limit"

// NotifDataRoaming: the system's notice, in Settings' name, that mobile
// data is down because the phone roams where a roaming switch keeps it
// off; it goes when that ends, and opening it shows Settings › Mobile
// network.
const NotifDataRoaming = "data-roaming"

// NotifStorage: the system's notice, in Settings' name, that the data
// partition runs low or is full, naming what uses the space; it goes when
// space is freed.
const NotifStorage = "storage"

// NotifDataCheck: the system's notice, in Settings' name, that the check
// of the data partition after an unclean shutdown repaired files, or
// could not repair it.
const NotifDataCheck = "data-check"

// NotifIdentity: the system's notice, in Settings' name, that the device's
// key was made anew where there had been one (a repair of the data
// partition lost it): its ID and certificates are new. Told once; opening
// it shows Settings › My device › Storage.
const NotifIdentity = "identity-remade"

// NotifReadOnly: the system's notice, in Settings' name, that the data
// partition could be mounted only read-only as the phone started, so
// nothing written is kept.
const NotifReadOnly = "read-only"

// NotifSystemUpdate: the system's notice, in Settings' name, of how the
// last system update went once the phone restarted: updated, or back on
// the system before; opening it shows Settings › System update.
const NotifSystemUpdate = "system-update"

// NotifReports: the system's notice, in Settings' name, of new problem
// reports (an app, the Shell or its renderer crashed or stopped
// answering), offering to save them to Files or share them.
const NotifReports = "problem-reports"

// NotifBatterySaver: the system's notice, in Settings' name, that the
// battery saver turned on by itself, offering to turn it off; it stays
// while the saver's switch is on, and opening it shows Settings › Battery.
const NotifBatterySaver = "battery-saver"

// NotifPurchaseAsk: the system's notice, in Settings' name, of a purchase
// in minor mode waiting for a parent (NotifPurchaseAsk + ":" + the
// request's ID); it goes once the request ends, and opening it shows
// Settings › Minor mode › Purchase requests.
const NotifPurchaseAsk = "purchase-ask"

// Why a running job is stopped (JobStop.Reason): the phone moved to a
// metered network (mobile data, a metered Wi-Fi), or to none; or (a job
// that asked for a network) to mobile data, which is blocked for the app;
// the charger of a job that asked for one was unplugged, or the battery
// has discharged on it for a minute (too weak to charge the phone).
const (
	JobStopMetered   = "metered"
	JobStopOffline   = "offline"
	JobStopBlocked   = "blocked"
	JobStopUnplugged = "unplugged"
)

// The mobile data plan (settings.set): data_limit is the monthly allowance
// in bytes (0 none), data_cycle_day the day of the month each billing
// cycle starts (1–31; a shorter month's last day stands in), data_warning a
// warning in bytes (0: a share of the allowance instead) and
// data_warning_percent that share (1–100; 0 no warning), data_limit_off 1
// turns mobile data off once the allowance is used up (0 only tells).
const (
	SettingDataLimit          = "data_limit"
	SettingDataCycleDay       = "data_cycle_day"
	SettingDataWarning        = "data_warning"
	SettingDataWarningPercent = "data_warning_percent"
	SettingDataLimitOff       = "data_limit_off"
)

// Data Saver and an app's own data settings (settings.set; for the app_
// keys text is the app's ID): data_saver 1 lets apps use mobile data only
// while they are on the screen, but those with unrestricted data;
// app_background_data 0 does so for the app alone (1, the default, lifts
// it); app_data_unrestricted 1 exempts it from Data Saver; app_data_limit
// is its mobile data a billing cycle in bytes (0 none): a notice at
// AppDataWarnPercent of it, then its mobile data is blocked until the
// cycle ends or the limit rises.
const (
	SettingDataSaver           = "data_saver"
	SettingAppBackgroundData   = "app_background_data"
	SettingAppDataUnrestricted = "app_data_unrestricted"
	SettingAppDataLimit        = "app_data_limit"
)

// AppDataWarnPercent: an app's own mobile data limit warns at this share.
const AppDataWarnPercent = 80

// Settings › Data usage's lines besides the apps (TrafficLine.ID): the
// hotspot's devices, the system with what no app's counter saw, and apps
// since uninstalled. Where the counts come from (TrafficUsage.Source): the
// per-app firewall's counters with the network interfaces', the
// interfaces' alone (a kernel without the per-app counters), or none (a
// developer machine; the selftest charges bytes).
const (
	TrafficLineHotspot = "hotspot"
	TrafficLineSystem  = "system"
	TrafficLineRemoved = "removed"
	TrafficSourceApps  = "apps"
	TrafficSourceLinks = "links"
	TrafficSourceSim   = "sim"
)

const (
	FocusLost   = "lost"
	FocusGained = "gained"
)

// The environment apps run in: the servers of the simulated cloud (the
// payment app's is phone-paysrv, which kario-os/feiqian installs), the
// device root that keys and attestation chain to, and the system's
// PlatformLevel (a system that does not say is level 1).
const (
	EnvChatServer  = "PHONE_CHAT_SERVER"
	EnvStoreServer = "PHONE_STORE_SERVER"
	EnvPayServer   = "PHONE_PAY_SERVER"
	// EnvMessagingServer: the product's messaging app's own server, only
	// where the product names one (services.env); unset, the app takes
	// EnvChatServer's.
	EnvMessagingServer = "PHONE_MESSAGING_SERVER"
	EnvTrustRoot       = "PHONE_TRUST_ROOT"
	EnvPlatform        = "PHONE_PLATFORM"
	// EnvKeypad: the keys the phone types with outside a text field,
	// KeypadT9 (a 9-key pad: its digits are the shortcuts, letters it has
	// none of) or KeypadQwerty (a keyboard); unset on a touchscreen phone,
	// whose keypad on screen comes up for a text field alone. A keyboard
	// that types plugged in or paired (USB, Bluetooth) makes it
	// KeypadQwerty on any phone. It is the keypad when the app started;
	// EventKeypad says when it changes.
	EnvKeypad = "PHONE_KEYPAD"
	// EnvTestForms: the forms of other majors an app's SDK speaks besides
	// its own (ProtoForm, a JSON array), for tests only.
	EnvTestForms = "PHONE_UI_TEST_FORMS"
	// EnvTestSeed: the seed of what an app draws at random (the snake's
	// food), TestSeed in a selftest that compares snapshots; the system
	// never sets it.
	EnvTestSeed = "PHONE_TEST_SEED"
	// EnvClockOffset: the system clock's offset when the app started
	// (EventClock's value); unset with the machine's clock.
	EnvClockOffset = "PHONE_CLOCK_OFFSET_MS"
	// EnvMerchantServer: the merchant server the image names, which a
	// mini-program declaring the server "merchant" reaches (phone.request):
	// the chat sample's server, the demo merchant, in development and the
	// selftest; services.env's on a product. Unset, there is none.
	EnvMerchantServer = "PHONE_MERCHANT_SERVER"
)

// The keypads EnvKeypad names.
const (
	KeypadT9     = "t9"
	KeypadQwerty = "qwerty"
)

// HeaderMiniProgram is the header in which the mini-program host names
// the mini-program a request to its server comes from: its identity
// ("<host ID>/<name>", as its keys and orders have it), the host ID and
// the name each percent-encoded as url.PathEscape does. The program cannot
// set it.
const HeaderMiniProgram = "Kario-Mini-Program"

// TestSeed is the EnvTestSeed of a selftest that compares snapshots.
const TestSeed = 1

// MotionLevels are Settings › Animations in order: the setting takes the index.
var MotionLevels = []string{"", MotionReduced, MotionOff, MotionSpringy}

// LargeTextZooms are Settings › Large text's steps in order (off, large,
// larger): how much bigger the pixel renderer draws the whole frame, text,
// rows and bars together (the frame's zoom).
var LargeTextZooms = []float64{1, 1.2, 1.4}

// Settings › Accessibility (19-core-apps.md §1.4). The switches take 1 on,
// 0 off: high_contrast_text (text in black or white), bold_text,
// color_inversion, screen_reader, screen_reader_on_demand (it speaks only
// when asked), sticky_keys (Shift, Fn, Ctrl and Alt need not be held),
// mono_audio, a11y_shortcut_asked (the shortcut's first-time question
// answered). color_correction, key_feedback and a11y_shortcut take the
// index in ColorCorrections, KeyFeedbacks and A11yShortcuts; magnification
// the zoom, one of MagnificationLevels; key_repeat_delay, slow_keys and
// long_press milliseconds, one of KeyRepeatDelays, SlowKeyDelays and
// LongPressDelays; key_repeat_rate repeats a second, one of KeyRepeatRates
// (0: keys do not repeat); audio_balance -1 (left only) to 1 (right only).
// power_ends_call (Android's "Power button ends call") is a switch too,
// on a board with a power key of its own.
const (
	SettingHighContrast    = "high_contrast_text"
	SettingBoldText        = "bold_text"
	SettingColorInversion  = "color_inversion"
	SettingColorCorrection = "color_correction"
	SettingMagnification   = "magnification"
	SettingScreenReader    = "screen_reader"
	SettingReaderOnDemand  = "screen_reader_on_demand"
	SettingKeyRepeatDelay  = "key_repeat_delay"
	SettingKeyRepeatRate   = "key_repeat_rate"
	SettingStickyKeys      = "sticky_keys"
	SettingSlowKeys        = "slow_keys"
	SettingLongPress       = "long_press"
	SettingKeyFeedback     = "key_feedback"
	SettingMonoAudio       = "mono_audio"
	SettingAudioBalance    = "audio_balance"
	SettingA11yShortcut    = "a11y_shortcut"
	SettingShortcutAsked   = "a11y_shortcut_asked"
	SettingPowerEndsCall   = "power_ends_call"
)

// Colour correction for weak green, red or blue cones (Settings ›
// Accessibility › Colour correction; the frame's "daltonize").
const (
	CorrectDeuteranomaly = "deuteranomaly"
	CorrectProtanomaly   = "protanomaly"
	CorrectTritanomaly   = "tritanomaly"
)

// Key press feedback besides none: a click, a short vibration, or both.
const (
	FeedbackSound   = "sound"
	FeedbackVibrate = "vibrate"
	FeedbackBoth    = "both"
)

// What the accessibility shortcut (both volume keys at once) does besides
// zooming (""): the screen reader or colour inversion on and off, or
// nothing.
const (
	ShortcutReader = "screen-reader"
	ShortcutInvert = "color-inversion"
	ShortcutOff    = "off"
)

// The accessibility settings' choices, in the order Settings steps
// through them; the defaults are the Default* values.
var (
	ColorCorrections    = []string{"", CorrectDeuteranomaly, CorrectProtanomaly, CorrectTritanomaly}
	KeyFeedbacks        = []string{"", FeedbackSound, FeedbackVibrate, FeedbackBoth}
	A11yShortcuts       = []string{"", ShortcutReader, ShortcutInvert, ShortcutOff}
	MagnificationLevels = []int{2, 3}
	KeyRepeatDelays     = []int{250, 500, 1000, 2000}
	KeyRepeatRates      = []int{30, 15, 8, 4, 0}
	SlowKeyDelays       = []int{0, 300, 500, 1000}
	LongPressDelays     = []int{400, 600, 1000, 1500}
)

// The defaults: the kernel's key repeat (250 ms, then 30 a second) and the
// long press the renderers had before it could be set.
const (
	DefaultMagnification  = 2
	DefaultKeyRepeatDelay = 250
	DefaultKeyRepeatRate  = 30
	DefaultLongPress      = 600
)
