// Package svc names the system services, their sockets and their methods:
// the contract between the shell (the only client but for telephonyd's
// others: phone-smsd, and phone-audiod where it routes calls through a UCM
// profile; and keystored's attestation for phone-pushd, KeyAttest), the
// services and their tests. telephonyd, in C++, answers the same method
// names (telephonyd/src/service.cpp).
package svc

// Services, as the shell's broker names them; a service's socket is its
// name plus ".sock" in the run directory.
const (
	Mediad     = "mediad"
	Audiod     = "audiod"
	Keystored  = "keystored"
	Imed       = "imed"
	Pushd      = "pushd"
	Telephonyd = "telephonyd"
)

// Sock is a service's socket file in the run directory.
func Sock(service string) string { return service + ".sock" }

// Sockets and address files in the run directory.
const (
	MediadSock       = Mediad + ".sock"
	MediadFramesSock = "mediad-frames.sock" // frame streams (media.SubscribeReq)
	AudiodSock       = Audiod + ".sock"
	KeystoredSock    = Keystored + ".sock"
	ImedSock         = Imed + ".sock"
	PushdSock        = Pushd + ".sock"
	TelephonydSock   = Telephonyd + ".sock"
	ChatsrvAddr      = "chatsrv.addr"  // the chat server's listening address
	StoresrvAddr     = "storesrv.addr" // the store server's
	PaysrvAddr       = "paysrv.addr"   // the payment app's server's (phone-paysrv)
	PushgwAddr       = "pushgw.addr"   // the two push gateway instances'
	PushgwBAddr      = "pushgw-b.addr"
	// AccountRoots holds the simulated account server's root
	// (<service>.pub), by which the simulated store trusts its assertions.
	AccountRoots = "account-roots"
)

// mediad: camera, call media, the scanner, video playback.
const (
	MediaCallStart     = "call.start"
	MediaCallControl   = "call.control"
	MediaCallEnd       = "call.end"
	MediaCameraOpen    = "camera.open"
	MediaCameraCapture = "camera.capture"
	MediaCameraClose   = "camera.close"
	MediaInfo          = "info"
	MediaScanOpen      = "scan.open"
	MediaScanWait      = "scan.wait"
	MediaScanClose     = "scan.close"
	// Test hook: {text} is a QR code held up to the camera from now on,
	// "" none; only with the synthetic camera or the kernel's test driver
	// (vivid), refused with a sensor unless mediad runs with --test-codes.
	MediaSimCode       = "sim.code"
	MediaPlayerProbe   = "player.probe"
	MediaPlayerOpen    = "player.open"
	MediaPlayerControl = "player.control"
	MediaPlayerClose   = "player.close"
	// player.wait: a player of an app's own video once it changed since
	// the version the caller saw (its state, the byte it waits for).
	MediaPlayerWait = "player.wait"
	// picture.decode: the HEIC or AVIF photo handed over decoded in the
	// decoders' sandbox (PictureArgs), a PNG or JPEG file back.
	MediaPictureDecode = "picture.decode"
	// MediaErrNoDecoder: mediad's refusal of a probe or a player on a
	// device without FFmpeg; asking again changes nothing.
	MediaErrNoDecoder = "no video decoder on this device (ffmpeg)"
	// MediaErrNoCodec starts mediad's refusal of a video whose picture is
	// in a format the device does not decode (a patented one an image
	// leaves out, media/codecs), then ": " and ffprobe's name of it;
	// asking again changes nothing either.
	MediaErrNoCodec = "this device does not decode the video's format"
)

// PictureArgs: picture.decode's size, no smaller than W × H (0 × 0:
// whole), and a JPEG instead of a PNG; the answer is PictureInfo.
type PictureArgs struct {
	W    int  `json:"w,omitempty"`
	H    int  `json:"h,omitempty"`
	JPEG bool `json:"jpeg,omitempty"`
}

// PictureInfo: the picture's upright size, and the size it was decoded to.
type PictureInfo struct {
	W        int `json:"w"`
	H        int `json:"h"`
	DecodedW int `json:"decoded_w"`
	DecodedH int `json:"decoded_h"`
}

// audiod: sounds, streams, volume and routing.
const (
	AudioPlay    = "play"
	AudioOpen    = "open"
	AudioControl = "control"
	AudioState   = "state"
	AudioVolume  = "volume"
	AudioRoute   = "route"
	// AudioChannels {mono, balance}: Settings › Accessibility's mono audio
	// and left/right balance (-1 to 1) for everything played.
	AudioChannels = "channels"
	// The speech service (package audio/tts): SpeechSay {text, lang,
	// interrupt} speaks (interrupt: cut what is being said, else after
	// it), SpeechStop stops, SpeechState answers tts.State. Say and stop
	// answer tts.ErrStuck's text while the engine does not answer.
	// SpeechSim {fault: stuck | fail | "", engine: pico | ""} makes the
	// simulated engine go wrong (tts.Fault) and has the service speak
	// with Pico or the simulated engine; a selftest's, refused unless
	// audiod runs with --sim-speech (and for pico, without Pico's voices).
	SpeechSay   = "speech.say"
	SpeechStop  = "speech.stop"
	SpeechState = "speech.state"
	SpeechSim   = "speech.sim"
	// AudioOpen's directions: the caller writes, or the microphone does.
	AudioDirPlay   = "play"
	AudioDirRecord = "record"
	// The event of a stream's change.
	AudioEventStream = "stream"
	// AudioOutputs answers the outputs connected and where each sound
	// goes (audio/route's Decision, with media's volume on its output and
	// call_volume, the outputs a call's volume reaches: a cellular call's,
	// and a VoIP call's while it sounds);
	// AudioOutputPick {id} is the user's choice of the output for media
	// ("" the one connected last); AudioOutputSim {op: plug | unplug, id,
	// kind, name, mic, hw_volume} is a selftest's stand-in for a device,
	// refused unless audiod runs with --sim-outputs. AudioEventOutputs
	// tells each change ({outputs}; noisy: the output whose going paused
	// media).
	AudioOutputs      = "outputs"
	AudioOutputPick   = "output.pick"
	AudioOutputSim    = "output.sim"
	AudioEventOutputs = "outputs"
	// AudioMicTake {ms}: the next recording hears the simulated
	// microphone's first ms at once and nothing after, so its length does
	// not depend on how long it stays open (0: as usual again); a
	// selftest's, refused unless audiod runs with --sim-mic.
	AudioMicTake = "mic.take"
)

// keystored: keys, attestation, provisioning.
const (
	KeyAttest = "attest"
	// KeyForget {app} deletes every key of the app (its own, its
	// mini-programs', its push keys), or of one mini-program ("app/origin",
	// its own alone); having none is no error.
	KeyForget = "forget"
	// KeyRename {app, to} → {moved}: every key of one origin an app hosts
	// ("app/origin") moves to another origin of the same app, made over
	// for it (keystore.Store.Rename), the private keys never leaving
	// phone-keystored: a web page's from its identity of before 2026-12-18
	// to its origin's (shell/webkeymove.go). moved is the key aliases moved;
	// having none is no error.
	KeyRename = "rename"
	// KeyCSR {p256_tee?} → {device_id, device_pub, device_pub_sm2,
	// device_pub_p256, provisioned}: the device's certificate request; a
	// station that is to certify it sets p256_tee, asking for the P-256
	// key in the TA where the device's is in software
	// (keystore.Store.StationCSR).
	KeyCSR         = "csr"
	KeyInstallCert = "install_cert"
	// KeyCheckCert {cert, cert_sm2, cert_p256, root}: whether install_cert
	// would take them, nothing written (keystore.Store.CheckDeviceCerts):
	// the factory runner's question before it writes them into a phone's
	// factory/, which is root's (docs/17 §5.8).
	KeyCheckCert   = "check_cert"
	KeySetUnlocked = "set_unlocked"
	KeySign        = "sign"
	KeyPushKey     = "push_key"
	KeyPushOpen    = "push_open"
	KeyConfirm     = "confirm"
	// KeySeal {app, purpose, data} → {sealed} and KeyUnseal {app, purpose,
	// sealed} → {data}: an app's sealed storage (keystore.Seal), data in
	// base64.
	KeySeal   = "seal"
	KeyUnseal = "unseal"
	// KeyTEEStatement {nonce} → the TA's statement of the device keys
	// (keystore.TEEEvidence), null where they are in software.
	KeyTEEStatement = "tee_statement"
)

// imed: the input method.
const (
	IMEOpen   = "open"
	IMEKey    = "key"
	IMETick   = "tick"
	IMECancel = "cancel"
	IMEState  = "state"
	IMEStats  = "stats"
	// IMEEmoji {used} → {recent}: the emoji picked from the symbol table
	// (the user dictionary's), newest first, used (when not "") recorded
	// first.
	IMEEmoji = "emoji"
)

// pushd: the push connection (the shell's side).
const (
	PushRegister = "register"
	// PushUnregister {app}: the app was uninstalled. Its token is voided
	// at the gateway, from a record pushd keeps until the gateway took it,
	// and before the next register of the same app; until then the app's
	// messages are the old install's and none reaches the Shell. Asking
	// again, or for an app never registered, is no error.
	PushUnregister  = "unregister"
	PushRadioActive = "radio_active"
	PushPending     = "pending"
	PushAck         = "ack"
	PushState       = "state"
	// PushNetChanged {network, link}: the phone moved to another network
	// (network: ui.NetWifi, ui.NetMobile or ui.NetNone; link: the Wi-Fi
	// network and the phone's address on it or on mobile data).
	PushNetChanged = "net_changed"
	PushEvent      = "push"
	// PushWindowEvent: a line came on the gateway connection (a heartbeat,
	// or the gateway answering a change of interval), so the radio is up;
	// heartbeat_ms is the connection's interval, line the gateway's line
	// (PushLinePing, "hello"; none from an older pushd).
	PushWindowEvent = "window"
	PushLinePing    = "ping"
)

// telephonyd: calls, SMS, the SIM; and its events.
const (
	TelStatus       = "status"
	TelCalls        = "calls"
	TelDial         = "dial"
	TelAnswer       = "answer"
	TelHangup       = "hangup"
	TelHold         = "hold"
	TelMute         = "mute"
	TelDTMF         = "dtmf"
	TelLog          = "log"
	TelSMSSend      = "sms.send"
	TelSimUnlock    = "sim.unlock"
	TelSimPinLock   = "sim.pin_lock"
	TelSimChangePin = "sim.change_pin"
	TelUSSDInitiate = "ussd.initiate"
	TelUSSDRespond  = "ussd.respond"
	TelUSSDCancel   = "ussd.cancel"
	// TelLogImport {entries: [{number, dir, result, at, duration}]}, at most
	// 500: calls another phone kept, put into the log by their time
	// (newest first, the cap of 200 holding) and marked imported; {ids} by
	// place, "" for one left out (malformed, in the log already, or past
	// the cap). TelLogDelete {ids} deletes the imported entries among them.
	TelLogImport = "log.import"
	TelLogDelete = "log.delete"
	// {contacts: [{index, name, number}]}: the SIM's phone book.
	TelPhonebook = "phonebook.read"
	// {on}: the modem's radio (off is airplane mode), the cellular data
	// link and data roaming; telephonyd keeps them across restarts.
	TelRadioSet   = "radio.set"
	TelDataSet    = "data.set"
	TelRoamingSet = "roaming.set"
	// {on}: the screen. While it is off and no call is up the modem reports
	// only calls, messages and USSD: each message of the 6T's modem is a
	// wake-up event. Said at each change and at each connection.
	TelScreenSet = "screen.set"
	// {region, located, located_age}: the region in force (ISO 3166), the
	// last clue to which country's emergency numbers count where neither a
	// network, the last one seen nor the last fix says; the country of the
	// Shell's last fix (ISO 3166, or CN-TW for Taiwan; none: no fix in a
	// country yet) and its age in seconds. Said at each change and at each
	// connection.
	TelRegionSet = "region.set"
	// The SIM's APNs: apn.list, apn.set {op, apn, id} (ui.APNArgs), both
	// answering ui.APNState.
	TelAPNList = "apn.list"
	TelAPNSet  = "apn.set"
	// The network's call waiting service: callwaiting.get, callwaiting.set
	// {on}, both answering {on} as the network has it once it answered
	// (up to the network's two minutes).
	TelCallWaitingGet = "callwaiting.get"
	TelCallWaitingSet = "callwaiting.set"
	// Test hooks of the simulated baseband.
	TelSimRing = "sim.ring"
	TelSimLock = "sim.lock"
	TelSimSMS  = "sim.sms"
	TelSimCB   = "sim.cb" // a cell broadcast: {channel, serial, text}
	TelSimUSSD = "sim.ussd"
	// TelSimHangup {number}: the other party of that call hangs up.
	// TelSimSlow {dial_ms, answer_ms, sms_ms, setup_ms, hangup_ms}: dial is
	// answered dial_ms late (the call does not exist until then), the called
	// party answers answer_ms after it rings (default 900), a message is sent
	// sms_ms late, a call placed rings setup_ms after it (default 300), a
	// call hung up on the phone ends hangup_ms after (default 0).
	TelSimHangup = "sim.hangup"
	TelSimSlow   = "sim.slow"
	// TelSimNetwork: which country the simulated SIM and network are in
	// (MCC), and the time the network sends (NITZ); the SIM's sim_mnc, spn
	// and gid1 when given.
	TelSimNetwork = "sim.network"
	// TelSimRoam {net_mcc, net_mnc, operator}: registered roaming on that
	// network; empty codes: at home again.
	TelSimRoam = "sim.roam"
	// TelSimIMS {state}: the IMS registration it says while registered on
	// 4G (ui.IMSRegistered...; unknown until set).
	TelSimIMS = "sim.ims"
	// TelSimTray {in}: the SIM tray put in or pulled out. TelSimCoverage {on}:
	// in or out of every network's reach.
	TelSimTray     = "sim.tray"
	TelSimCoverage = "sim.coverage"
	// telephonyd's refusals of a dial or a message, which the Shell says in
	// the user's language (ui.TelWhy...); any other words of its are the
	// modem's failure. TelErrEmergencyOnly: the network takes the SIM for
	// emergency calls only (ModemManager's registration denied or
	// emergency-only). TelErrBadNumber starts the refusal of a malformed
	// number.
	TelErrNoSIM         = "no SIM card"
	TelErrNoNetwork     = "not registered on the network"
	TelErrRadioOff      = "the radio is off"
	TelErrSIMLocked     = "the SIM is locked"
	TelErrEmergencyOnly = "emergency calls only"
	TelErrBadNumber     = "invalid number"
	// TelErrCallerBusy: the simulated network's refusal of TelSimRing
	// during a connected or held call while call waiting is off (the
	// caller hears busy and the phone is told nothing).
	TelErrCallerBusy = "call waiting is off: the caller hears busy"
	// Its refusals for want of the modem (at boot, until the modem's chain
	// is up), which the Shell says as no phone service.
	TelErrNoModem        = "ModemManager has no modem yet"
	TelErrNoModemManager = "ModemManager is not running"
	// TelErrEmergencyCall: its refusal of a second call, and of turning the
	// radio off (airplane mode), during an emergency call.
	TelErrEmergencyCall = "an emergency call is in progress"

	// The SIM's logical channels, phone-nfcd's for its reader SIM1
	// (04-ui-language-telephonyd.md, the SIM as a secure element; all
	// TelUICCArgs): one opened to an applet (TelUICCOpened), an APDU on
	// one ({apdu}, hex), one closed, and whether the card is in
	// (TelUICCCard), which a backend without them refuses
	// (TelErrUICCUnavailable). TelUICCDir: the card's EF_DIR, read by the
	// modem through no channel (TelUICCRecords; TelErrUICCNoDir when the
	// card has none). TelEventUICC: the card left, its channels with it
	// (closed: their handles). TelUICCOpen with no AID opens a channel to
	// no applet, the MF its current DF, where the ARF a path in EF_DIR
	// leads to is read. TelSimUICC (TelSimUICCArgs): the simulated
	// card's ARA-M rules, access rule files and purse.
	TelUICCOpen     = "uicc.open"
	TelUICCTransmit = "uicc.transmit"
	TelUICCClose    = "uicc.close"
	TelUICCState    = "uicc.state"
	TelUICCDir      = "uicc.dir"
	TelSimUICC      = "sim.uicc"
	TelEventUICC    = "uicc"

	TelErrUICCNoApplet    = "no such applet on the SIM"
	TelErrUICCNoChannel   = "the SIM has no logical channel free"
	TelErrUICCClosed      = "the SIM's channel is closed"
	TelErrUICCUnavailable = "the SIM's logical channels are not available with this modem backend"
	TelErrUICCNoDir       = "the SIM has no EF_DIR"

	TelEventStatus = "status"
	TelEventCall   = "call"
	TelEventSMS    = "sms"
	TelEventCB     = "cb"
	TelEventUnlock = "unlock"
	TelEventPin    = "pin"
	TelEventUSSD   = "ussd"
)

// TelUICCArgs: an applet's AID, a channel's handle, an APDU (hex).
type TelUICCArgs struct {
	AID     string `json:"aid,omitempty"`
	Channel string `json:"channel,omitempty"`
	APDU    string `json:"apdu,omitempty"`
}

// TelUICCOpened: the channel's handle (never given twice) and the
// applet's answer to its SELECT (hex, ending in the status word).
type TelUICCOpened struct {
	Channel string `json:"channel"`
	Select  string `json:"select"`
}

// TelUICCCard answers TelUICCState: the card in or not, the channels open.
type TelUICCCard struct {
	Card     bool `json:"card"`
	Channels int  `json:"channels"`
}

// TelUICCRecords answers TelUICCDir: EF_DIR's records in their order,
// each as the card holds it (hex; one not used all 'FF').
type TelUICCRecords struct {
	Records []string `json:"records"`
}

// TelSimUICCArgs: the simulated card's ARA-M rules (replaced whole when
// given, as the card's issuer writes them: in the card's file, the
// "aram" nfcd's SIM1 over SWP reads too; a refusal when two for one
// applet and app differ), its ARA-M there or not on the channels, its
// PKCS#15 application with access rule files there or not (none at
// first), their rules (as Rules) and the application's AID (hex, 5 to
// 16 bytes; at first PKCS#15's), its EF_DIR there or not (there at
// first; it names the USIM and the PKCS#15 application), the file ID of
// a DF under the MF the application is instead (hex, 2 bytes; its AID
// selects it no more, EF_DIR gives its path), all telephonyd's alone,
// and its purse's balance (cents); the answer is TelSimUICCRes.
type TelSimUICCArgs struct {
	Rules    []TelSimUICCRule `json:"rules,omitempty"`
	ARAM     *bool            `json:"aram,omitempty"`
	ARF      *bool            `json:"arf,omitempty"`
	ARFRules []TelSimUICCRule `json:"arf_rules,omitempty"`
	ARFAID   string           `json:"arf_aid,omitempty"`
	ARFDF    string           `json:"arf_df,omitempty"`
	EFDir    *bool            `json:"ef_dir,omitempty"`
	Balance  *int             `json:"balance,omitempty"`
}

// TelSimUICCRule: an applet's AID and an app's hash (hex, "" for every
// one), the app's APDU access: "always", "never" or filters (hex, 8 bytes
// each: a header and its mask), and its NFC-AR-DO: "always", "never" or
// "" for none.
type TelSimUICCRule struct {
	AID  string `json:"aid"`
	App  string `json:"app"`
	APDU string `json:"apdu"`
	NFC  string `json:"nfc,omitempty"`
}

type TelSimUICCRes struct {
	Balance  int `json:"balance"`
	Channels int `json:"channels"`
}
