package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"math"
	"regexp"

	_ "embed"
	"fmt"
	"image/jpeg"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/amr"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/cts"
	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/media/codecs"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/obex"
	"github.com/kario-os/kario/obex/btphone"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

//go:embed selftest.script
var SelftestScript string

// CTSScript is appended to the selftest by phone-shell --cts.
//
//go:embed cts.script
var CTSScript string

// Script is a list of steps, one per line:
//
//	== <case name>          start a named case (reported PASS/FAIL); one that leaves an alarm or a scheduled
//	                        notification waiting that was not there as it began, or more messages scheduled in
//	                        phone-smsd, fails at its end (leaves reminders waiting: it would come due in whichever
//	                        case runs then)
//	#part <name>            the cases below belong to that part (parts.go); in one Shell with other parts' cases, a part
//	                        gets back what it left there (partstate.go: the clock, the battery, the light sensor, the
//	                        freeze delay, screen-auto, system-sleep, nfc picker), the boot's the first time; the
//	                        jobs' next runs move with the clock, keeping their waits; where the script goes on to
//	                        another part or ends, the part leaves the phone as the boot did (partLeaks: the radios,
//	                        Settings, the frame's look, the status bar's marks, the input method, the clock unless kept,
//	                        notifications, the screen in front with its banner and toast, Files, photos, contacts, apps,
//	                        VPN profiles; outside
//	                        #part phone no call added to the log), or its last case that ran fails (ends its part
//	                        unlike a fresh boot), naming each item and the boot's value; what the run did not find in
//	                        apps, the phone's contacts, Files, photos, VPN profiles, known networks, pairings and web
//	                        pages' permissions goes then, as at the end of any case that does not run to its end
//	                        (listsBack, without --keep-going); a part that begins after
//	                        another finds no app running and no tombstone the boot did not leave (stopPartApps: the
//	                        others ended as Stop running ends them, forgotten as appstop forgets them; logged)
//	#part-again <name>      (SelectParts makes it, not a script) the script comes back to the part after others: an
//	                        --only run takes away there what one Shell's serial run does as the part leaves for them
//	key <name> [count]      press a key (enter esc tab up down left right backspace f2 f3 f4, power: the power key)
//	type <text>             type text
//	type-keyboard <text>    type text on a full keyboard (USB, Bluetooth) beside the phone's own 9-key pad (Key.Full)
//	fill <text>             set the focused input to text, past the input method, once the keys
//	                        before it have reached the app; {chat} is the simulated chat server's
//	                        URL (its test pages), {chat-port} its port, {fetch} fetch-server's, {fetch-https}
//	                        its https one, {tls} tls-server's, {keepalive} keep-server's address
//	fetch-server <host:port>  an HTTP server on the phone's loopback that answers "ok" (port 0: a free one); a stream,
//	                        a request it holds, cookies and a WebSocket echo on the paths of fetch_headless.go; the
//	                        same over https on a free port of that host, by an authority of its own; with the apps in
//	                        network namespaces of their own (PHONE_APP_NETNS=1) at the phone's service address
//	                        100.115.91.1 instead, the same port, which fill's {fetch} and {fetch-https} name
//	fetch-trust on <app>|off  the app trusts fetch-server's authority from its next start, or no longer: its sandbox binds
//	                        a copy of the system's CA bundle with the authority added over the bundle, in the app's own
//	                        mount namespace (nothing under /etc is written); the end of a case that left it on forgets it
//	require-test-ca         skip the case where an app's sandbox binds no test CA (fetch-trust): a user image
//	tls-server <host:port>  an https server on the phone's loopback that answers "ok" (port 0: a free one), its
//	                        certificate signed by itself, so by no authority the phone trusts; at the service address
//	                        as fetch-server's
//	fetch-got [https] <METHOD> <path> <text> [ms]  it (with https: its https one) got such a request with text in its
//	                        body (WS: a WebSocket message; GET /hold gone: the client went away)
//	keep-server, keep-send, keep-got, keep-conns, keep-reset, keepalive, keepalive-due, keepalive-net   apps' own connections
//	                        (keepalive_headless.go)
//	long <char>|<key>       hold a key (9-key: digit, # = 123, * = symbols; end, power: the power menu)
//	button power [ms]       the board's own power button pressed for real when asked on the output
//	                        (PHONE-SELFTEST-PRESS; ask_headless.go), read from the kernel's input device (buttons_headless.go)
//	button-burst power <n> <gap ms> [ms]  the same, n presses gap apart, each given to the Shell as it comes
//	require-button <name>   skip the case unless PHONE_SELFTEST_BUTTONS names that button (whoever runs it presses it)
//	touch tap|long <x> <y> | touch tap|long row <text> | touch tap|long key <id> | touch swipe|swipe-hold <x0> <y0> <x1> <y1> [ms]
//	                        a finger on the screen (logical pixels, a negative one from the right or bottom edge, n% of the
//	                        width or height; row: the middle of what shows of the body row titled text, the field with that
//	                        placeholder or the button with that label;
//	                        key: the on-screen keypad's key, 0-9 * # backspace left right up down enter, an address's
//	                        @ . - _ .com; the full keyboard's a-z, shift, marks (the 123 page), letters, space, ime and
//	                        the marks it shows; swipe-hold: the swipe, then held still where it went past the long press
//	                        and the swipe up from the bottom edge's hold before it lifts), once the boot screen is gone,
//	                        played to the pixel renderer as from its touchscreen (touch_headless.go)
//	in-view <text> [ms]     wait until the body row that is text, or else the first holding it (its title or subtitle,
//	                        a line of text, a field's placeholder, a button's label), shows whole in the body as the
//	                        pixel renderer last laid it out (above the on-screen keypad); fails without one
//	                        (require-touch)
//	touchscreen <gesture>   the same (but swipe-hold) made on the board's own touchscreen when asked on the output
//	                        (PHONE-SELFTEST-TOUCH; ask_headless.go), read from the kernel's touchscreen device
//	require-touch           skip the case without a pixel renderer that takes touches (feature touch)
//	require-no-touch        skip the case where the Shell's renderer takes touches (feature touch: a pixel renderer's, or
//	                        the board's touchscreen): there a volume key in a call at the ear wakes touch (calltouch.go)
//	require-drag            skip the case without a pixel renderer that follows a finger's drags itself (feature drag)
//	require-tall <n>        skip the case on a frame less than n logical pixels high
//	require-touchscreen     skip the case unless the SKU has a touchscreen and PHONE_SELFTEST_TOUCH is set (whoever runs it
//	                        touches it: the emulator's harness)
//	require-sku-touch       skip the case on a phone or the emulator (an SKU id) whose SKU has no touchscreen (sku.json's
//	                        touch: the QCM6490 products, qemu-qwerty), where sku-touch on would only stand in for one; the
//	                        developer machine (no SKU id) runs it
//	usb-plug usb-kbd|usb-mouse|usb-storage on|off [ms]   a USB keyboard, mouse or stick (a small FAT image) plugged into
//	                        the port or pulled when asked on the output (PHONE-SELFTEST-PLUG; ask_headless.go); done once
//	                        the Shell allowed it (a stick: holds it, to ask about it) or let it go
//	usb-plug usb-storage on fat32 [ms]   the same with an empty FAT32 stick big enough for a backup (64 MiB)
//	usb-plug usb-storage off [<folder>/]<name> [ms]   the stick pulled, as above, and its image must hold the file name,
//	                        whole, in its root or in that folder there (* in name: each file it matches, one at least),
//	                        without its .part: whoever plugs reads the image back and fails the run otherwise
//	require-usb-plug        skip the case unless the SKU's port is a USB host and PHONE_SELFTEST_USB_PLUG is set (whoever
//	                        runs it plugs: the emulator's harness)
//	require-dev-machine     skip the case on a phone or the emulator (an SKU id): there the power menu's Power off powers off
//	require-key-names pc|phone   skip the case unless the full keyboard's keys are named as a computer's (pc: Tab, Esc,
//	                        F4; the developer machine, a whole phone's keyboard, the emulator's standing in for its
//	                        9-key pad) or as the phone's own, its sku.json's (phone: qemu-qwerty), as the setup
//	                        wizard's keys step names them (ownKeyboard)
//	fn-layer <k>=<c>...     the full keyboard's Fn layer, as a SKU gives it (w=1 e=2 ...); fn-layer alone: none
//	tel ring <n> | tel sms <from> <text> | tel lock <pin> | tel ussd <text>   simulated baseband (telephonyd)
//	tel hangup <n>          the other party of the call with that number hangs up (a caller giving up: missed)
//	tel ended <reason> [ms] wait until telephonyd says a call ended for that reason since the case began or the last
//	                        tel ended (hangup: hung up on the phone; remote: by the other party; rejected, missed, failed...)
//	tel slow <dial-ms> [<answer-ms>] [<sms-ms>] [<setup-ms>] [<hangup-ms>]   the modem answers dial that late, the
//	                        called party answers that long after it rings, a message is sent that late, a call placed
//	                        rings that long after, a call hung up on the phone ends that long after (tel slow 0: as
//	                        usual again)
//	tel network <sim-mcc> <network-mcc> [<nitz-minutes>]   the SIM's country, the network's, the zone it sends
//	tel roaming <mcc><mnc> [<name>] | tel roaming off   registered roaming on that network (another country's:
//	                        abroad; the SIM's own: national roaming), or at home again
//	tel ims <state>         the IMS (VoLTE) registration the modem says on 4G: registered, registering,
//	                        not-registered, limited-registered, unknown (as at start)
//	tel card in|out         the SIM put back or taken out (out: calls but emergency ones end)
//	tel coverage on|off     in or out of every network's reach (off: calls end, no data link)
//	tel cb <channel> <serial> <text>   a cell broadcast (an emergency alert; 4370 the highest level)
//	tel pending <n> [ms]    wait until telephonyd holds n events phone-smsd has not acknowledged
//	tel held <from> <text>  a message telephonyd stores but does not announce, as if it died right after
//	tel flash <from> <text> a class 0 (flash) message
//	mms offer <from> <text> | mms sent <n> [ms] | mms album <text> [ms]   multimedia messages through the
//	                        selftest's MMSC (mms_headless.go); flashes <n> [ms]: n class 0 messages shown
//	sms due | files-drop <text>   the scheduled messages sent now; the files named with text out of Files (mms_headless.go)
//	sms later <seconds> <number> <text> | sms drop <number> | sms scheduled <n> [ms]   phone-smsd keeps a message
//	                        scheduled that far ahead; deletes the conversation; wait until it keeps n scheduled
//	tel kill                kill phone-telephonyd; wait until its supervisor's new process answers
//	require-sms             skip the case without phone-smsd
//	sms-kill [wait]         kill phone-smsd (its supervisor starts it again); wait: until the new one answers
//	sms-stop                stop phone-smsd (SIGSTOP): it takes nothing and its supervisor starts no other until
//	                        sms-kill kills it; the case's end lets one still stopped go on
//	require-svc <service>   skip the case unless this run's supervisor can end the service (phone-audiod ...)
//	svc-kill <service> [nowait]   SIGKILL the service mid-work, as a crash; wait until its next process serves its
//	                        socket (nowait: go on at once, while it is away)
//	alerts <n> [ms]         wait until n emergency alerts have been shown
//	locale <lang> <zone>    wait until the shell's language and time zone are these
//	gui-env <name> <value>  wait until the pixel renderer runs with name=value in its environment (none: nothing to check)
//	timeshift <seconds>     move the shell's clock forward, the apps' with it (alarms, jobs, timeouts); a case that moves
//	                        the clock (timeshift, clock-at, nfc clock, ota clock, system-sleep on) ends with clock-reset,
//	                        or with "# clock kept for: <the next case of its part>", which goes on with it (parts_test.go)
//	require-tel             skip the case without telephonyd
//	audio <category> | audio paused <category> | audio idle   wait for phone-audiod (a stream it reported in that
//	                        state since the last input or audio step counts, even one that ended; idle: now)
//	require-audio           skip the case without phone-audiod
//	web-sound <ms> [timeout]   wait until phone-audiod read at least ms of sound from a media stream of the browser's (a
//	                        page's, websound.go; one reported since the last input or audio step counts, even one that
//	                        ended) and its log has the stream's end; prints PHONE-WEB-SOUND. Outside the phone's
//	                        sandbox nothing (make web-selftest's WebKit plays no sound)
//	require-ffmpeg          skip the case without ffmpeg on PATH (phone-audiod's decoder of ALAC, APE, WavPack and coded DST)
//	decoders watch | decoders [ms]   note each ffprobe and ffmpeg that runs from now on; wait until one was seen (or
//	                        runs), then check each: the decoders' user without groups, oom_score_adj 1000, in an
//	                        instance of phone-decoders@ with its tasks bounded (PHONE-DECODER); without
//	                        phone-decoders.socket (a computer's run) nothing
//	mic <ms>                the next recording hears the simulated microphone's first ms at once and nothing after
//	                        (phone-audiod's mic.take, --sim-mic): its length is the same however long the case takes to
//	                        stop it; 0: as usual again
//	require-sim-outputs     skip the case unless phone-audiod takes stand-in devices (--sim-outputs)
//	audio-channels mono|stereo <balance> [ms]   wait until phone-audiod plays mono or stereo with that balance
//	audio-volume <category> <level> [ms]   wait until phone-audiod's mixer has the category at that volume
//	audio-output plug <id> wired|usb|bluetooth [mic] [hw] [<name>] | audio-output unplug <id>   a stand-in
//	                        device plugged in or pulled out (phone-audiod's output.sim; hw: its own volume)
//	audio-output pick <id>|auto   choose media's output as the picker does
//	audio-output media <id> [ms] | audio-output call <id> <mic> [ms]   wait until media, or a VoIP call and
//	                        its microphone, go to that output (phone-audiod and the Shell agree)
//	audio-output call-volume [ms]   wait until both name the VoIP call's output in call_volume (its sound is
//	                        in the mixer): a volume key sets the call volume from then on
//	spoken <text> [ms]      wait until the screen reader says a line holding text (a line counts once; with
//	                        phone-audiod its speech service must have said it too)
//	unspoken <ms>           the screen reader says nothing new for that long
//	speech-engine stuck|fail|ok|pico   phone-audiod's simulated speech engine holds each line (the speech service
//	                        answers ErrStuck after its wait), fails it, or speaks again; pico: the service speaks with
//	                        SVOX Pico instead (speech.sim); the case's end takes a fault, and Pico, away
//	require-sim-speech [pico]   skip the case unless phone-audiod takes speech.sim (--sim-speech), and with pico
//	                        unless it has Pico's voices
//	speech-say <lang> <text>   phone-audiod's speech service says text in lang at once (speech.say): it must take
//	                        the line, and its voice must end in the mixer having played sound
//	speech-refused <lang> <text>   phone-audiod's speech service must refuse the line (no voice for lang)
//	speech-unit <lang> <text>   the system's phone-audiod (phone-audiod.service, reached through the socket systemd holds,
//	                        as the Shell's screen reader on a phone; its condition lifted by a drop-in in /run where it
//	                        keeps the unit off, until the case's end) says text in lang (speech.say): confined as its unit
//	                        has it, speaking with SVOX Pico, the line's voice ending in its mixer having played sound;
//	                        speech.say's answer time, the voice, the helper's and audiod's CPU (PHONE-SPEECH-UNIT)
//	frame-a11y <field> <value> [ms]   wait until the frame carries that Settings › Accessibility field
//	                        (contrast bold invert daltonize magnify) with that JSON value; - for none
//	a11y-shortcut <name>|- [ms]   wait until the Shell's accessibility shortcut is that (screen-reader,
//	                        color-inversion, off; - the magnifier): Settings shows a choice before the
//	                        Shell has it
//	a11y-setting <field> <value> [ms]   wait until the Shell's Settings › Accessibility settings have that
//	                        field of their JSON (key_feedback both, long_press 600; - for none): Settings
//	                        sends its changes one at a time, after the page shows them
//	push [voip] [normal] [sealed] [other] <app-id> <title> | <body> | <data>   send through the gateway as the app
//	                        server; normal: priority normal; sealed: data end-to-end encrypted to the app's key;
//	                        other: to a gateway instance the device is not connected to
//	require-push            skip the case without phone-pushd
//	require-nfc             skip the case without phone-nfcd (and its simulated controller)
//	require-display         skip the case without phone-displayd
//	display <hz> [ms] | display went <hz> [ms]   wait until the panel runs at hz (as displayd says), or went to
//	                        it since the last display step; display stayed <hz> [ms]: after ms (default 1000) the
//	                        panel has run at hz alone since then; display reason <why> [ms]: until displayd's reason is
//	                        why (idle, input, setting, cap:battery, ...); display thermal hot|cool: the simulated
//	                        thermal zone; display report: print PHONE-DISPLAY (display_headless.go)
//	thermal <type> <degrees> | thermal real   a simulated thermal zone of that type (cpu0-thermal, bq27411-0, ...)
//	                        at that temperature, read at once; real: the machine's own zones again, read with the
//	                        next housekeeping; thermal level <normal|warm|hot|critical> [ms]: wait until the Shell's
//	                        thermal level is that; thermal fps <n> [ms]: until the renderer's cap is n (0: none;
//	                        what it was told, if it takes "fps") (thermal_headless.go)
//	nfc card <uid> [encrypted|cpu] | nfc card none   a physical card held to the phone, for reader mode
//	nfc reader <name> door <uid>[,<uid>...] | gate <aid> <fare> | pay <aid> <amount>   a simulated reader
//	                        (a door accepting those UIDs, a transit gate, a payment terminal; amounts in cents)
//	nfc reader <name> nfc-a|iso-dep <command> <answer> [<uid>[,<uid>...]]   a simulated reader that selects no AID:
//	                        it sends the command (hex) as an NFC-A frame (a MIFARE Classic reader, nfc.Link's Frame) or
//	                        an ISO-DEP command (a DESFire reader) and accepts a card answering that (hex), or one with
//	                        those UIDs at once, as a door; the simulated element answers 6985 to a command for no applet
//	nfc reader <name> felica <system code> <command> <answer>   a simulated FeliCa reader: it polls NFC-F for the
//	                        system code (four hex digits), never NFC-A, and sends the card that answers the command
//	                        (hex: its code and what follows the IDm; nfc.FeliCaReader), accepting that answer (hex)
//	nfc reader <name> script <aid>[=<want>] [<apdu>[=<want>] ...]   a simulated till running the test's exchange
//	                        (nfc.ScriptReader): it SELECTs the AID, then sends each command (hex) once the card answered
//	                        the one before, at most 16 in all, and accepts a card that gave each the answer it wants:
//	                        four hex digits the status word, else the whole answer in hex (. any one digit, * any run);
//	                        no want, any; it stops at the first other answer. nfc tap logs each command and its answer
//	nfc tap <reader> ok|fail|mute [<card name>]   hold the phone to the reader; it must accept or refuse (the card it
//	                        saw), or get no answer at all (mute: the reader gives up, nfc.ErrLost)
//	nfc clock <HH:MM> [workday|weekend]   move the shell's clock forward to that time of day (on such a day)
//	nfc asleep | nfc woken  wait until the simulated sleep is on; the last sleep ended by a reader's field
//	nfc picker on|off       the end key's double press opens the quick card view (scripts start with it off)
//	nfc tags on|off | nfc tag <uid> uri <url>|text <text> | nfc tagged <n>   nfcd looks for tags (as on a phone
//	                        whose NFC only reads); a tag with a link or a text on the phone ({chat} put in); nfcd told
//	                        the shell of n tags so far, and of no more in the second after
//	nfc se [<element>] <aid> <cents> <app-id> | nfc se [<element>] <aid> none   the card issuer puts a purse applet
//	                        holding that much into a simulated secure element with an access rule for that app alone
//	                        (in the element's ARA-M, by the hash of the app's developer key); takes it out with its
//	                        rules (programs/nfcd/se.go). The element: eSE1 (the default) or SIM1, the SIM a
//	                        reader reaches over SWP (an operator's purse)
//	nfc se-balance [<element>] <aid> <cents> [ms]   wait until the element's purse holds that much
//	nfc locked <card-id> on|off   the user's word on the card answering with the phone locked and the screen off (the
//	                        card pack's switch; uninstalling the app forgets it)
//	nfc tsm install|remove <app-id> <aid>   the TSM stand-in (hal/se/tsm, in the runner) installs the test applet
//	                        host's counter purse (hal/se/testhost) as the applet aid in eSE1, the runner relaying through
//	                        the app's se.* session, the issuer's rule giving the app the ISD first, the TSM writing the
//	                        rules for the service's domain and the applet; or takes the service out, the TSM its rules
//	                        and the issuer the app's after; the ISD's rules it found stay (applethost_headless.go)
//	nfc se-apdu <app-id> <aid> <apdu> <answer>|closed   the app's se.* channel to the applet in eSE1 answers the
//	                        command (hex) with that, or fails with "the session or channel is closed"
//	nfc applet-host stop|start   stop the test applet host's socket and service (as a host gone), or start its socket
//	                        again and wait for the host to answer (also at the case's end)
//	require-applet-host     skip the case without the test applet host's drop-in (QEMU's images: docs/30 §6.3.1)
//	require-gnss <kind>...  skip the case unless the location receiver is one of those kinds (sim, fifo, nmea,
//	                        modemmanager; "sim fifo": one location at moves)
//	require-netloc <kind>   skip the case unless the network location service is that kind (fake, http)
//	location at <lat> <lon> [<m/s> <course>] | location sky on|off   move the simulated receiver, take its
//	                        sky away; on a named pipe (the emulator) a simulated receiver writes NMEA into it
//	location gnss on|off [ms] | location indicator on|off [ms]   wait until the receiver, location in use, is so
//	location background <app-id> on|off [ms]   wait until the app uses the location in the background (the status
//	                        bar names it), or does not
//	location source <kind>|none | location use fifo|sim | location recent <app-id> [background|foreground] [ms]   the
//	                        receiver is that kind; (developer machine) read NMEA from a pipe in the run dir, or simulate
//	                        again; Settings › Location lists the app (its last day's use in the background, or none
//	                        there) (location_headless.go)
//	location fix gnss|network [ms] | location network on|off   wait until the last fix came from the receiver or
//	                        the network location service; the user's switch for the network location
//	location report         print PHONE-LOCATION with the receiver, its fixes this run, the last one and the network location
//	ota sim [slow [ms]]     a simulated A/B phone for system updates: its slots, RAUC (slow: a bundle takes
//	                        seconds, ms per 256 KiB of it, 400 by default), restart and network, and an update
//	                        server offering 9.0.0 (update_headless.go)
//	ota cut <n> | ota net wifi|mobile   the next n downloads stop halfway; the network the phone is on
//	ota clock <HH:MM>       move the shell's clock forward to that time of day
//	ota rollout <percent> <bucket>   the server rolls 9.0.0 out to that share of phones; this phone's place
//	                        in staged rollouts is bucket (0-9999)
//	ota auto <text> [ms]    wait until the last automatic update step says text
//	ota installed [ms] | ota restarts <n> [ms] | ota off   wait for the install, the restarts; end the simulation
//	require-pushgw-cluster  skip the case without two gateway instances phone-shell can kill
//	pushgw-kill             kill the gateway instance the device is connected to; wait until it moves
//	push-net <wifi|mobile|none>[|…] [ms]   wait until pushd is connected on a connection it made on the
//	                        network the Shell told it last, one of those named
//	require-netfw           skip the case without the per-app firewall (root)
//	require-webview         skip the case without the web view (phone-webview and a pixel renderer), or on a
//	                        phone with too little memory for pages (docs/17 §5.1: the skip says "no web pages: " and why)
//	require-browser         skip the case without the browser, or on a phone with too little memory for it (under
//	                        4 GB, docs/14 §5: launched, it reads links only; the skip says "no browser: " and why)
//	require-web-video <state>...   skip the case unless the web view's videos are in one of these states (web-video)
//	require-testmedia       skip the case without the test media (media/testmedia's clips, in /run/phone-testmedia: a
//	                        QEMU run's disk of them, yocto/qemu-selftest.sh)
//	phone-memory <MB>|real  the browser goes by MB as the phone's memory (whether it is on the menu, opens or reads
//	                        links only); real: by the phone's own again
//	net-send <app-id> <sent|blocked>   send UDP to TEST-NET-1 as the app's uid; the firewall must agree (without
//	                        the firewall: as the Shell's policy says, by the app's mobile data block and the radios' Wi-Fi)
//	require-mobile-route    skip the case where net-send's packets leave by Wi-Fi or have no route: with the firewall, a
//	                        mobile data block holds only on a link that counts as mobile (netfw.WifiPrefix)
//	sandbox-net <app-id>[/web] [beyond|dns]   a probe in the app's (its web view's) sandbox lists its network links and connects to the
//	                        phone: with PHONE_APP_NETNS=1 from its own namespace (lo and eth0, its veth's address, alone
//	                        but for the kernel's fallback tunnels; the self-check's netns items denied),
//	                        else from the Shell's (as root, those items allowed); a running process of it is in the
//	                        same namespace; beyond: also to a server on a network beyond the phone over IPv4 and IPv6,
//	                        seen as the phone's address there (forwarded and masqueraded with the switch on; nothing
//	                        forwarded with it off); dns: it also asks the resolver its resolv.conf names for localhost,
//	                        with the switch on the service address alone, answered (127.0.0.1), as the phone is there
//	                        and a network beyond the phone is not (sandboxnet.go)
//	ipv6-default <link> [outlive]   print the phone's IPv6 default routes through the link with how long each has left
//	                        (one must be there); outlive: wait until the longest has run out (and 30 s), printing them
//	                        every 5 minutes, then one must be there again: renewed by router advertisements
//	                        (sandboxnet.go)
//	data-charge <app-id>|hotspot|system wifi|mobile <down> <up>   count bytes for the line today as if it had
//	                        used them (mobile while roaming abroad counts as roaming), then look at the data plan
//	data-usage save|restore|report   keep data usage's days and the hotspot's aside, put them back (the plan's
//	                        state with them), or print PHONE-DATA-USAGE with this cycle's (datausage_headless.go)
//	net-blocked <app-id> <why>|none [ms]   wait until the app's mobile data block in force is that (app_limit,
//	                        background_data, wifi_only; netpolicy.go), or none
//	job <app-id> <id> runs|stops <n> [ms] | job <app-id> <id> with <id> | job <app-id> <id> waits <text> [ms]   wait until
//	                        the background job ran (was stopped for the network) n times, last ran in the same wake as
//	                        the other job, or is due but waits for its network, why holding text
//	job-add <app-id> <id> <every-min> [charging] [unmetered] [network] | job-cancel <app-id> <id>   the app schedules a job,
//	                        or cancels it
//	appkill <app-id>        end the app process at once (the system ends it: no crash, no tombstone)
//	lowmem-kill <app-id>    end a background app as the low-memory killer does (asked first; it keeps a tombstone)
//	ended-itself <app-id> [ms]   wait until the app the system last asked to end has exited, and fail if it was
//	                        killed once its grace was up
//	appterm <app-id> [ms]   send the app SIGTERM as the Shell does when it stops; it must exit by itself within ms
//	                        (3000, the Shell's grace then), not as a crash; print PHONE-APP-TERM with how long it took
//	                        (a new process a job starts meanwhile, as the calendar's reminders do, is not waited for)
//	saved <app-id> [ms]     wait until the app has handed over its state (lifecycle background)
//	revived <app-id> [ms]   wait until a tombstoned app's new process has sent its rebuilt pages
//	revoked <app-id> [ms]   wait until the device has the store's takedown of the app
//	covers <capability>...  the case calls these capabilities (read before its requirements, so put it first): when it
//	                        is skipped and nothing else called one, the compatibility report counts it skipped, with why
//	require-env NAME        skip the case unless the environment variable NAME is set (a case not passing yet)
//	require-previous        skip the case when the case run before it in its part did not pass (it goes on from that
//	                        case's screen, call or counts); cases skipped for the environment in between do not count,
//	                        but when none before it in its part ran and one was skipped for the environment, it is
//	                        skipped too (it would go on from a case that did not run); --only runs the cases it goes on
//	                        from too (onlyCases)
//	require-fingerprint     skip the case without the simulated fingerprint sensor (a board with none, or its own)
//	finger <name>           touch the simulated fingerprint sensor with that finger (on the OK key: rest it on the cap, no press)
//	                        as soon as it waits for one (a prompt's wait reaches phone-keystored after the screen shows
//	                        it), else after 1.5 s (scaled) as it is then
//	fingerprint-at ok-key|own   move the simulated sensor into the OK key (a flip phone's keypad) or back to a sensor
//	                        of its own (the case moves it back)
//	fingerprint-power on|off [ms]   wait until keystored has the fingerprint sensor powered, or not
//	pay-pin <old> <new>     change the payment PIN through keystored's pay.set_pin without the system's screen (which
//	                        refuses the factory 123456 as the new one): a case puts the factory PIN back so
//	locked on|off [ms]      wait until the phone is locked (any lock) or not
//	unlock <pin>            if the phone is locked with a PIN (it started locked: a restart, or the start over after a
//	                        failed case), enter the PIN on the lock screen as a person would; else nothing
//	lock-pin <pin>          the case unlocks with this lock-screen PIN: one set (an earlier case's of its part) stays;
//	                        none, it is set through keystored's lock.set_pin without the system's screen and removed
//	                        again at the case's end, unless the case removed it (lockpin_headless.go)
//	lock-finger <pin> <finger>   the case's lock screen offers a finger: one enrolled (an earlier case's) stays; none,
//	                        on the simulated sensor this one is enrolled through keystored (the PIN confirmed) and
//	                        removed again at the case's end, unless the case removed it; another sensor: nothing
//	require-kernel <name>... skip the case where the start's kernel probe found one of these protections missing
//	                        (kernel.go: landlock, cgroup-freezer, ...; the compatibility report's sandbox.missing)
//	require-own-kernel      skip the case where the running kernel is not one this system ships (no /lib/modules/<release>:
//	                        another system's, which this root is mounted in), saying what that kernel lacks
//	require-linux <from> [<below>]  skip the case unless the running kernel is Linux <from> or later, and below <below>
//	                        (X.Y each): a case of what one kernel lacks (24-sku-framework.md §7.5)
//	require-systemd         skip the case unless this system's service manager answers systemctl (not another system's)
//	require-radios          skip the case without Wi-Fi and Bluetooth (iwd and BlueZ, or the simulated ones)
//	require-wifi sim|iwd    skip the case unless Wi-Fi is that kind
//	require-wifi-ap         skip the case where wifi-ap cannot put an access point up: the simulated Wi-Fi, or iwd with a
//	                        second Wi-Fi device (the emulator's simulated radios)
//	require-eap-ap          skip the case where no enterprise (802.1X) access point can be put up (the simulated Wi-Fi, or hostapd on a radio iwd leaves alone: the emulator's third one)
//	wifi-eap-ap <ssid> <user> <password> <domain>   an 802.1X access point whose server takes that user and has a certificate for domain
//	require-psk-ap [hostapd]   skip the case where wifi-psk-ap cannot put an access point up (the simulated Wi-Fi, or hostapd on a radio iwd
//	                        leaves alone); hostapd: only hostapd will do (skipped on the simulated Wi-Fi), for a case that holds it
//	wifi-psk-ap wpa2|wpa3 2.4|5 <passphrase> <ssid>   a WPA2 or WPA3 (SAE) personal access point comes in range on that band (the
//	                        SSID last, spaces and all; on the emulator: hostapd on the third simulated radio, instead of the
//	                        selftest's access point there before, 5 GHz under the Shell's Wi-Fi country, else the US)
//	wifi-ap-off <ssid>      wifi-psk-ap's access point of that network goes out of range, as a case leaves the phone
//	wifi-sim-own            on the simulated Wi-Fi only its own three networks are in range until the case ends: the access
//	                        points earlier cases put in range, which stay from case to case, are away until then
//	wifi-forget <ssid>      the phone forgets the network (wifi.forget), as a case leaves the phone
//	wifi-ap <ssid> <passphrase>   an access point comes in range (on the emulator: the second simulated radio, iwd's access point,
//	                        which hands out addresses by DHCP); one already up under that name stays
//	wifi-join <ssid> <passphrase> [ms]   the phone joins that network (wifi.connect, unless it is on it already) and has an address;
//	                        failing, it says what the phone's Wi-Fi shows (off, or the station's state and the networks it lists)
//	wifi-join-cut-in <ssid> <passphrase> [ms]   with wifi-psk-ap's hostapd held (no answer to authentication), the phone sets out for
//	                        its network, and once the kernel logs that authentication (/dev/kmsg) joins ssid, as wifi-join does,
//	                        within ms (30000); both networks have the passphrase; up to three tries until one interrupted an
//	                        authentication (PHONE-WIFI says whether one did), each once ssid's access point (wifi-ap's) let the
//	                        phone go, restarted when it kept it (PHONE-WIFI says so)
//	wifi-boot <ssid> <passphrase> [ms]   the Wi-Fi as after a reboot, the network saved: on the emulator iwd restarted and
//	                        wifi-ap's access point put up again, the simulated radio on no network and not joining by itself
//	                        (the Shell joins it 2 s on); the Shell's boot watch (wifiboot.go) over within ms and the phone on
//	                        ssid with an address; prints the watch's last line (PHONE-WIFI-BOOT)
//	require-hotspot sim|iwd skip the case unless the personal hotspot is that kind (iwd: with wpa_supplicant, udhcpc and a radio iwd leaves alone for the device)
//	hotspot-client <name> <passphrase> [wpa2] [2.4ghz] [refused]   a device joins the personal hotspot (on the emulator: wpa_supplicant
//	                        on the free radio in a network namespace of its own, then an address from iwd's DHCP server, asking with
//	                        its name as host name; hotspot_client.go); @ is the hotspot's own passphrase; on the simulated Wi-Fi a
//	                        device that knows no WPA3 or has no 5 GHz, and refused: the hotspot must keep it off
//	hotspot-traffic <down> <up>   the simulated hotspot's devices download and upload that many bytes
//	hotspot-seen yes|no [ms]   wait until a device nearby scanning sees the simulated hotspot, or not (hidden)
//	hotspot-ap security=<s> band=<b> max=<n> [ms]   (any of them) wait until the simulated hotspot runs so: Settings shows a
//	                        change at once, the access point takes it after, and a restart sends its devices away
//	hotspot-usage <bytes> [ms]   wait until the hotspot counted that many bytes this session and today (PHONE-HOTSPOT-USAGE)
//	hotspot-pass save|restore   keep the hotspot's passphrase aside (made now if there is none yet), put it back: a case
//	                        that sets one in Settings leaves the one it found (the switch's case shows it, laid out by its length)
//	hotspot-report [<name>] print PHONE-HOTSPOT with what the access point can do and its devices; a device of that name must be on it
//	wifi-client <name> <ssid> <passphrase>   the same device joins that Wi-Fi network instead, the one the phone is on (an address
//	                        by DHCP, no router needed); on the simulated Wi-Fi nothing: switch-send checks the network itself
//	hotspot-client-off [<name>] | wifi-client-off   the device leaves (the emulator: its namespace ends, the radio comes back; the
//	                        simulated Wi-Fi: that device, or all)
//	hotspot-ping phone|upstream [ms]   the emulator's device pings the phone or, through the NAT, the phone's default gateway
//	hotspot-share <iface>|default|none [ms]   wait until the firewall shares that interface (default: the default route's) with
//	                        the hotspot, forwarding on for both, or shares nothing with forwarding back as it was (unless the
//	                        apps' network namespaces need it) (require-netfw)
//	switch-send <kind>...   an old phone pairs by the code Settings › Move from an old phone shows (joining the hotspot first; on
//	                        the Wi-Fi path the emulator's old phone is the wifi-client, on the network the code names, and the
//	                        simulated phone must be on it) and sends switch_sample.json's data of those kinds (contacts call_log
//	                        sms calendar photos) with its own client of kario-switch/1, then done (switch_headless.go)
//	files <text> present|absent [ms]   Files has a file whose name holds text, or none
//	clock-at [<YYYY-MM-DD>] <HH:MM>[:SS]   the shell's clock, the apps' with it, at that time of day of its date (earlier
//	                        or later), or of that date in the phone's zone; a case whose steps read the time of day (today,
//	                        a schedule's edge) pins it so, one whose steps read the date (an event's next occurrence) the date too
//	clock-reset             the shell's clock, the apps' with it, back to the machine's (undoes timeshift, clock-at); the
//	                        jobs' next runs stay where they are
//	clock-machine           the shell's clock, the apps' with it, on the machine's until clock-back puts its offset back:
//	                        for steps that buy, whose statements of the phone the account server and the store check
//	                        against their own clocks (the machine's)
//	calendar-import <text> | calendar-undo <text>   hand the newest file of Files whose name holds text
//	                        to the calendar app's import entry point, or take that import out (calendar_headless.go)
//	scheduled <app-id> <n> [ms]   wait until the app has n scheduled notifications waiting
//	notified <app-id> <text> [ms]   wait until the notification centre has one of the app's holding text (its banner
//	                        may be gone already)
//	bt-peer <name>          a device to pair with appears nearby (on the emulator: the second virtual controller)
//	bt-pair <name> [ms]     the phone is paired with a device of that name: one paired stays; none, one appears nearby (bt-peer),
//	                        the phone searches until it lists it and pairs as Settings does (the code to compare answered yes),
//	                        each within ms (15000), and unpairs it at the case's end unless the case did (bt_headless.go)
//	bt-keyboard <name>      a keyboard to pair with appears nearby, which pairs by its user typing the code the phone
//	                        shows (the simulated radio only: btvirt's controller cannot be a keyboard)
//	bt-keyboard-type <n>|enter   the user of the keyboard being paired has typed n digits of the code, or Enter
//	bt-screen <name>        a device to pair with appears nearby, which shows a code the user compares (the simulated radio only)
//	bt-giveup               the device being paired gives up while the phone asks to compare the code (as BlueZ's Cancel)
//	bt-gone <name>          the simulated devices of that name that are not paired go out of range (as a case leaves it)
//	radio wifi|bt|bt-search|cell on|off [ms]   wait until Wi-Fi, Bluetooth, its search for devices or the modem's radio is on or off
//	data-cut <iface>|none [ms]   wait until the firewall closes just that interface for mobile data (require-netfw)
//	bt-push <name> <text>   the paired device sends the phone a file (the user answers on screen); \n in text is a line break
//	bt-kill                 SIGKILL bluetoothd (bluetooth.service), as a crash; wait until systemd's next one has BlueZ's name
//	wifi-kill               SIGKILL iwd (iwd.service), as a crash; wait until systemd's next one has iwd's name
//	unit-watchdog running|socket|off <unit>...   systemd's watchdog of system services (docs/17 §5.6): each unit's
//	                        watchdog is a minute at least (a running one's WatchdogUSec, a stopped one's WatchdogSec= in
//	                        its unit file: systemd sets WatchdogUSec at a start), its Result not watchdog, and no
//	                        automatic restart in this boot but the run's unit-hangs' (systemd's journal's "Scheduled
//	                        restart job" lines; NRestarts, counted afresh after RESTART_RESET=1, is only printed);
//	                        running: it runs, and once up a watchdog and a beat it is the same process and its last pet
//	                        came at least half a watchdog after its start; socket: one not running is started (systemctl
//	                        start), checked so and stopped again; off: its condition keeps it off (a start leaves it
//	                        inactive, ConditionResult=no) (PHONE-WATCHDOG; unitwatchdog_headless.go)
//	unit-hang <unit> [nostacks]   SIGSTOP its main process; wait until systemd's watchdog ends it a watchdog after its
//	                        last pet (SIGABRT: every goroutine's stack in the journal, sdwatch's among them; nostacks, a
//	                        program that writes none: the signal ended it, status=6/ABRT) and starts the next a RestartSec
//	                        after it failed, which pets; NRestarts 0 again (reset-failed); no core file of it where the
//	                        kernel would have written one (core_pattern, its working directory; one there is removed).
//	                        Prints PHONE-WATCHDOG-HUNG first, which selftest-boot.sh's journal check counts, then
//	                        PHONE-WATCHDOG-HANG and PHONE-WATCHDOG-CORE (where it looked, its core limit, core_pattern)
//	unit-log <unit> <text> [ms]   wait for a line of the unit's journal holding text, logged since the last unit-hang's
//	                        next process started (a client of the hung unit back with it), and print it (PHONE-UNIT-LOG)
//	file-put <name> <text>  a file comes into Files, as a download does; \n in text is a line break
//	photo-put <name> <w>x<h>  a photo that size (a JPEG) comes into the album, the oldest there, so a picker lists it last
//	photo-drop <name>       the album's photos of that name go
//	photo-sample <file> <name>   the test photo file (media/testmedia's pictures: grid.heic, photo.avif,
//	                        damaged.heic) comes into the album as name, with its sides; a damaged one is refused and
//	                        the album keeps the photos it had
//	photo-shown <file> <name>   the screen shows the album's photo name (the test photo file) decoded as the frame
//	                        gets it: in the full view its picture, in a grid its thumbnail, each with file's colours
//	                        at its quarter points (blank, laid out or turned wrong fails); where the image does not
//	                        decode file's codec (codecs.Decodes) neither is shown, phone-mediad asked. Prints
//	                        PHONE-PHOTOS
//	bt-pull                 the paired device (a car kit) reads the phone book and the missed calls
//	bt-peer-result ok|refused [text] [ms]   wait until the device's push or pull ended so (a pull read text)
//	bt-peer-got <name> <text> [ms]   wait until the paired device has received the file with text in it
//	bt-peer-code <code>|none   the paired device asks for that code (OBEX authentication) before it takes a file the
//	                        phone sends it, or for none again (as a case leaves it)
//	bt-inquiry yes|no [ms]  btmon on the phone's controller sees HCI Inquiry commands in that time (25000 ms, not scaled),
//	                        or none (prints PHONE-BT-INQUIRY; the simulated radio: whether it searches now)
//	bt-bridge on|off [ms]   on: btvirt -S plays a vendor's chip on a pseudo terminal and phone-btbridge offers it to BlueZ
//	                        through hci_vhci; wait until the bridge names its controller, BlueZ has it powered and it is the
//	                        phone's adapter, the virtual peer refused beside it; off (and the case's end): both stopped, wait
//	                        until BlueZ has no such adapter and the phone's is a virtual one again (PHONE-BT-BRIDGE; BlueZ only)
//	hal-host call <text> [ms]   wait until the HAL host's fake HAL service, through phone-hal-bridge, echoes text (PHONE-HAL-HOST)
//	hal-host restart [ms]   SIGKILL the fake HAL service (phone-hal-fake.service), as a crash; wait until the client library saw it
//	                        go and come back and systemd's next process answers (PHONE-HAL-HOST; halhost_headless.go)
//	require-hal-host        skip the case without the HAL host's bridge (the emulator's image has it: docs/24 §8.10.4)
//	hal-radio wait on|idle [ms]   wait until the fake radio HAL behind the radio relay (phone-hal-fakeradio, docs/24 §8.9.1)
//	                        is on with each of its services holding the relay's callbacks, which say they are version 1 /
//	                        until it has no call (PHONE-HAL-RADIO; halradio_headless.go)
//	hal-radio wait dialled <number> [ms]   wait until the fake radio HAL was dialled number
//	hal-radio ring <number>   a call comes in to the fake radio HAL from number
//	require-hal-radio       skip the case without the fake radio HAL, or with telephonyd on another modem than android-radio
//	                        (the emulator's image with yocto/kas/radio-qemu.yml)
//	sensor-hal list <name> | <name>... [ms]   the sensors HAL's bridge (phone-hal-sensors) lists those, in that order
//	sensor-hal read <type> <v>[/<v>...] [ms]   start its first sensor of the type on the step's connection, as hal/sensor
//	                        does; wait for a reading of each value; started until stop or the case's end
//	sensor-hal stop <type> [ms]   stop it: answered, and the fake sensors HAL logs it off (activate off)
//	sensor-hal acked [ms]   the fake HAL logs that the bridge handled its phone-waking readings since the last read
//	sensor-hal restart [ms]   SIGKILL the fake sensors HAL (phone-hal-fake-sensors.service); wait until the bridge has
//	                        initialized systemd's next process
//	sensor-hal shell [ms]   the Shell's own light sensor is the bridge's and reads 300 or 310 lux, the fake's
//	                        (PHONE-SENSOR-HAL; sensorhal_headless.go)
//	require-hal-sensors     skip the case without the bridge and the fake sensors HAL (the emulator's image has them)
//	audio-hal start [ms]    start a phone-audiod of the step's own, its cellular calls to the audio HAL's bridge
//	                        (phone-hal-audio, --hal-call), following the Shell's telephonyd; wait until it serves and has
//	                        reached the bridge, whose module (the fake audio HAL's) is up; stopped at the case's end
//	audio-hal route idle | <output> [muted] [<volume>] [ms]   wait until the fake audio HAL's last logged route is no call,
//	                        or the call on that output (earpiece, speaker, wired), the mic muted or not, at that voice volume
//	                        (with a decimal point: 0.40)
//	audio-hal speaker on|off   the step's audiod routes the call to the speaker or back (its route method)
//	audio-hal volume <output> <level>   the step's audiod sets that output's call volume (its volume method)
//	audio-hal kill-hal [ms]   SIGKILL the fake audio HAL (phone-hal-fake-audio.service); wait until the bridge has
//	                        systemd's next process's module up
//	audio-hal restart-bridge [ms]   SIGKILL phone-hal-audio; wait until systemd's next process has taken over what the
//	                        HAL holds, the step's audiod has reached it again and the fake has a route set after the kill
//	                        (PHONE-AUDIO-HAL; audiohal_headless.go)
//	require-hal-audio       skip the case without the bridge, the fake audio HAL or phone-audiod (the emulator's image
//	                        has them)
//	tee-ta p256|ed25519 [ms]   Kario's TA on OP-TEE through phone-tee-test (docs/31 §12.7): the protocol and the algorithm
//	                        offered; the selftest key generated, its public key read back in a new session, a message signed
//	                        and the signature verified here against it; the key deleted and gone (PHONE-TEE; tee_headless.go)
//	tee-clients [ms]        Kario's TA answers root and phone-keystored's user alone (docs/31 §12.7): phone-tee-test as a
//	                        user in teeclnt that is neither is refused its session by the TA, as phone-keystored's user it
//	                        is answered but refused DELETE (root's alone); the system's phone-keystored.service (its own
//	                        user, in teeclnt) hands over the TA's statement v1, verified with the TA's device key and
//	                        naming the TA's P-256 one (PHONE-TEE-CLIENTS; tee_headless.go)
//	keystore-tee [ms]       the run's phone-keystored keeps the Ed25519 and P-256 device keys in the TA (docs/31 §12.7):
//	                        each chain's attestation names the key phone-tee-test reads and verifies against the device
//	                        certificate, the P-256 proof of possession against the request's key, no keystore/device.key
//	                        or device-p256.key; the TA's statement v1 verifies with the device key and names the P-256
//	                        one, SIGN refusing it and its v0; the TA's DELETE refuses both device keys; ended and started
//	                        again by its supervisor, the same keys from the record; ended with tee-supplicant stopped, it
//	                        refuses to start (its log), does not answer and makes no software key; the same keys with
//	                        tee-supplicant back (PHONE-KEYSTORE-TEE; tee_headless.go)
//	tee-data [ms]           Kario's TA's data keys (docs/43 §11.5) through the client phone-datakeys uses: a key made in the
//	                        TA unwraps to one its identifier names; rewrapped under a PIN, only that PIN opens it, not as
//	                        another class's, not changed; a retire keeping a wrap that is not there destroys nothing, one
//	                        keeping the new wrap leaves the old one unopenable, in a new session too (PHONE-TEE-DATA;
//	                        tee_headless.go)
//	tee-reset [ms]          Kario's TA keeps its objects in RPMB and a factory reset ends its data keys (docs/43 §11.5): with
//	                        OP-TEE's REE FS moved aside and tee-supplicant started again, the same device key and a wrap made
//	                        before opens (the REE FS put back after); a state directory's keys made in the TA, then a
//	                        factory reset (wipe.Request, wipe.Boot): the old ones ITEM_NOT_FOUND, the new ones open, the
//	                        record names those alone (PHONE-TEE-RESET; tee_headless.go)
//	tee-pin [ms]            Kario's TA counts a PIN's wrong tries in RPMB (docs/43 §11.5): five wrong at a verifier and at a
//	                        key under the PIN, the waits refuse the right PIN (PIN_CHECK, DATA_UNWRAP); with OP-TEE's REE FS
//	                        made anew, in a new session, the counts and the waits still there; after the waits the right
//	                        PIN checks and opens the key (PHONE-TEE-PIN; tee_headless.go)
//	tee-pin-enroll [ms]     the TA's count of a key's wrong PINs holds against phone-keystored's user (docs/31 §12.7): five
//	                        wrong through DATA_UNWRAP, then a verifier of a known PIN into the key's domain: PIN_ENROLL and
//	                        PIN_FORGET ACCESS_CONFLICT, PIN_CHECK ITEM_NOT_FOUND, the count and the wait kept; a verifier
//	                        first keeps keys under a PIN out (PHONE-TEE-PIN-ENROLL; tee_headless.go)
//	tee-pin-reboot wrong|wait|lock|reset [ms] one phase in each boot of one machine (yocto/qemu-teepin.sh): wrong, five
//	                        wrong PINs of the step's own class in the TA; wait, after a real restart the count and the whole wait again,
//	                        the right PIN refused then opening, the phone's lock screen PIN set, removed (its record gone
//	                        from the TA), set and tried wrong twice, a factory reset asked for; lock, that lock screen PIN
//	                        alone, no reset asked for (rescue mode erases next); reset, after whichever erase, the TA keeps
//	                        no record of that lock screen PIN and still the device key (PHONE-TEE-PIN-REBOOT; tee_headless.go)
//	datakeys-tee            on the image of a board whose data is encrypted, with Kario's TA: phone-datakeys.service opened
//	                        the device class at boot through the TA (its journal), the device key the TA's, both classes'
//	                        keys wrapped in the TA, the device class's in the kernel; the run's encrypted state directory
//	                        too (PHONE-DATAKEYS-TEE; tee_headless.go)
//	require-tee             skip the case without phone-tee-test (only yocto/kas/tee-qemu.yml's image has OP-TEE and the TA)
//	boardprobe [ms]         phone-boardprobe --json --no-suspend checks the board against the SKU's plan (docs/46 §1.5): the
//	                        phone's SKU's report, no item FAIL or MISSING, the exit status agreeing; the counts and each item
//	                        not passing printed, the text report too when one fails (PHONE-BOARDPROBE; boardprobe_headless.go)
//	cryptbench [ms]         phone-cryptbench twice on a directory of its own (docs/43 §11.7, §11.8): a plain directory and
//	                        the device class's measured on the data file system and on a loop device's ext4 without
//	                        inlinecrypt and with it, then the reference read back; no check FAIL, the policy holds and locks,
//	                        each path the kernel logged, the two ways reading each other's data back (PHONE-CRYPTBENCH: the
//	                        paths and the measurements; cryptbench_headless.go)
//	require-crypt           skip the case unless the run's state directory is encrypted as a phone's, its credential class
//	                        there to lock (phone-shell --crypt: only yocto/kas/crypt-qemu.yml's image; crypt_headless.go)
//	credential locked|open [ms]   wait until the credential class (docs/43 §11.10) is so in phone-keystored's lock.status and
//	                        pay.status, the Shell's apps and the kernel's keys of keystore/ce and the Shell's directories of the
//	                        class; locked, their names are no-key names, keystore/ce/pin.json is not there by its name, a file
//	                        listed there does not open and no new one is made (PHONE-CRYPT)
//	sealed save|same|locked   save: random data sealed in phone-keystored's sealed storage of an app of the class; same: it
//	                        unseals to the same, the app's keys then forgotten; locked: unsealing and sealing refused with
//	                        credential_locked (PHONE-CRYPT)
//	require-bt sim|bluez    skip the case unless Bluetooth is that kind (bluez: BlueZ with the selftest's second adapter, the emulator)
//	require-bt-audio        skip the case unless Bluetooth is BlueZ and the image has bluealsa, the A2DP source (docs/20 §12.5)
//	bt-audio-source [ms]    wait until the phone's adapter offers A2DP's source: bluealsa started as its user and registered
//	                        its endpoints with BlueZ (PHONE-BT-AUDIO; bt_headless.go)
//	require-bt-peer         skip the case without a device to pair with: the simulated radio's, or a second virtual controller
//	                        (btvirt), which reaches only virtual ones: never where the phone's adapter is a controller of its own
//	bt-oldphone android|iphone <name>   an old phone to move from comes in range, showing a pairing code; it serves the phone book
//	                        and messages of package obex/btphone's phone of that shape (on the emulator: the second virtual
//	                        controller, unpaired from the phone first, so that the pairing reads its services afresh)
//	bt-oldphone-allow yes|no   the old phone's user answers its next question (may Kario read the phone book, the messages)
//	vpn-file <name> [full]  a WireGuard configuration (split tunnel, or full, keys made now) comes into Files, as copied over USB
//	vpn-drop [ms]           the always-on tunnel goes away under the Shell (the simulated one; on the device its link is deleted);
//	                        wait until the Shell has it connected again
//	vpn-net <iface> [ms]    the simulated tunnel's network becomes iface; wait until the Shell connected it again
//	vpn-route <app-id> tunnel|direct|blocked [ms]   wait until the app's packets to TEST-NET-1 go so: on the device sent as its uid
//	                        (the tunnel's counter, the firewall's EPERM), on a developer machine as the policies say (vpn_policy.go)
//	vpn-lock on|off [ms]    wait until the kill switch holds, or not (on the device: its chain in the firewall)
//	vpn on|off [ms]         wait until the status bar's VPN indicator is on or off (off on the device: the tunnel's link and rules are gone)
//	require-vpn <kind>...   skip the case unless the VPN is one of those kinds (sim; networkd: the device's, root)
//	require-vpn-peer        skip the case without the device's VPN (systemd-networkd, root)
//	require-direct-route    skip the case where the device's packets outside a tunnel have no route (no Wi-Fi or mobile
//	                        data): vpn-route's direct and blocked cannot be told from the kernel's network unreachable
//	require-cell-net        skip the case unless the Shell configures the cellular link (systemd-networkd, root)
//	cell-veth on|off        a veth pair named as the simulated modem's link (simwwan0), its other end in a network namespace
//	cell-link <addr/prefix>|none [ms]   wait until systemd-networkd has configured simwwan0 as telephonyd reports it (the
//	                        address, MTU, default route, DNS servers in systemd-resolved), or taken it away (cellnet_headless.go)
//	require-first-clock     skip the case unless the Shell drives systemd-timesyncd and networkd here and the image has the
//	                        USB console link's networkd file (phone-bringup-network: the emulator's image, bring-up images)
//	first-clock on <days> | synced [ms] | off   a freshly flashed phone's first boot with the cable out: the console link
//	                        (dbg0) without carrier, the emulator's eth0 out of networkd and down, the clock days back, timesyncd
//	                        started without its clock file and with the selftest's NTP server (the true time) on the test
//	                        access point's address; synced: wait (30000) until timesyncd synchronised and the clock is within
//	                        2 s of the true time; off, or the end of the case: all put back (firstclock_headless.go)
//	vpn-peer <name> | vpn-peer off   a WireGuard server in a network namespace behind a veth pair (vpn_headless.go),
//	                        for the phone's waiting key pair; its full-tunnel profile, without a PrivateKey, comes into Files
//	vpn-check [<app-id>]    the tunnel to that server works: handshake, routes, a TCP echo and DNS through it, the app's packets in it
//	carddav-server <user> <password> | carddav-server off   a CardDAV server in the Shell (on 127.0.0.1) as the product's
//	                        Kario account server, with one card (photo, e-mail) for the user (accounts_headless.go);
//	                        the user's account signs in with a code too (/v1/auth/, package account/accounttest)
//	account-code [wrong] [keypad]   type the last sign-in code the server sent to the user's address (wrong: another;
//	                        keypad: tapped on the on-screen keypad, touch tap key)
//	account-device active|revoked|none [ms]   wait until the last password the server made for a phone is that (none: no
//	                        phone signed in with a code; active prints PHONE-ACCOUNT with its name)
//	account-revoke          the account's page signs the phone out: the last password the server made for a phone is revoked
//	carddav-book <name> <displayname>   another address book in the server's home
//	carddav-card [@<book>] <name> <vCard>   another device writes that card on it (\n between the lines)
//	carddav-has [@<book>] <text> present|absent [ms]   wait until one of its cards holds text (\n a line break), or none does
//	carddav-net offline|wifi|mobile|real   the network the contacts sync sees (real: the phone's); the Shell hears of it
//	                        as of a network event
//	carddav-contact <name> | <text>|absent [ms]   wait until the phone's contact of that name shows text (as the system's
//	                        dialogs list it, then its book: {account <user>}/b1, its account's first), or is gone
//	{account <user>}        in at and carddav-contact: the ID of the account signed in as user, as Settings lists it; IDs
//	                        come from a sequence never reused, which the parts before take from in one Shell
//	carddav-group <name> | <members>|absent [ms]   wait until the phone's group has those members (names, sorted, a comma
//	                        between), or is gone
//	caldav-event <name> <iCalendar>   another device writes that calendar object on the server's calendar (\n between the lines;
//	                        carddav-server serves CalDAV on the same address)
//	caldav-delete <name>    another device deletes that calendar object
//	caldav-has <text> present|absent [ms]   wait until one of its calendar objects holds text, or none does
//	caldav-schedule on|off  the CalDAV server schedules (RFC 6638: calendar-auto-schedule, a scheduling inbox) or not
//	caldav-invite <name> <iCalendar>   someone's invitation to the user, as a scheduling server delivers it: the event into
//	                        the calendar, a REQUEST into the inbox
//	caldav-reply <text> <address> <PARTSTAT>   an attendee's answer to the user's invitation (the object holding text), as a
//	                        scheduling server takes it: into the user's event, a REPLY into the inbox
//	caldav-sent <text> [ms] wait until the scheduling server has sent a message whose line holds text ("REQUEST <uid>
//	                        <address>", "REPLY <uid> <PARTSTAT>")
//	caldav-inbox <n> [ms]   wait until the scheduling inbox holds n messages
//	parent-server on|off    a Kario account server's minor mode management in the Shell (on 127.0.0.1) as the
//	                        product's, its policy key as the product's, pushing through the gateway (family_headless.go)
//	parent-bind <email>     a parent signed in as email enters the code the phone shows
//	parent-policy <json>    the parent saves rules (family.Rules as JSON); the server signs them and pushes
//	parent-report <text> [ms] | parent-locate <text> [ms]   the parent asks for today's screen time, or where the
//	                        phone is; wait until the server's copy of the answer holds text (prints PHONE-FAMILY)
//	parent-unbind           the parent ends the binding on the page
//	parent-bound yes|no [ms]   wait until the server holds a bound phone, or none
//	parent-asked <text> [ms]   wait until the server holds a request for more time waiting, holding text (prints PHONE-FAMILY)
//	parent-answer <minutes>|no   the parent gives the oldest waiting request that many minutes (signed), or refuses it
//	parent-purchases <text> [ms]   wait until the parent's page lists a purchase request pending, holding text (prints
//	                        PHONE-FAMILY)
//	parent-purchase yes|no  the parent approves the oldest pending purchase request (signed), or declines it
//	parent-reset confirm | done [ms]   the parent, signed in afresh, confirms the phone's PIN reset; or wait until the
//	                        phone told the server the new PIN is set
//	parent-consent <version>   the binding as one allowed under that version of the consent text (family.ConsentVersion:
//	                        an older one asks again): the server holds it, the phone's family.json as that release
//	                        wrote it (version 1's kept none)
//	parent-consented <version> [ms]   wait until the server and the phone's family.json hold that version
//	key-if <key> <text> [ms]   press the key (or type the one character) if the text shows within the time, else go on
//	pick <name> [ms]        pick what is titled name as a person does, wherever the phone's apps put it: on a chooser on
//	                        top (the share sheet, the intent and link pickers) its digit 1-9, in the menu a choice row
//	                        opened beside it ↓ or ↑ to the value (ticked or not) and OK, on the main menu or a
//	                        folder its key 1-9 * 0 # (past the last key the arrows from the focus to it, and OK), on a
//	                        list in front ↓ or ↑ to its row and OK; where only the app named so takes a request, no
//	                        chooser comes and that app coming to the front is enough
//	screen-auto on|off      the screen timeout applies (scripts start with it off: their keys would wake the screen)
//	screen on|off [ms]      wait until the screen (and the renderer's panel) is on or off
//	screen-key <key>        press a key as the keypad does: with the screen off it only wakes it
//	light <pattern> [ms]    wait until the notification light shows the pattern (off, blink 200/4800 ms)
//	backlight <percent> [ms]   wait until the panel's backlight (or the simulated one) is at that level
//	keylight <percent>|off [ms]   wait until the keyboard's backlight is at that level, or off
//	lux <lux>               the simulated light sensor reads that much light (fails with a real one)
//	require-lux             skip the case unless the light sensor is the simulated one (a board without one the Shell reads)
//	accel tilt <orientation>   the simulated accelerometer reads the phone held still so (normal, left-up, right-up,
//	                        bottom-up, face-up, face-down); accel orientation <orientation> [ms]: wait until the Shell
//	                        reads it so; accel turned <quarters> [ms]: until the first photo on the front app's page is
//	                        drawn turned so; accel lifted [ms]: until lifting the phone lit the screen (again);
//	                        accel unlifted [ms]: after ms (default 1000) no lift has (accel_headless.go)
//	require-accel           skip the case unless the accelerometer is the simulated one
//	require-light           skip the case without a notification light (a board without one)
//	no-light on|off         the board has no notification light (on) or its own again (off)
//	no-prox on|off          the board has no proximity sensor (on: the 6T's, behind its DSP) or its own again (off)
//	prox near|far|none [ms]   wait until the Shell reads the proximity sensor so in the call (none: no reading;
//	                        callprox.go)
//	led torch on|off [ms]   wait until the torch's LED is lit or out: the brightness the kernel last set on the
//	                        userspace LED (the emulator), else the LED read back (torch.go)
//	require-torch           skip the case without a torch (a board without one)
//	sound-switch ring|vibrate|silent|restore   the phone's sound switch moved there, as the renderer reports it
//	                        (soundmode.go); restore: back where the renderer last said it is (nowhere without one)
//	require-sound-switch    skip the case unless the SKU has a sound switch (sku.json's sound_switch; on the developer
//	                        machine phone-shell --sku with one, shell/testdata/sku-sound-switch.json)
//	lid shut|open           a flip's lid shut or opened, as the renderer reports it (lid.go); fails on a SKU without one;
//	                        with PHONE_SELFTEST_LID (QEMU's qemu-flip) the lid's input device moved (lid_headless.go)
//	require-lid             skip the case unless the SKU has a lid (sku.json's lid; on the developer machine
//	                        phone-shell --sku with one, shell/testdata/sku-lid.json)
//	sku-outer on|off        the phone has a flip's outer display, the LS013B7DH05 memory LCD (on), or its own (off;
//	                        shell/testdata/sku-flip.json has one): the Shell lays out what it shows (outer.go)
//	outer <text> [ms] | outer-gone <text> [ms]   wait until the outer display shows text, or no longer does (the
//	                        headless one: its 144 x 168 in the text UI's cells of 8 x 16 pixels, 18 x 10)
//	outer-mode idle|ring|call|alarm|off [ms]   wait until the outer display shows that (outer.go's modes)
//	call-route speaker|earpiece [ms]   wait until the Shell has heard that audiod took the call's sound there (the
//	                        dialer shows its speaker on before it is)
//	sos countdown|calling <number>|none [ms]   wait until the power key's SOS (sos.go) shows its countdown, has the
//	                        call to number up (dialled, ringing or answered) or neither
//	buttons-only on|off     the phone's keys are its power and volume keys, no keyboard (on), or as the renderer says (off)
//	sku-touch on|off|none   the SKU's display has a touchscreen, as the OnePlus 6T's (on), none, as the developer
//	                        machine's (none: on the emulator, whose SKU has one), or as the SKU says (off)
//	soft-keypad <layout>|none [ms]   wait until the on-screen keypad (softkeypad.go) shows that layout, or none: the
//	                        full keyboard's qwerty|email|url|password, the 9-key pad's text|address|digits|phone|date;
//	                        it shows on a SKU with a touchscreen (sku-touch on), on a renderer that takes touches,
//	                        with buttons-only on
//	power-key on|off|sku    the board has a power key of its own (on), or none and the end key is the power key (off), or as
//	                        the SKU says (sku)
//	alarm-in <seconds> <label>  the clock app's alarm that far ahead on the shell's clock
//	system-sleep on|off     the phone may suspend (scripts start with it off; the developer machine gets a simulated sleep that moves the clock to the wake time)
//	slept <times> [ms]      wait until the phone has slept this often since the case began
//	awake <why> [ms]        wait until what keeps the phone from suspending is why (sleep.go's reasons: "computer using USB")
//	require-sleep           skip the case where a wake lock someone else holds keeps the kernel from suspending
//	                        (/sys/power/wake_lock: the bring-up image's phone-bringup)
//	require-wake-locks      skip the case on a kernel without user space wake locks (CONFIG_PM_WAKELOCKS) or where
//	                        this run may not take one
//	suspend-holder <name>   take the wake lock name as a vendor's daemon would, after reading the wake-up count, and
//	                        check that hal/pm names it a foreign one among what holds the kernel up and in the count's
//	                        refusal, that the count waits while it is held and comes once it is released (the step
//	                        releases it; the kernel keeps its wake-up source, inactive)
//	tap <text>              a pointer's click on the body node titled text, as the renderer reports it (require-gui)
//	cpu-charge <app-id> <ms>   count CPU time for the app as if it had used it
//	screen-use <app-id> <minutes>   count time on the screen today for the app as if it had been in front (screentime.go)
//	screen-use clear        forget the time on the screen counted so far, every app's and day's
//	bgcpu <app-id> <ms> [timeout]   wait until the app's background CPU of the last day reaches ms
//	light-blinks <n> [ms]   wait until the userspace LED has come on n times a blink period after it last did (the emulator)
//	require-uleds           skip the case unless the light is a userspace LED (the emulator)
//	require-usb             skip the case without a USB device controller (or the simulated one)
//	usb-cable on|off        plug the cable to a computer in or out (the emulator: dummy_hcd; else simulated)
//	usb-quiet [ms]          wait until the trusted computer's link counts as unused: the sharing helper's I/O counters
//	                        count (twice read since its hello) and nothing used the link within the last minute
//	factory on [<sku>] | factory off   factory mode with the runner in this process over a fake unit of a test SKU
//	                        (factory.FakeSKU; default the form factor's reference SKU), or out of it (factory_headless.go)
//	factory-result <check> pass|fail|skip|none [ms]   wait until the factory screen has that result for the check
//	factory-usb up|down     wait until the station's USB link is up (only tcp 7171 and udp 67, no trust prompt) or down
//	factory-station test auto|full <exit> | provision | remove <check>   the station's side: a test whose exit code is
//	                        exit (each check printed as PHONE-FACTORY), the provisioning, or the fake unit's hardware gone
//	factory-keys [n]        press n (or all) of the keys the factory screen's keys check still waits for
//	factory-screen <check>|home | factory-screen touch <n>   wait until the factory screen shows the check (or its
//	                        list), or the touch check with n squares touched (its pattern hides the text)
//	usb-get <path> <text>   the computer fetches path with the password the phone shows; it must contain text
//	usb-put <path> <text>   the computer copies text into path (a file in a writable folder)
//	usb-refused             the computer no longer reaches the phone
//	usb-port <port> open|closed   the computer can (or cannot) connect to that port of the phone
//	require-usb-host        skip the case without the USB host side of the phone's own cable (dummy_hcd: the emulator)
//	usb-mtp <step> ...      the computer over file transfer (MTP), usbmtp.go: storages, ls, props, get, partial, put, refused, event, windows, libmtp, kernel, gone
//	dev [!]<op> [<arg>...] [-> text]   the computer runs phone-dev <op> (devbench.go; install <example>, trust devstore, logs, reload,
//	                        restart, uninstall <app-id>, push <path> <text>, pull <path>, screenshot <name>, key <name>..., type <text>,
//	                        syslog [-u <unit>] [-n <n>], reboot [bootloader|recovery], update signed|unsigned, bugreport,
//	                        standby-report [-hours <n>]); ! wants a refusal; the output contains text
//	dev-ssh [!]<op> [<arg>...] [-> text]   the same over SSH on the cable (dropbear's dbclient; the emulator), as kario
//	                        device logs in: the developer account with the computer's key pc, which the phone allowed
//	dev-key offer <name>    the computer offers its key name (made the first time) over the cable, as kario device does
//	                        (devkey_headless.go); the phone asks with its fingerprint on the screen, or answers at once
//	dev-key answer <status> [-> text]   the phone's answer to the offer: the HTTP status (200 allowed) and its text
//	dev-keys <n>            the phone remembers n computers' keys
//	dev-login <account> <key>|- [!]<command> [-> text]   the computer logs in over the cable as the account with its key
//	                        (- none, an empty password) and runs command, $STATE the Shell's state directory; ! wants
//	                        it refused; what was said contains text
//	dev-login-hold <account> <key> | dev-login-ended [ms]   a session held open; it has ended within ms
//	tcp-listen <port> [<address>[%<link>]...]   the phone's TCP sockets listening on port are those, with the link each
//	                        is bound to (sock_diag); none listed, none
//	require-image user|development   skip the case on the other kind of image (user: phone-devssh's, make product)
//	dev-debug [-ssh] [-attach] <app-id> -> <text>   the computer opens a debugger on the app (phone-dev debug, devdebug_headless.go;
//	                        -ssh over SSH on the cable, the emulator): the Shell's answer contains text, then the app's hello;
//	                        attached, the same process, otherwise a new one
//	dev-debug-send <json> [-> text]   a request (a JSON line with an id) to the app's debugger; its answer contains text (or ok)
//	dev-debug-wait <text> [ms]   wait for an event from the app's debugger containing text
//	dev-debug-end           the computer goes: the session ends, the app is no longer debugged and runs on, the same process
//	dev-rm <path>           remove a file the computer pushed into (or the phone kept in) the developer directory; a pattern removes all it matches, one at least
//	dev-forward <phone-port> <computer-port>   the emulator's computer forwards a port to an echo service on the phone's
//	                        loopback over SSH (dbclient -L) and reads its bytes back; developer mode going off while bytes
//	                        still flow must refuse a new SSH connection and end the developer account's session
//	pkg-install <example>   sign the sample with the development store and install it without the dialog (developer mode)
//	pkg-uninstall <app-id>  uninstall it without the dialog
//	app-svc <app-id> save|new|gone [ms]   remember the app's key, push key and push token in the services (made if
//	                        none); find none of them as remembered (installed again); wait until the Shell owes the
//	                        services no forget call for it (svcforget_headless.go)
//	jscache <app-id> ready|none|used|unused|tamper|source|cache [ms]   a store TypeScript app's bytecode (jscache.go)
//	app-bench <app-id> <label> [runs]   open the app afresh runs times; print PHONE-APP-BENCH with the start to its first page
//	store-rollout <app-id> <version> <percent>   the developer moves a staged version
//	appstop <app-id>        end it if it runs and wait until it is gone (the next open starts it afresh); a process
//	                        already gone, its exit not yet in, passes only if the system's memory ended it (said)
//	appclear <app-id>       appstop, then remove its data directory, as Android's Clear storage does (the next open
//	                        starts it as installed: the chat sample's chats are in its data directory)
//	push-sealed <app-id>    the app got end-to-end encrypted push data
//	perm-state <key> <perm> <state> [ms]   wait until a grant reads state (ask granted denied);
//	                        key is an app id, "<app-id>/<mini-program>" or a web page's "<app-id>/<scheme>:<host[:port]>"
//	                        (spaces kept, {chat-port} and the others fill's expands)
//	perm-set <key> <perm> granted|denied|ask   record the user's answer without its dialog (key as perm-state's;
//	                        ask takes it away, as Ask next time in Settings does)
//	perm-grant <key> <perm>   the case runs with the permission granted: granted (by an earlier case) stays; else it is
//	                        granted as perm-set does and put back as it was at the case's end, unless the case
//	                        answered it otherwise meanwhile (fetch_headless.go)
//	require-cgroup          skip the case without per-app cgroups (developer machine)
//	require-gui             skip the case without a pixel renderer
//	gui-crash               kill the pixel renderer; the watchdog must start a new one and resend the frame
//	cgroup <app-id> <file> <value> [ms]   wait until the app's cgroup file reads value
//	mem-event <app-id> <event> <n> [ms]   wait until the app's memory.events counts the event (max, oom_kill...) at least n times
//	kernel missing|fallback <name>...|none   the start's kernel probe found exactly these protections
//	                        missing, or done another way (kernel.go); prints PHONE-KERNEL
//	kernel sysctl <key> <value>   the running kernel's sysctl key (/proc/sys) reads value; prints PHONE-KERNEL-SYSCTL
//	kernel absent <path>    the running kernel shows no such file (/proc/kcore)
//	kernel log <text>       a line of this boot's kernel log (the journal's) holds text; prints it (PHONE-KERNEL-LOG)
//	                        (kernelharden_headless.go); a read with none of the kernel's lines is read
//	                        again once (PHONE-KERNEL-LOG-AGAIN)
//	appenv <app-id> <name> <value>   the running app's environment has name=value
//	mem-low <n>             the next n memory checks read as low (the low-memory killer runs)
//	oom-score <app-id [pages]|shell|renderer|unit <name>> <min> [max]   wait until its oom_score_adj is within
//	                        min..max (8 s); unit: a system service's main process, by systemd's MainPID
//	storage-free <MB>|real  the data partition reads as MB free of 16 GB, checked now; real: read it again
//	pages-ended <n>         at least n background apps' pages were ended for low memory
//	vibrated [ms]           wait until the vibration motor is asked to run (again)
//	require-camera <kind>...   skip the case unless phone-mediad's camera is one of those kinds (libcamera:
//	                        phone-camerad's; hal: phone-camerad's on a camera provider of the HAL host; v4l2;
//	                        synthetic: none, a picture of its own)
//	camera-frames <n> [ms]  wait until the V4L2 or libcamera camera has captured at least n frames
//	camera-off [ms]         wait until no libcamera camera runs (phone-camerad stopped it)
//	camera-pattern [ms]     wait until the viewfinder on top gets the fake camera provider's pattern upright: top
//	                        quarter green, red left, blue right (camera_headless.go; the emulator's hal backend)
//	scan-code <text>|none   hold a QR code of text up to the scanner's camera (the synthetic one, a test driver's:
//	                        the emulator's vivid, or any with mediad's --test-codes), or none; it stays until changed
//	scan-tries <n> [ms]     wait until the open scan has decoded n frames
//	scan-report             print PHONE-SCAN with the camera and the decoder's tries, reads and times
//	setting <key> <value> [<text>]   change a system setting (developer_mode 1; app_data_limit 0 com.phone.browser;
//	                        location 0; lock_pin 1 raises the system's screen for a new PIN, as Settings does, and
//	                        developer_mode 1 the one for the lock-screen PIN where one is set)
//	pkg-tamper <app-id> <file>   append a byte to a file of an installed package
//	pkg-build <example> <app-id> <file> [tamper|ads]   sign share/phone/examples/<example> with the
//	                        development store into <file> in the app's data dir (tamper: then flip a byte; ads: an
//	                        app of its own, its ID ending in .ads, with one more file, ads.js, reaching a listed
//	                        advertising server, Baidu Union's)
//	require-example <example>   skip the case without share/phone/examples/<example> (left out of the build)
//	require-app <app-id>    skip the case where the phone has no such app (a product's own: every case of a part
//	                        phone-shell --extra adds begins so, ExtraParts)
//	require-no-app <app-id>...   skip the case where the phone has one of these apps (a product's own that moves what
//	                        the case holds fixed: tiles on the main menu before its folders)
//	app-log <app-id> <prefix>   wait for the app's log line starting so and print it (PHONE-APP-LOG); a Go
//	                        app's line is also compared without the time its log writes after "<app-id>: "
//	record <name> <text> [ms]   records only: wait for the next line holding text that the case added to a log in the
//	                        run directory (<name>.log: an app's by its id, a service's, the Shell's own as shell) and
//	                        has not recorded yet, and print it as it is (PHONE-SELFTEST-RECORD: <name>: <line>; the
//	                        emulator's run keeps every machine's in selftest/records.txt); what it says is never
//	                        judged, the step fails only when no such line comes; the script's own lines the Shell's
//	                        log traces do not count
//	shell-log <text>        wait for a line of the Shell's log (shell.log in the run directory) holding text and print it
//	                        (PHONE-SHELL-LOG); the script's own lines the log traces do not count
//	no-log <name> <text>    fail if a line the case added to the log of a service or an app (<name>.log in the run
//	                        directory, as phone-shell keeps phone-audiod's) holds text, or if there is no such log
//	fdstore <app-id> app|keep yes|no [ms]   wait until systemd's fd store for the Shell's service holds the app's
//	                        connection (app) or the system's copy of its own connection (keep) for its process, or none of
//	                        that kind of the app's; print PHONE-FDSTORE-HOLDS with what it holds (fdstore_headless.go)
//	mp-build <example> <host-app-id> <file> [tamper|ads]   the same for a mini-program, signed by a development
//	                        mini-program store the host is made to trust; ads: a program of its own (its ID ends in
//	                        .ads) whose app.js also reaches a listed advertising server (Baidu Union's)
//	app-file-drop <app-id> <file>   delete what pkg-build or mp-build put into the app's data dir (the store
//	                        lists its downloads/ as ready to install, and nothing on the phone deletes them)
//	widget <app-id> off     the app takes its standby line away, as its widget.set without a text does
//	store-publish <example> <version> [paid]   publish a sample app through the store backend (as its
//	                        developer, with the staff verifying the developer and approving a review); paid:
//	                        its manifest says it is sold
//	store-takedown <app-id> <reason>   the store staff take an app down (a case takes down what it publishes:
//	                        the parts after it in one Shell share the backend's catalogue; the backend never
//	                        publishes an app it took down again, so no two parts publish the same sample)
//	store-relist <app-id> <reason>   the store staff withdraw the app's takedown, which lists the version it had
//	                        again (a later case of the part that published it; it takes it down again)
//	store-products <app-id> <json>   its developer sets the app's price and in-app products (a list of licence.Product)
//	store-pay               the store backend's simulated payment service takes the payment of its last order
//	store-refund <app-id> <product>   the store staff refund the latest period of the subscription to the app's
//	                        product the phone last synced, which ends it (no subscription left behind)
//	store-phone <account> <device-id> <name>   another phone of the Kario account signed in (its device key made from
//	                        device-id, its ID that key's) syncs as the account server's assertion for it names the
//	                        account, so the store lists it as name
//	at <screen-id> [ms]     wait for a screen by id (sys.idle, sys.menu, <app-id>/<screen>); {account <user>} in it is the
//	                        ID of the account signed in as user (com.phone.settings/acct:{account alice@kario.test})
//	wait <text> [ms]        wait until the screen shows text (default 5000ms)
//	gone <text> [ms]        wait until the text disappears
//	no-toast <text> [ms]    wait the time (default 1000ms), failing if a toast with the text is up or showed since the
//	                        last input, even one gone already
//	wait-re <regexp> [ms]   wait until the screen matches (text that moves on: a play position)
//	frames <n> [ms]         wait until at least n more media frames reached the screen
//	painted [ms]            wait until the web view shows a painted page (not a single colour)
//	web-procs <n>           assert how many web processes were started since boot
//	web-ended <n>           assert how many web processes ended without the Shell asking (crashed, killed) since the
//	                        case began
//	web-video <state>       assert what the image's GStreamer and codecs and the phone give the web view's videos:
//	                        none (no plugins: make web-selftest's container), partial (some of them only),
//	                        royalty-free (the patented formats left out: yocto/kas/no-patented-codecs.yml), software
//	                        (FFmpeg decodes them, no video decoder: QEMU) or decoder (the SoC's for H.264 and HEVC)
//	video-formats           each video of the test media (require-testmedia) put in the album, probed by mediad and,
//	                        where the image decodes its picture, played a second with its sound in mediad as the
//	                        gallery's; one whose picture it leaves out refused as such (media/testmedia's Want)
//	music-formats           each sound of the test media put in Music: the library lists the formats the image
//	                        decodes and audiod plays a second of each; it leaves the others out. The first MIDI
//	                        clip (midi.mid) then rings as the ringtone picked in Settings, past its end and from its
//	                        start again
//	require-amr             skip the case unless the image lists the encoders it has (phone-codecs) or phone-amrenc is
//	                        on PATH (make amrenc)
//	amr-record              a voice note as an MMS carries it: phone-audiod's microphone's 1.5 s (mic.take) coded into
//	                        AMR-NB by phone-amrenc as the decoders run (audio/amr), then played a second by audiod as
//	                        Music plays sound; an image without the patented formats has no encoder and says so
//	                        (PHONE-AMR)
//	masked                  assert the screen's snapshot contains secure (masked) content: a secure node or page
//	sleep <ms>
//	snap <name> [busy] [toast]   write the plain screen to the snapshot dir (and compare it, snapcmp.go), once the page
//	                        in front is no longer busy (ui.Screen.Busy) and no toast is up; busy: a page that waits for
//	                        the person (a dialog), taken busy; toast: with the case's last toast since the last input,
//	                        even one gone already
//	review <package> <store.pub> <out.json> [seconds] [seed]   the store's runtime review (review_headless.go): install
//	                        the package, drive it with the keyboard robot, write what it saw, uninstall it
type Runner struct {
	// Only: run the cases whose name matches and those they go on from
	// (onlyCases), comparing the snapshots of the first only (onlyAdded),
	// skip the others (--only). only holds them for Run, by their place in
	// the script.
	Only    *regexp.Regexp
	only    map[int]bool
	C       *Core
	SnapDir string
	// Baselines, when set, holds snapshots still and compares them; a
	// difference fails the case.
	Baselines *Baselines
	snapDiffs []string
	Out       io.Writer
	// Scale multiplies every timeout (e.g. 4 under QEMU TCG emulation).
	Scale int
	// fetch: the server fetch-server started (fetch_headless.go).
	fetch *fetchSink
	// tlsURL: the server tls-server started (fetch_headless.go).
	tlsURL string
	// keep: the server keep-server started (keepalive_headless.go).
	keep keepLines
	// svcSaved: what app-svc save found the services hold of each app
	// (svcforget_headless.go).
	svcSaved map[string]appSvcIDs
	// factory: the factory mode factory on started (factory_headless.go).
	factory *factoryRun
	// GUI, when set, receives frames during the run and writes a PNG at
	// every snap step. With Watch it is Watch.G, replaced when the renderer
	// dies.
	GUI    *GUI
	Watch  *RendererWatch
	pushed time.Time
	// vibrations seen by the last "vibrated" step
	vibrations int
	// spoken: the screen reader's lines up to this one are used up ("spoken").
	spoken int
	// Cases are the results of the last Run; partFrom is where in them the
	// cases of the part running begin.
	Cases    []CaseResult
	partFrom int
	// part is the part running; parts holds what the others left in the
	// Shell, bootState what a part starts from, bootApps the apps running
	// as the run began, the only ones a part that begins after another
	// finds running (partstate.go); caseClock is the clock's offset as the
	// running case found it, caseSleeps how often the phone had slept by
	// then. partAt: when the runner went on in the part; front: the app in
	// front as takeJobs last looked.
	part      string
	parts     map[string]partState
	bootState partState
	bootApps  []string
	// looks: what the boot left in the phone and what the part running
	// found (partLeaks); leaks: what the part leaves unlike the boot,
	// which fails its last case; callsAt: the call log as the running
	// case began outside callParts; keepsClock: the case keeps the clock
	// for its part's next case (clockKept).
	looks      *partLooks
	leaks      []string
	callsAt    []string
	keepsClock bool
	caseClock  time.Duration
	caseSleeps int
	// clockAside: the clock's offset clock-machine set aside for
	// clock-back.
	clockAside *time.Duration
	partAt     time.Time
	front      *App
	// caseLog: where the Shell's log ended as the running case began (as
	// the run went on, after a restart inside a case), for failLog.
	caseLog int64
	// caseLogs: where each log in the run directory ended then (no-log,
	// record); recorded: where the running case's record steps read on
	// from, by log and text.
	caseLogs map[string]int64
	recorded map[string]int64
	// caseWebEnded: the web processes that had ended on their own then
	// (web-ended).
	caseWebEnded int
	// waitingAt: the reminders waiting as the running case began (nil: it
	// began in another Shell), smsAt the messages phone-smsd kept
	// scheduled then (-1: not known); left: those it leaves waiting
	// besides, which fail it at its end (calendar_headless.go).
	waitingAt map[string]string
	smsAt     int
	left      []string
	// a11y: the accessibility audit's problems the running case showed
	// first in this run, which fail it at its end; a11ySeen all shown so
	// far, a11yAt the screen last audited (a11yaudit_headless.go).
	a11y     []string
	a11ySeen map[string]bool
	a11yAt   a11yScreen
	// Restart execs a successor Shell that resumes the script from the file
	// it is given (phone-shell sets it; without it shell-restart cases skip).
	Restart func(resumeFile string) error
	// KillService ends one of the services phone-shell runs (its supervisor
	// starts it again); without it pushgw-kill and require-svc cases skip.
	KillService func(name string) error
	// Resume continues a script a previous Shell ran up to a shell-restart
	// or a restart of the phone.
	Resume *Resume
	// CanReboot: Config.Reboot restarts the phone in place and the script
	// goes on after the line it stood at (phone-shell, SaveResume); without
	// it require-reboot cases skip.
	CanReboot bool
	// KeepGoing, when set, is called after a failed case with a resume file
	// that goes on at the next case: it starts the phone over (the Shell,
	// its services and apps, as a restart of the phone does; phone-shell
	// --keep-going) and returns only when it cannot. Without it a run
	// stops at its first failure.
	KeepGoing func(resumeFile string) error
	// Keep, with KeepGoing, is brought up to date as each case starts:
	// the phone that starts over after a failed case starts from the state
	// as that case found it (phone-shell restores it once everything has
	// stopped), not from what the case left behind.
	Keep *StateCopy
	kept KeptStats
	// line and cur: the line running and its case (SaveResume).
	line int
	cur  string
	// theft: the anti-theft lock's account server (reset_headless.go).
	theft *theftSim
	// ResumeFile is where shell-restart and shell-crash leave the script's
	// state (default: the run directory).
	ResumeFile string
	// Base is the directory the run's run, state and persist directories
	// are in, which the Shell after a shell-crash goes on in (ResumeBase).
	Base string
	pids map[string]int
	// hotspotPass: the passphrase hotspot-pass save kept (hotspot_headless.go).
	hotspotPass string
	// ota is the simulated phone of system updates (ota sim).
	ota *otaSim
	// mmsc is the selftest's MMSC (mms_headless.go).
	mmsc *mmsSim
	// presses: the button presses asked for so far (buttons_headless.go);
	// touches: the touchscreen's gestures (touch_headless.go); plugs: the
	// USB devices plugged or pulled (usbplug_headless.go); askID names the
	// console files they are asked in (ask).
	presses, touches, plugs int
	askID                   string
	// lidSwitch: the lid's input device the lid step made (lid_headless.go).
	lidSwitch lidMover
	// toasts: the toasts shown since the script's last input (watchToasts);
	// toastsFrom: where among them the running case's begin.
	toasts     []string
	toastsFrom int
	// heard: the stream states phone-audiod reported since the script's
	// last input or audio step (watchAudio).
	heard []audio.Stream
	// sound: the phone's holds for sound in the run (watchSound).
	sound soundHolds
	// decoders: the watch decoders watch started (decoders_headless.go).
	decoders *decoderWatch
	// dbg: the debugger dev-debug opened.
	dbg *devDebugger
	// pc: the computer's keys and sessions (devkey_headless.go).
	pc *pcLogin
	// wifiBack puts back the access points wifi-sim-own took away, at the
	// case's end.
	wifiBack func()
	// smsStopped: the phone-smsd process sms-stop stopped, until sms-kill
	// or the case's end.
	smsStopped int
	// speechFault: speech-engine left the speech engine stuck or failing,
	// until the case's end.
	speechFault bool
	// speechUnit: the system's phone-audiod speech-unit reached, until the
	// case's end (speechunit_headless.go).
	speechUnit *unitSpeech
	// lockPINSet: the lock-screen PIN lock-pin set, until the case's end.
	lockPINSet string
	// fingerSet: the finger lock-finger enrolled and fingerPIN the PIN that
	// confirmed it, until the case's end.
	fingerSet int
	fingerPIN string
	// permsGranted: the grants perm-grant gave, with what they were before,
	// until the case's end.
	permsGranted []permWas
	// partSettings: Settings' values as the part running found them (the
	// run, before its first part), which settingsBack puts back
	// (casesettings_headless.go).
	partSettings *sysSettings
	// runLists: what the phone had of what a case may add (the apps, the
	// contacts, Files...) as the run began, which listsBack leaves
	// (caselists_headless.go).
	runLists map[string]map[string]string
	// btPaired: the address of the device bt-pair paired, until the case's
	// end.
	btPaired string
	// unitBack: when the last unit-hang's next process started (monotonic),
	// for unit-log.
	unitBack time.Duration
	// hung: how often unit-hang hung each unit in the run, a restart by
	// systemd each, which unit-watchdog does not count against the unit.
	hung map[string]int
	// btBridge: what bt-bridge on started, until bt-bridge off or the
	// case's end (bt_headless.go).
	btBridge *btBridge
	// sensorHal: sensor-hal's connection to the sensors HAL's bridge, until
	// the case's end (sensorhal_headless.go).
	sensorHal *sensorHal
	// audioHal: the phone-audiod audio-hal start started, until the case's
	// end (audiohal_headless.go).
	audioHal *audioHal
	// appletHostDown: nfc applet-host stop stopped the test applet host,
	// started again by nfc applet-host start or the case's end
	// (applethost_headless.go).
	appletHostDown bool
}

// holdBoot ends a compared run's boot snapshot hold: the animation lasts
// bootDuration from Run's start, and a loaded machine can spend that
// before the script's `sleep` + `snap` are done, yet the snapshot is of the
// boot. Any step but a sleep ends the hold once it is done, and so does
// the first case. A case also ends the animation itself: on a fast machine
// it would otherwise still play when a part's first case snapshots at
// once, and only the snapshots before the first case are of the boot.
func (r *Runner) holdBoot(cmd string) {
	if r.C == nil {
		return
	}
	if cmd != "sleep" {
		r.C.bootHeld = false
	}
	if strings.HasPrefix(cmd, "== ") && time.Since(r.C.booted) < bootDuration {
		r.C.booted = time.Now().Add(-bootDuration)
	}
}

// watchToasts keeps the toasts shown since the script's last input for
// wait: a toast lasts 2.5 s and can come and go while the runner is held
// up (a loaded machine), yet a person watching the screen saw it.
func (r *Runner) watchToasts(cmd string) {
	if r.C == nil {
		return
	}
	if r.C.onToast == nil {
		r.C.onToast = func(s string) { r.toasts = append(r.toasts, s) }
	}
	if slices.Contains(inputSteps, cmd) {
		r.toasts, r.toastsFrom = nil, 0
	}
}

// inputSteps are what a person does to the phone.
var inputSteps = []string{"key", "key-if", "pick", "type", "type-keyboard", "fill", "long", "chr", "button", "button-burst", "touch", "touchscreen"}

// watchAudio keeps the stream states phone-audiod reported since the
// script's last input or audio step for audio: a voice message of a second
// can start and end while the runner is held up, yet a person heard it.
func (r *Runner) watchAudio(cmd string) {
	if r.C == nil {
		return
	}
	if r.C.onAudio == nil {
		r.C.onAudio = func(s audio.Stream) { r.heard = append(r.heard, s) }
	}
	if slices.Contains(inputSteps, cmd) {
		r.heard = nil
	}
}

// soundHolds: since when the phone is held awake for sound as the runner
// last looked (zero: it is not), by what then, how often it was in the
// run, and its longest hold.
type soundHolds struct {
	at      time.Time
	by      string
	n       int
	longest time.Duration
	longBy  string
}

// watchSound writes each of the phone's holds for sound (nextSleep's
// "sound") into the Shell's log as it begins and ends, after every event
// of the loop: one that outlives its sound keeps the phone from sleeping,
// and the sleep step that finds it is often in another case.
func (r *Runner) watchSound() {
	h, at := &r.sound, r.C.audiod.held
	if at.Equal(h.at) {
		return
	}
	if !h.at.IsZero() {
		d := time.Since(h.at)
		r.C.Trace("sound: let go after %s (held by %s)", d.Round(time.Millisecond), h.by)
		if d > h.longest {
			h.longest, h.longBy = d, h.by
		}
	}
	h.at, h.by = at, ""
	if !at.IsZero() {
		h.n++
		h.by = r.C.soundStreams()
		r.C.Trace("sound: holds the phone awake (%s)", h.by)
	}
}

// soundReport is the run's holds for sound, for its result.
func (r *Runner) soundReport() string {
	h := r.sound
	if h.n == 0 {
		return "the phone was never held awake for sound"
	}
	longest, by := h.longest, h.longBy
	if d := time.Since(h.at); !h.at.IsZero() && d > longest {
		longest, by = d, h.by
	}
	s := fmt.Sprintf("the phone was held awake for sound %d times, the longest %s (%s)", h.n, longest.Round(time.Millisecond), by)
	if !h.at.IsZero() {
		s += "; held at the end by " + r.C.soundStreams()
	}
	return s
}

// audiodSays is what phone-audiod itself reports playing while the phone
// stays awake for sound: the Shell's copy of its streams may be stale.
func (r *Runner) audiodSays() string {
	if _, why := r.C.Sleeps(); why != "sound" {
		return ""
	}
	st, err := r.C.AudioState()
	if err != nil {
		return "; phone-audiod: " + err.Error()
	}
	var playing []string
	for _, s := range st {
		if s.State == ui.PlayPlaying {
			playing = append(playing, streamName(s))
		}
	}
	if len(playing) == 0 {
		return "; phone-audiod plays nothing"
	}
	return "; phone-audiod plays " + strings.Join(playing, ", ")
}

// press and typed send a key as a person would: one who reads a dialog
// before answering it (overlayArmDelay).
func (r *Runner) press(k Key) {
	if d := r.C.overlayArmLeft(); d > 0 {
		r.pump(d)
	}
	r.drawNow()
	r.dialogReady(k)
	r.C.Press(k)
}

// keyGap: a key step's presses go this far apart.
const keyGap = 40 * time.Millisecond

// burstAt is when the next press of a burst is made: gap after the one
// before (made; zero for the first), now if that is later. A person
// pressing again and again makes the presses so, however long what takes
// them (the runner, drawing each frame on a busy host) is held up.
func burstAt(made time.Time, gap time.Duration) time.Time {
	now := time.Now()
	if made.IsZero() || made.Add(gap).After(now) {
		return now
	}
	return made.Add(gap)
}

// dialogReady waits before ↑ or ↓ on a dialog, as a person reading it
// does, for a pixel renderer with "scrolled" to say how much of its body
// the frame on screen shows (dialogscroll.go): the key scrolls by that.
func (r *Runner) dialogReady(k Key) {
	g, s := r.GUI, &r.C.dialogScroll
	if g == nil || !r.C.dialogScrolls() || k.Name != KeyUp && k.Name != KeyDown || s.o == nil || r.C.topOverlay() != s.o {
		return
	}
	r.waitFor(func(string) bool { return s.laidOf >= g.frames }, 3000)
}

func (r *Runner) typed(k Key) {
	if d := r.C.overlayArmLeft(); d > 0 {
		r.pump(d)
	}
	r.drawNow()
	r.C.Key(k)
}

// keysFirst lets the keys pressed before a fill reach the app first:
// those held behind an action it has not answered yet (input.go) or for
// its first page (tomb.go). Typing would wait behind them, so the text
// goes into the field they lead to, not the one they were pressed on.
func (r *Runner) keysFirst() {
	a := r.C.fg
	end := time.Now().Add(r.C.holdMax() + time.Duration(5*max(1, r.Scale))*time.Second)
	for a != nil && (a.input.up || len(a.heldKeys) > 0) && time.Now().Before(end) {
		r.pump(10 * time.Millisecond)
	}
}

// drawNow gives the pixel renderer the screen as it is before a key or a
// tap acts on it, as a person has seen it: where a list scrolls follows
// the frames the renderer laid out.
func (r *Runner) drawNow() {
	r.pushed = time.Time{}
	r.pushGUI()
}

func (r *Runner) pump(d time.Duration) { r.pumpEach(d, nil) }

// pumpEach is pump calling each after every event.
func (r *Runner) pumpEach(d time.Duration, each func()) {
	deadline := time.After(d)
	for {
		select {
		case f := <-r.C.Events():
			f()
			r.watchSound()
			if each != nil {
				each()
			}
		case <-r.guiDone():
			r.restartGUI()
		case <-deadline:
			r.pushGUI()
			return
		}
	}
}

func (r *Runner) guiDone() <-chan struct{} {
	if r.Watch == nil {
		return nil
	}
	return r.Watch.G.Done()
}

func (r *Runner) restartGUI() {
	if err := r.Watch.Restart(); err != nil {
		fmt.Fprintln(r.Out, "PHONE-GUI-EXIT:", err)
		r.Watch, r.GUI = nil, nil
		return
	}
	r.GUI = r.Watch.G
	r.pushed = time.Time{}
	r.pushGUI()
}

func (r *Runner) pushGUI() {
	if r.GUI == nil || time.Since(r.pushed) < 100*time.Millisecond {
		return
	}
	r.pushed = time.Now()
	r.C.Render()
	_ = r.GUI.Push()
}

// computer is the computer at the other end of the USB cable doing f,
// while the shell's loop keeps running (sharing needs it).
func (r *Runner) computer(addr string, f func(do httpDo, _ dialPort, base string) error) error {
	done := make(chan error, 1)
	go func() { done <- r.C.usbComputer(addr, f) }()
	for {
		select {
		case err := <-done:
			return err
		default:
			r.pump(20 * time.Millisecond)
		}
	}
}

// usbSharing is USBSharing once a start under way has ended: shareUSB sets
// the link up off the loop, and the step after the trust's key reaches the
// computer, or finds the helper, only when sharing is on.
func (r *Runner) usbSharing() (addr, pass string) {
	end := time.Now().Add(time.Duration(max(1, r.Scale)) * (usbUpWait + 10*time.Second))
	for r.C.usb.start != nil && time.Now().Before(end) {
		r.pump(20 * time.Millisecond)
	}
	return r.C.USBSharing()
}

func (r *Runner) screen() string {
	return r.C.Render().Plain()
}

func (r *Runner) waitFor(cond func(string) bool, ms int) (string, bool) {
	end := time.Now().Add(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
	for {
		s := r.screen()
		if cond(s) {
			return s, true
		}
		if time.Now().After(end) {
			return s, false
		}
		r.pump(30 * time.Millisecond)
	}
}

var keyNames = map[string]string{
	"enter": KeyEnter, "esc": KeyEsc, "tab": KeyTab, "up": KeyUp, "down": KeyDown,
	"left": KeyLeft, "right": KeyRight, "backspace": KeyBackspace, "f2": KeyF2, "f3": KeyF3, "f4": KeyF4, "end": KeyF4, "call": KeyCall,
	"ime": KeyIME, "sym": KeySym, "volup": KeyVolUp, "voldown": KeyVolDown,
	"playpause": KeyPlayPause, "next": KeyNextTrack, "previous": KeyPrevTrack, "power": KeyPower,
	KeyFnOnce: KeyFnOnce, KeyFnLock: KeyFnLock, KeyFnOff: KeyFnOff,
	KeyShiftOnce: KeyShiftOnce, KeyShiftLock: KeyShiftLock, KeyShiftOff: KeyShiftOff,
	KeyFirst: KeyFirst, KeyLast: KeyLast, KeyPageUp: KeyPageUp, KeyPageDown: KeyPageDown, KeyDelete: KeyDelete,
	KeyCopy: KeyCopy, KeyCut: KeyCut, KeyPaste: KeyPaste, KeySelectAll: KeySelectAll, KeyUndo: KeyUndo, KeyLang: KeyLang,
	KeyA11y: KeyA11y,
}

// KeyByName is the key a renderer or a script names (enter, left, f4, call…).
func KeyByName(name string) (Key, bool) {
	n, ok := keyNames[name]
	return Named(n), ok
}

// notSelected is why --only skips a case.
const notSelected = "not selected"

// stateTrail is what an appstate step's wait went through, each process
// with its pid: an app ended and started again (by a push) is not one that
// never froze. It keeps the first and the latest, appStateSeen in all.
type stateTrail []string

const appStateSeen = 12

func (t *stateTrail) add(state string, pid int) {
	if pid != 0 {
		state = fmt.Sprintf("%s (pid %d)", state, pid)
	}
	if n := len(*t); n > 0 && (*t)[n-1] == state {
		return
	}
	if len(*t) == appStateSeen {
		*t = slices.Delete(*t, 1, 2)
	}
	*t = append(*t, state)
}

func (t stateTrail) String() string { return strings.Join(t, ", then ") }

// CaseResult is one case of a run, for the compatibility report.
type CaseResult = cts.CaseResult

// WriteJUnit writes a run's cases as a JUnit XML report (CI test views).
func WriteJUnit(path, suite string, cases []CaseResult) error {
	type failure struct {
		Message string `xml:"message,attr"`
		Text    string `xml:",chardata"`
	}
	type skipped struct {
		Message string `xml:"message,attr,omitempty"`
	}
	type testcase struct {
		Name      string   `xml:"name,attr"`
		Classname string   `xml:"classname,attr"`
		Time      float64  `xml:"time,attr"`
		Failure   *failure `xml:"failure,omitempty"`
		Skipped   *skipped `xml:"skipped,omitempty"`
	}
	type testsuite struct {
		XMLName  xml.Name   `xml:"testsuite"`
		Name     string     `xml:"name,attr"`
		Tests    int        `xml:"tests,attr"`
		Failures int        `xml:"failures,attr"`
		Skipped  int        `xml:"skipped,attr"`
		Time     float64    `xml:"time,attr"`
		Cases    []testcase `xml:"testcase"`
	}
	ts := testsuite{Name: suite, Tests: len(cases)}
	for _, c := range cases {
		tc := testcase{Name: c.Name, Classname: suite, Time: c.Seconds}
		switch c.Status {
		case "FAIL":
			tc.Failure = &failure{Message: c.Message, Text: c.Message}
			ts.Failures++
		case "SKIP":
			tc.Skipped = &skipped{Message: c.Message}
			ts.Skipped++
		}
		ts.Time += c.Seconds
		ts.Cases = append(ts.Cases, tc)
	}
	raw, err := xml.MarshalIndent(ts, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte(xml.Header), append(raw, '\n')...), 0o644)
}

// Run executes the script and reports whether every case passed; the cases
// are kept in r.Cases.
// Resume is where a script stood when the Shell restarted in place.
type Resume struct {
	Line     int                `json:"line"`
	Case     string             `json:"case"`
	Cases    []CaseResult       `json:"cases"`
	CapStats map[string]CapStat `json:"cap_stats"`
	Pids     map[string]int     `json:"pids,omitempty"` // app-pid save
	// Rebooted: the phone restarted (SaveResume); a rebooted step right
	// after Line has happened then.
	Rebooted bool `json:"rebooted,omitempty"`
	// The snapshot comparison so far; SnapDiffs fail the case at its end,
	// SnapsRecorded are those a recording run recorded.
	SnapCounts    map[string]int `json:"snap_counts,omitempty"`
	SnapDiffs     []string       `json:"snap_diffs,omitempty"`
	SnapsRecorded []string       `json:"snaps_recorded,omitempty"`
	Kept          *KeptStats     `json:"kept,omitempty"`
	// KeepServer: keep-server's helper, which a shell-restart keeps (and
	// a shell-crash, outside's).
	KeepServer *keepCarried `json:"keep_server,omitempty"`
	// Base: Runner.Base, for the Shell systemd starts after a shell-crash.
	Base string `json:"base,omitempty"`
	// Clock: the Shell's clock offset to go on with; Parts: what the
	// other parts left, Look what the boot and the part running left,
	// BootApps the apps the boot ran (partstate.go): a restart in place
	// hands the next Shell the apps running then.
	Clock    time.Duration        `json:"clock,omitempty"`
	Parts    map[string]partState `json:"parts,omitempty"`
	Look     *partLooks           `json:"look,omitempty"`
	BootApps []string             `json:"boot_apps,omitempty"`
	// Hung: Runner.hung, the restarts unit-hang caused so far.
	Hung map[string]int `json:"hung,omitempty"`
	// LockPIN: the PIN lock-pin set in the running case (lockPINSet).
	LockPIN string `json:"lock_pin,omitempty"`
	// PartSettings: Settings' values as the part running found them
	// (partSettings).
	PartSettings *sysSettings `json:"part_settings,omitempty"`
	// RunLists: what the phone had of what a case may add as the run began
	// (runLists).
	RunLists map[string]map[string]string `json:"run_lists,omitempty"`
}

// ResumeBase is the directory a script that crashed (shell-crash) ran
// in, as its resume file says: the Shell systemd starts goes on there, as
// a phone's goes on with its state.
func ResumeBase(path string) string {
	raw, err := os.ReadFile(path)
	var res Resume
	if err != nil || json.Unmarshal(raw, &res) != nil {
		return ""
	}
	return res.Base
}

// KeptStats is what keeping the state at the cases' starts has cost so far
// (Runner.Keep), reported at the end.
type KeptStats struct {
	Cases int           `json:"cases"`
	Took  time.Duration `json:"took"`
	Max   time.Duration `json:"max"`
	Bytes int64         `json:"bytes"`
}

// resume is where the script stands, for the Shell that goes on with it.
func (r *Runner) resume(res Resume) Resume {
	res = r.withSnaps(res)
	res.Clock, res.Parts, res.Look, res.BootApps, res.Hung = r.C.clockSkew, r.parts, r.looks, r.bootApps, r.hung
	res.LockPIN, res.PartSettings, res.RunLists = r.lockPINSet, r.partSettings, r.runLists
	if r.kept.Cases > 0 {
		k := r.kept
		res.Kept = &k
	}
	return res
}

// SaveResume leaves where the script stands for the Shell that starts over
// in place when the phone restarts (a factory reset): it goes on after the
// line running now, in the same case.
func (r *Runner) SaveResume() (string, error) {
	path := r.ResumeFile
	if path == "" {
		path = filepath.Join(r.C.cfg.RunDir, "selftest-resume.json")
	}
	raw, _ := json.Marshal(r.resume(Resume{Line: r.line, Case: r.cur, Cases: r.Cases, CapStats: r.C.CapStats(), Pids: r.pids, Rebooted: true}))
	return path, os.WriteFile(path, raw, 0o600)
}

// LoadResume reads what a previous Shell left for its successor.
func LoadResume(path string) (*Resume, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var res Resume
	if err := json.Unmarshal(raw, &res); err != nil {
		return &res, err
	}
	if k := res.KeepServer; k != nil && k.Path == "" {
		// What this Shell starts must not hold the helper's control.
		syscall.CloseOnExec(k.FD)
	}
	return &res, nil
}

func (r *Runner) Run(script string) bool {
	type result struct {
		name string
		ok   bool
		dur  time.Duration
	}
	var results []result
	r.Cases = nil
	r.only = nil
	if r.Only != nil {
		var added []string
		r.only, added = onlyCases(script, r.Only)
		if len(added) > 0 && r.Resume == nil {
			fmt.Fprintf(r.Out, "--only also runs the cases the selected ones go on from (require-previous): %s\n", strings.Join(added, ", "))
		}
	}
	r.part, r.parts, r.partAt, r.front = "", nil, time.Now(), r.C.fg
	r.waitingAt, r.smsAt, r.left = nil, -1, nil
	r.a11y, r.a11ySeen, r.a11yAt = nil, map[string]bool{}, a11yScreen{}
	r.C.holdScale = r.Scale
	if r.C.webNames == nil {
		r.C.webNames = r.webTestNames()
	}
	// With the simulated radios (a developer's machine) the move from an
	// old phone listens on a free port: other selftests on the machine may
	// hold 47800, the old phone takes the port from the pairing code, and
	// only a phone's firewall needs the real one.
	if _, sim := r.C.wifi.(*simWifi); sim {
		r.C.sw.anyPort = true
	}
	cur, t0, failed, skipping := "(setup)", time.Now(), false, false
	why := ""
	// covers: the capabilities the case says it calls (a skipped case's
	// count as skipped in the compatibility report, not as never called).
	var covers []string
	from := 0
	differed := false
	// afterReboot: the restart came during the step at the resume line,
	// so a rebooted step next is done.
	afterReboot := r.Resume != nil && r.Resume.Rebooted
	// kept: Keep holds the running case's start (a restart inside a case
	// goes on after it).
	kept := r.Resume != nil && r.Resume.Case != "(setup)"
	if r.Resume != nil {
		from, cur, r.Cases, r.pids, r.parts = r.Resume.Line, r.Resume.Case, r.Resume.Cases, r.Resume.Pids, r.Resume.Parts
		r.looks, r.hung, r.lockPINSet = r.Resume.Look, r.Resume.Hung, r.Resume.LockPIN
		if r.Resume.Kept != nil {
			r.kept = *r.Resume.Kept
		}
		if k := r.Resume.KeepServer; k != nil {
			if kept, err := k.take(r.Scale); err != nil {
				fmt.Fprintf(r.Out, "keep-server: %v\n", err)
			} else {
				r.keep = kept
			}
		}
		r.C.AddCapStats(r.Resume.CapStats)
		if b := r.Baselines; b != nil {
			for k, n := range r.Resume.SnapCounts {
				b.counts[k] += n
			}
			r.snapDiffs = r.Resume.SnapDiffs
			if len(r.Resume.SnapsRecorded) > 0 {
				b.recorded = map[string]bool{}
			}
			for _, k := range r.Resume.SnapsRecorded {
				b.recorded[k] = true
			}
		}
		for _, c := range r.Cases {
			if c.Status != "SKIP" {
				results = append(results, result{c.Name, c.Status == "PASS", 0})
			}
			// The run went on past it: its snapshots differed.
			differed = differed || c.Status == "FAIL"
		}
	}
	finish := func(ok bool) {
		// A case that ran through but fails at its end prints the screen it
		// ended on, before what follows puts back what it changed.
		ends := ok && (len(r.snapDiffs) > 0 || len(r.left) > 0 || len(r.a11y) > 0 || len(r.leaks) > 0)
		var screen string
		var front []string
		if ends {
			screen, front = r.screen(), r.C.FrontStart()
		}
		r.devDebugDrop()
		r.devLoginDrop()
		r.wifiSimBack()
		r.smsGoOn()
		r.speechEngineEnd()
		r.speechUnitEnd()
		r.btBridgeEnd()
		r.sensorHalEnd()
		r.audioHalEnd()
		r.appletHostEnd()
		r.firstClockEnd()
		r.fetchTrustEnd()
		r.setupEnd()
		r.lockFingerEnd()
		r.lockPINEnd()
		r.btPairEnd()
		r.permGrantEnd()
		if !ok {
			r.settingsBack("the case did not run to its end")
			if r.Keep == nil {
				r.listsBack("the case did not run to its end")
			}
		}
		if len(r.snapDiffs) > 0 {
			if ok {
				why = snapsDiffer + ": " + strings.Join(r.snapDiffs, ", ")
			}
			ok, differed, r.snapDiffs = false, true, nil
		}
		if len(r.left) > 0 {
			if ok {
				why = leavesWaiting + ": " + strings.Join(r.left, ", ")
			}
			ok, differed, r.left = false, true, nil
		}
		if len(r.a11y) > 0 {
			if ok {
				why = a11yFails + ": " + strings.Join(r.a11y, "; ")
			}
			ok, differed, r.a11y = false, true, nil
		}
		if len(r.leaks) > 0 {
			if ok {
				why = endsUnlikeBoot + ": " + strings.Join(r.leaks, "; ")
			}
			ok, differed, r.leaks = false, true, nil
		}
		status := "PASS"
		switch {
		case skipping:
			status = "SKIP"
		case !ok:
			status = "FAIL"
		}
		if !skipping {
			results = append(results, result{cur, ok, time.Since(t0)})
		}
		// A requirement met leaves its text in why.
		if status == "PASS" {
			why = ""
		}
		res := CaseResult{Name: cur, Status: status, Seconds: math.Round(time.Since(t0).Seconds()*10) / 10, Message: why}
		if skipping {
			res.Covers = covers
		}
		r.Cases = append(r.Cases, res)
		fmt.Fprintf(r.Out, "%s  %s  (%.1fs)\n", status, cur, time.Since(t0).Seconds())
		if skipping && why != "" && why != notSelected {
			fmt.Fprintf(r.Out, "  %s\n", why)
		}
		if ends && status == "FAIL" {
			fmt.Fprintf(r.Out, "  %s\n", why)
			r.failTrail(screen, front)
		}
	}
	// leave: the part running ends (the script goes on to another part,
	// or ends); what it leaves unlike a fresh boot (partLeaks) fails its
	// last case that ran. With --only the cases that put it back may be
	// among those left out. Settings' values go back as the part found
	// them either way (settingsBack), and what it added goes (listsBack).
	leave := func(ending bool) {
		r.caseCalls(false, cur)
		leaks := r.partLeaks(ending)
		for _, l := range leaks {
			fmt.Fprintf(r.Out, "  %s\n", l)
		}
		switch {
		case len(leaks) == 0:
		case r.Only != nil:
			fmt.Fprintf(r.Out, "  (no failure with --only: the cases that put it back may be among those left out)\n")
		case !skipping && cur != "(setup)":
			r.leaks = leaks
		default:
			for i := len(r.Cases) - 1; i >= r.partFrom; i-- {
				if c := &r.Cases[i]; c.Status != "SKIP" {
					if c.Status == "PASS" {
						c.Status, c.Message = "FAIL", endsUnlikeBoot+": "+strings.Join(leaks, "; ")
					}
					results[len(results)-1].ok, differed = false, true
					fmt.Fprintf(r.Out, "  %q, the part's last case that ran, fails: it %s\n", c.Name, endsUnlikeBoot)
					break
				}
			}
		}
		why := "the script ends"
		if r.part != "" {
			why = "#part " + r.part + " ends"
			r.listsBack(why)
		}
		r.settingsBack(why)
	}
	if r.Resume == nil {
		r.C.RestartBoot()
		r.C.bootHeld = r.Baselines != nil
		if r.Baselines != nil {
			r.Baselines.begin(r)
		}
	}
	// The screen stays on unless a case turns its timeout on (screen-auto):
	// a script's keys would otherwise be spent waking it.
	r.C.SetScreenAuto(false)
	r.C.SetSleep(false)
	r.C.SetEndKeyPicker(false)
	r.C.SetKernelWarnings(false)
	// A developer machine's memory is not the phone's: other work shares it
	// and its pressure would have the low-memory killer end the apps a case
	// waits on. mem-low and mem-tight stand in for it (mem-fill and
	// mem-press need root and the Shell's delegated group).
	if os.Geteuid() != 0 {
		r.C.SimulatedMemoryOnly()
	}
	r.bootState = r.partState()
	r.bootState.Skew = 0
	r.bootApps = r.appsRunning()
	found := r.C.settings.clone()
	if r.Resume != nil {
		r.C.setClockSkew(r.Resume.Clock)
		r.bootApps = r.Resume.BootApps
		if s := r.Resume.PartSettings; s != nil {
			found = s.clone()
		}
	}
	r.partFound(found)
	if r.Resume != nil && r.Resume.RunLists != nil {
		r.runLists = r.Resume.RunLists
	} else {
		r.runLists = r.runFound()
	}
	r.caseClock, r.caseLog, r.caseLogs = r.C.clockSkew, r.shellLogEnd(), r.logEnds()
	r.pump(200 * time.Millisecond)
	sc := bufio.NewScanner(strings.NewReader(script))
	lineNo := 0
	// begun counts the cases so far, those before a resume's line too:
	// r.Cases has one result for each, in order.
	begun := 0
	r.partFrom = 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, partMark):
			name := strings.TrimSpace(strings.TrimPrefix(line, partMark))
			if lineNo > from && name != r.part && r.part != "" {
				leave(false)
			}
			r.partFrom = begun
			if lineNo > from {
				r.enterPart(name)
			} else {
				r.part = name
			}
		case strings.HasPrefix(line, "== "):
			begun++
		}
		if lineNo <= from {
			continue
		}
		if strings.HasPrefix(line, clockKept) {
			r.keepsClock = true
		}
		if name, ok := strings.CutPrefix(line, partAgain); ok && r.Only != nil {
			why := "#part " + strings.TrimSpace(name) + " left for other parts"
			r.listsBack(why)
			r.settingsBack(why)
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "== ") {
			r.holdBoot(line)
			if cur != "(setup)" {
				r.left = r.leftWaiting(skipping)
				finish(true)
			}
			r.caseCalls(true, cur)
			r.keepsClock = false
			cur, t0, skipping, why, kept, covers = strings.TrimPrefix(line, "== "), time.Now(), false, "", false, nil
			r.caseClock, r.waitingAt, r.smsAt = r.C.clockSkew, r.C.waiting(), -1
			r.caseSleeps, _ = r.C.Sleeps()
			r.caseLog, r.caseLogs, r.recorded = r.shellLogEnd(), r.logEnds(), nil
			r.caseWebEnded = r.C.WebProcsEnded()
			r.toastsFrom = len(r.toasts)
			r.C.cellEnds = nil
			// --only: the cases asked for and those they go on from; the
			// others are skipped (a case may need what an earlier one
			// left behind).
			if r.Only != nil && !r.only[begun] {
				skipping, why = true, notSelected
			} else {
				r.smsAt = r.C.smsScheduled()
			}
			continue
		}
		if caps, ok := strings.CutPrefix(line, "covers "); ok {
			covers = append(covers, strings.Fields(caps)...)
			continue
		}
		if skipping {
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		if strings.HasPrefix(cmd, "require-") {
			why = "needs " + strings.TrimPrefix(cmd, "require-") + " " + arg
		}
		if cmd == "require-app" {
			skipping = skipping || r.C.AppByID(arg) == nil
			continue
		}
		if cmd == "require-no-app" {
			for _, id := range strings.Fields(arg) {
				if r.C.AppByID(id) != nil {
					skipping, why = true, "needs no app "+id+": this phone has it"
					break
				}
			}
			continue
		}
		// A sample's package source (pkg-build), which the build may leave
		// out (examples/imgproc without a C compiler).
		if cmd == "require-example" {
			_, err := os.Stat(r.C.exampleDir(arg))
			skipping = skipping || err != nil
			continue
		}
		if cmd == "require-gnss" {
			skipping = skipping || !slices.Contains(strings.Fields(arg), r.C.gnssKind())
			continue
		}
		if cmd == "require-previous" {
			if prev, ok := r.lastRan(); ok && !ranThrough(prev) {
				skipping, why = true, previousFailed+": "+prev.Name
				if prev.Status == "SKIP" && !strings.HasPrefix(prev.Message, previousFailed) {
					why += " (" + prev.Message + ")"
				}
			}
			continue
		}
		// The finger step touches the simulated sensor only: a board's own
		// one, or none, cannot be touched by a script.
		if cmd == "require-fingerprint" {
			r.waitFor(func(string) bool { return r.C.lock.heard }, 3000)
			switch s := r.C.lock.st.Sensor; s {
			case fingerprint.SimName:
			case "":
				skipping, why = true, "needs the simulated fingerprint sensor: this board has no sensor the system can use"
			default:
				skipping, why = true, "needs the simulated fingerprint sensor: this board's is "+s
			}
			continue
		}
		if cmd == "require-lux" {
			skipping = skipping || !r.C.screen.alsSim
			continue
		}
		if cmd == "require-accel" {
			skipping = skipping || r.C.accel.sim == nil
			continue
		}
		if cmd == "require-kernel" {
			for _, p := range strings.Fields(arg) {
				if miss, ok := r.C.kernel.Missing[p]; ok && !skipping {
					skipping, why = true, "needs kernel "+p+": "+miss
				}
			}
			continue
		}
		// What another system's kernel lacks (this root mounted in that
		// system) is reported, and says nothing of the image's.
		if cmd == "require-own-kernel" {
			if k := r.C.kernel; k.Foreign != "" && !skipping {
				var lacks []string
				for _, name := range slices.Sorted(maps.Keys(k.Missing)) {
					lacks = append(lacks, name+" ("+k.Missing[name]+")")
				}
				skipping, why = true, fmt.Sprintf("needs the image's own kernel: Linux %s is %s; it lacks %s; done another way: %s",
					k.Release, k.Foreign, firstNonEmpty(strings.Join(lacks, ", "), "nothing"),
					firstNonEmpty(strings.Join(slices.Sorted(maps.Keys(k.Fallback)), ", "), "nothing"))
			}
			continue
		}
		if cmd == "require-linux" {
			if w := linuxOutside(r.C.kernel.Release, arg); w != "" && !skipping {
				skipping, why = true, w
			}
			continue
		}
		if cmd == "require-netloc" {
			skipping = skipping || r.C.netlocKind() != strings.TrimSpace(arg)
			continue
		}
		if cmd == "require-nfc" {
			r.waitFor(func(string) bool { return r.C.HasNFC() }, 3000)
			skipping = skipping || !r.C.HasNFC()
			continue
		}
		if cmd == "require-display" {
			r.waitFor(func(string) bool { return r.C.HasDisplay() }, 3000)
			skipping = skipping || !r.C.HasDisplay()
			continue
		}
		if cmd == "require-push" {
			r.waitFor(func(string) bool { return r.C.HasPush() }, 3000)
			skipping = skipping || !r.C.HasPush()
			continue
		}
		if cmd == "require-audio" {
			r.waitFor(func(string) bool { return r.C.HasAudio() }, 3000)
			skipping = skipping || !r.C.HasAudio()
			continue
		}
		if cmd == "require-sim-outputs" {
			skipping = skipping || !r.simOutputs()
			continue
		}
		if cmd == "require-sim-speech" {
			r.waitFor(func(string) bool { return r.C.HasAudio() }, 3000)
			engine := strings.TrimSpace(arg)
			skipping = skipping || !r.C.HasAudio() || r.speechEngine("", engine) != nil || r.speechEngine("", "") != nil
			continue
		}
		if cmd == "require-tel" {
			r.waitFor(func(string) bool { return r.C.HasTelephony() }, 3000)
			skipping = skipping || !r.C.HasTelephony()
			continue
		}
		if cmd == "require-sms" {
			r.waitFor(func(string) bool { return r.C.HasSMS() }, 3000)
			skipping = skipping || !r.C.HasSMS()
			continue
		}
		if cmd == "require-video" {
			// mediad has read the sample video (it has a decoder): one whose
			// tries ended is asked again, and the wait takes in a try mediad
			// answers late. A skip says why: a run whose video cases all
			// skipped left video.open uncalled, and nothing said so.
			r.C.probeVideos()
			r.waitFor(func(string) bool { return r.C.CanPlayVideo() || !r.C.probingVideos() }, videoWait)
			if !r.C.CanPlayVideo() && !skipping {
				skipping, why = true, "needs video: "+r.C.videoOff()
			}
			continue
		}
		if cmd == "require-sandbox" {
			skipping = skipping || !r.C.Sandboxed()
			continue
		}
		if cmd == "require-ffmpeg" {
			_, err := exec.LookPath("ffmpeg")
			skipping = skipping || err != nil
			continue
		}
		if cmd == "require-amr" {
			_, listed := codecs.ImageEncoders()
			_, err := exec.LookPath(amr.Program)
			skipping = skipping || (!listed && err != nil)
			continue
		}
		if cmd == "require-test-ca" {
			if err := sandbox.AllowsTestCA(); err != nil && !skipping {
				skipping, why = true, "needs a test CA: "+err.Error()
			}
			continue
		}
		if cmd == "require-cgroup" {
			if r.C.cg == nil && !skipping {
				why = "no per-app cgroups: " + r.C.cgOff
			}
			skipping = skipping || r.C.cg == nil
			continue
		}
		// require-svc <service>: the run's supervisor can end it (svc-kill).
		if cmd == "require-svc" {
			skipping = skipping || !r.canKillService(strings.TrimSpace(arg))
			continue
		}
		if cmd == "require-pushgw-cluster" {
			gws, _ := r.C.PushGateways()
			skipping = skipping || len(gws) < 2 || r.KillService == nil
			continue
		}
		if cmd == "require-webview" {
			short := r.C.webMemoryShort()
			if short != "" && r.C.HasWebView() && !skipping {
				why = "no web pages: " + short
			}
			skipping = skipping || !r.C.HasWebView() || short != ""
			continue
		}
		if cmd == "require-browser" {
			b := r.C.appByID(appBrowser)
			if b != nil && r.C.browserHeld(b) && !skipping {
				why = "no browser: " + r.C.browserHeldText()
			}
			skipping = skipping || b == nil || r.C.browserHeld(b)
			continue
		}
		if cmd == "require-web-video" {
			st, _ := webVideoState(webGstDir, imagePatented(), findWebDecoder("/dev"))
			skipping = skipping || !slices.Contains(strings.Fields(arg), st)
			continue
		}
		if cmd == "require-testmedia" {
			clips, err := testmedia.Read(testmedia.GuestDir)
			if (err != nil || len(clips) == 0) && !skipping {
				why = "no test media in " + testmedia.GuestDir + " (make testmedia, yocto/qemu-selftest.sh)"
			}
			skipping = skipping || err != nil || len(clips) == 0
			continue
		}
		if cmd == "require-netfw" {
			skipping = skipping || r.C.traffic == nil
			continue
		}
		if cmd == "require-camera" {
			kind, _, _ := strings.Cut(r.C.MediaInfo()["camera"].(string), ":")
			skipping = skipping || !slices.Contains(strings.Fields(arg), kind)
			continue
		}
		if cmd == "require-gui" {
			skipping = skipping || r.Watch == nil
			continue
		}
		if cmd == "require-store" {
			skipping = skipping || r.C.appEnvValue(ui.EnvStoreServer) == ""
			continue
		}
		if cmd == "require-usb" {
			skipping = skipping || !r.C.HasUSB()
			continue
		}
		if cmd == "require-usb-host" {
			skipping = skipping || !strings.HasPrefix(r.C.usb.udc, "dummy_udc")
			continue
		}
		if cmd == "require-image" {
			_, err := os.Stat(devSSHUnitFile)
			skipping = skipping || strings.TrimSpace(arg) != map[bool]string{true: "user", false: "development"}[err == nil]
			continue
		}
		if cmd == "require-light" {
			skipping = skipping || r.C.Light() == ""
			continue
		}
		if cmd == "require-uleds" {
			skipping = skipping || r.C.screen.uled == nil
			continue
		}
		if cmd == "require-torch" {
			skipping = skipping || !r.C.HasTorch()
			continue
		}
		// A case still being made to pass: it runs only where the variable
		// is set.
		if cmd == "require-env" {
			skipping = skipping || os.Getenv(strings.TrimSpace(arg)) == ""
			continue
		}
		if cmd == "require-button" {
			skipping = skipping || !slices.Contains(strings.Fields(os.Getenv(ButtonsEnv)), strings.TrimSpace(arg))
			continue
		}
		if cmd == "require-touch" {
			skipping = skipping || r.Watch == nil || r.GUI == nil || !r.GUI.info.Has("touch")
			continue
		}
		if cmd == "require-no-touch" {
			skipping = skipping || r.C.touchable()
			continue
		}
		if cmd == "require-drag" {
			skipping = skipping || r.Watch == nil || r.GUI == nil || !r.GUI.info.Has("drag")
			continue
		}
		// A frame at least that many logical pixels high: under the
		// on-screen keypad a shorter one has no body left.
		if cmd == "require-tall" {
			n, err := strconv.Atoi(strings.TrimSpace(arg))
			if _, h := r.touchSize(); err != nil {
				skipping, why = true, fmt.Sprintf("require-tall %q: not a number of logical pixels", arg)
			} else if h < float64(n) && !skipping {
				skipping, why = true, fmt.Sprintf("needs a frame %d logical pixels high, this one is %.0f", n, h)
			}
			continue
		}
		if cmd == "require-touchscreen" {
			skipping = skipping || os.Getenv(TouchEnv) == "" || !r.C.cfg.SKU.Touch
			continue
		}
		if cmd == "require-sku-touch" {
			if id := r.C.cfg.SKU.ID; id != "" && !r.C.cfg.SKU.Touch && !skipping {
				skipping, why = true, fmt.Sprintf("the SKU %s has no touchscreen", id)
			}
			continue
		}
		if cmd == "require-usb-plug" {
			skipping = skipping || os.Getenv(USBPlugEnv) == "" || !r.C.usb.host.on
			continue
		}
		if cmd == "require-sound-switch" {
			skipping = skipping || r.C.cfg.SKU.SoundSwitch == ""
			continue
		}
		if cmd == "require-lid" {
			skipping = skipping || r.C.cfg.SKU.Lid == ""
			continue
		}
		if cmd == "require-radios" {
			skipping = skipping || r.C.wifi == nil || r.C.bt == nil
			continue
		}
		if cmd == "require-bt" {
			skipping = skipping || r.C.bt == nil || radioName(r.C.bt) != strings.TrimSpace(arg)
			continue
		}
		if cmd == "require-wifi" {
			skipping = skipping || r.C.wifi == nil || radioName(r.C.wifi) != strings.TrimSpace(arg)
			continue
		}
		if cmd == "require-bt-audio" {
			if _, err := os.Stat(bluealsaUnit); (r.C.bt == nil || radioName(r.C.bt) != "bluez" || err != nil) && !skipping {
				skipping, why = true, "needs bt-audio: BlueZ and bluealsa (yocto/kas/no-bluetooth-audio.yml leaves it out)"
			}
			continue
		}
		if cmd == "require-bt-peer" {
			if off := r.C.btPeerOff(); off != "" && !skipping {
				skipping, why = true, "needs bt-peer: "+off
			}
			continue
		}
		if cmd == "require-vpn" {
			if v := &r.C.vpn; !slices.Contains(strings.Fields(arg), v.kind) {
				skipping, why = true, "needs vpn "+strings.TrimSpace(arg)+": the VPN here is "+firstNonEmpty(v.kind, "none ("+v.none+")")
			}
			continue
		}
		if cmd == "require-mobile-route" {
			if off := r.C.mobileRouteOff(); off != "" {
				skipping, why = true, "needs mobile-route: "+off
			}
			continue
		}
		if cmd == "require-sleep" {
			if off := r.C.sleepOff(); off != "" && !skipping {
				skipping, why = true, "needs sleep: "+off
			}
			continue
		}
		if cmd == "require-wake-locks" {
			if off := wakeLocksOff(); off != "" && !skipping {
				skipping, why = true, "needs wake-locks: "+off
			}
			continue
		}
		if cmd == "require-systemd" {
			if off := systemdOff(); off != "" {
				skipping, why = true, "needs systemd: "+off
			}
			continue
		}
		if cmd == "require-wifi-ap" {
			// iwd may not have the emulator's second radio yet.
			off := r.C.wifiAPOff()
			if _, iwd := r.C.wifi.(*iwdRadio); iwd && off != "" {
				r.waitFor(func(string) bool { off = r.C.wifiAPOff(); return off == "" }, 3000)
			}
			if off != "" {
				skipping, why = true, "needs wifi-ap: "+off
			}
			continue
		}
		if cmd == "require-first-clock" {
			if off := r.C.firstClockOff(); off != "" && !skipping {
				skipping, why = true, "needs first-clock: "+off
			}
			continue
		}
		if cmd == "require-vpn-peer" {
			skipping = skipping || !r.C.canVPNPeer()
			continue
		}
		if cmd == "require-direct-route" {
			if off := r.C.directRouteOff(); off != "" && !skipping {
				skipping, why = true, "needs direct-route: "+off
			}
			continue
		}
		if cmd == "require-cell-net" {
			skipping = skipping || !r.C.canCellNet()
			continue
		}
		if cmd == "require-hotspot" {
			skipping = skipping || r.C.hotspotKind() != strings.TrimSpace(arg)
			continue
		}
		if cmd == "require-metered-ap" {
			_, sim := r.C.wifi.(*simWifi)
			skipping = skipping || !sim
			continue
		}
		if cmd == "require-eap-ap" || cmd == "require-psk-ap" {
			can := false
			switch w := r.C.wifi.(type) {
			case *simWifi:
				can = strings.TrimSpace(arg) != "hostapd"
			case *iwdRadio:
				can = w.canEAP()
			}
			skipping = skipping || !can
			continue
		}
		if cmd == "require-restart" {
			skipping = skipping || r.Restart == nil
			continue
		}
		if cmd == "require-reboot" {
			skipping = skipping || !r.CanReboot
			continue
		}
		// The anti-theft lock keeps its record there; go test's stacks
		// have none.
		if cmd == "require-persist" {
			skipping = skipping || r.C.cfg.PersistDir == ""
			continue
		}
		// A phone's image (its board's sku.json), not a developer machine.
		if cmd == "require-device" {
			skipping = skipping || r.C.cfg.SKU.ID == ""
			continue
		}
		// A partition named frp the system's phone-oemunlock works on (the
		// emulator's is a disk of its own, yocto/qemu-frp.py).
		if cmd == "require-frp" {
			if off := r.frpOff(); off != "" && !skipping {
				skipping, why = true, "needs frp: "+off
			}
			continue
		}
		// A developer machine: on a phone, the emulator too, the power
		// menu's Power off powers it off.
		if cmd == "require-dev-machine" {
			skipping = skipping || r.C.cfg.SKU.ID != ""
			continue
		}
		if cmd == "require-key-names" {
			names := map[bool]string{true: "phone", false: "pc"}[r.C.ownKeyboard()]
			switch want := strings.TrimSpace(arg); {
			case want != "pc" && want != "phone":
				skipping, why = true, fmt.Sprintf("require-key-names %q: pc or phone", arg)
			case want != names && !skipping:
				skipping, why = true, fmt.Sprintf("needs key-names %s: the keys here have the %s names", want, names)
			}
			continue
		}
		if cmd == "require-hal-host" {
			if off := halHostOff(); off != "" && !skipping {
				skipping, why = true, "needs hal-host: "+off
			}
			continue
		}
		if cmd == "require-applet-host" {
			if off := appletHostOff(); off != "" && !skipping {
				skipping, why = true, "needs applet-host: "+off
			}
			continue
		}
		if cmd == "require-hal-radio" {
			if off := r.halRadioOff(); off != "" && !skipping {
				skipping, why = true, "needs hal-radio: "+off
			}
			continue
		}
		if cmd == "require-hal-sensors" {
			if off := halSensorsOff(); off != "" && !skipping {
				skipping, why = true, "needs hal-sensors: "+off
			}
			continue
		}
		if cmd == "require-hal-audio" {
			if off := r.halAudioOff(); off != "" && !skipping {
				skipping, why = true, "needs hal-audio: "+off
			}
			continue
		}
		if cmd == "require-tee" {
			if off := teeOff(); off != "" && !skipping {
				skipping, why = true, "needs tee: "+off
			}
			continue
		}
		if cmd == "require-crypt" {
			if off := r.cryptOff(); off != "" && !skipping {
				skipping, why = true, "needs crypt: "+off
			}
			continue
		}
		if cmd == "require-fdstore" {
			skipping = skipping || !r.C.fdstore || r.ResumeFile == ""
			continue
		}
		if r.Keep != nil && !kept && cur != "(setup)" {
			kept = true
			r.keepState()
		}
		if cmd == "shell-restart" || cmd == "shell-crash" {
			// The next Shell continues after this line, inside this case:
			// an in-place restart, or (shell-crash) the one systemd starts
			// with the connections from its fd store.
			path := r.ResumeFile
			if path == "" {
				path = filepath.Join(r.C.cfg.RunDir, "selftest-resume.json")
			}
			res := Resume{Line: lineNo, Case: cur, Cases: r.Cases, CapStats: r.C.CapStats(), Pids: r.pids}
			if cmd == "shell-crash" {
				res.Base = r.Base
			}
			var err error
			res.KeepServer, err = r.keepCarry(cmd == "shell-crash")
			if err == nil {
				raw, _ := json.Marshal(r.resume(res))
				err = os.WriteFile(path, raw, 0o600)
			}
			if err == nil && cmd == "shell-crash" {
				fmt.Fprintf(r.Out, "  line %d: shell-crash: exiting without cleanup\n", lineNo)
				os.Exit(3)
			}
			if err == nil {
				if r.Restart == nil {
					err = errors.New("no in-place restart here")
				} else {
					err = r.Restart(path)
				}
			}
			screen, front := r.screen(), r.C.FrontStart()
			finish(false)
			fmt.Fprintf(r.Out, "  line %d: %s: %v\n", lineNo, line, err)
			r.failTrail(screen, front)
			failed = true
			break
		}
		r.C.Trace("script %d: %s", lineNo, line)
		r.line, r.cur = lineNo, cur
		if afterReboot {
			afterReboot = false
			if cmd == "rebooted" {
				continue
			}
		}
		switch cmd {
		case "key", "key-if", "pick", "type", "type-keyboard", "fill", "long", "snap":
			// A script's input comes from someone looking at the screen.
			r.C.Wake("script")
		}
		if err := r.step(cmd, arg); err != nil {
			why = fmt.Sprintf("line %d: %s: %v", lineNo, line, err)
			// The screen the step failed on: finish puts back what the case
			// changed (the setup wizard goes, standby comes).
			screen, front := r.screen(), r.C.FrontStart()
			finish(false)
			fmt.Fprintf(r.Out, "  line %d: %s: %v\n", lineNo, line, err)
			r.failTrail(screen, front)
			failed = true
			break
		}
		r.a11yCheck()
		r.takeJobs()
	}
	if failed && r.KeepGoing != nil {
		for next := lineNo + 1; sc.Scan(); next++ {
			if strings.HasPrefix(strings.TrimSpace(sc.Text()), "== ") {
				fmt.Fprintf(r.Out, "  keep going: %v\n", r.keepGoing(next-1))
				break
			}
		}
	}
	if !failed && cur != "(setup)" {
		r.left = r.leftWaiting(skipping)
		leave(true)
		finish(true)
	}
	r.settingsRecordEnd()
	uncompared := false
	if r.Baselines != nil {
		uncompared = !r.Baselines.end(r, script)
	}
	pass := 0
	for _, x := range results {
		if x.ok {
			pass++
		}
	}
	verdict := "PASS"
	if failed || differed || uncompared {
		verdict = "FAIL"
	}
	for _, c := range r.Cases {
		if c.Status == "FAIL" {
			fmt.Fprintf(r.Out, "PHONE-SELFTEST-FAILED: %s\n", strings.TrimSuffix(c.Name+": "+c.Message, ": "))
		}
	}
	if k := r.kept; k.Cases > 0 {
		fmt.Fprintf(r.Out, "PHONE-SELFTEST-KEPT: the state at %d case starts, %s each on average, %s at most, %d bytes copied\n",
			k.Cases, (k.Took / time.Duration(k.Cases)).Round(time.Microsecond), k.Max.Round(time.Microsecond), k.Bytes)
	}
	if r.C != nil {
		fmt.Fprintf(r.Out, "PHONE-SELFTEST-SOUND: %s\n", r.soundReport())
	}
	fmt.Fprintf(r.Out, "PHONE-SELFTEST-RESULT: %s (%d/%d cases)\n", verdict, pass, len(results))
	return !failed && !differed && !uncompared
}

// snapsDiffer begins the message of a case that ran through but whose
// snapshots differ from the baselines.
const snapsDiffer = "snapshots differ from the baselines"

// leavesWaiting begins the message of a case that ran through but leaves
// an alarm, a scheduled notification or a scheduled message waiting that
// was not there as it began: it comes due in whatever case runs then,
// another part's in a serial run.
const leavesWaiting = "leaves reminders waiting"

// a11yFails begins the message of a case that ran through but showed a
// screen the accessibility audit finds fault with (a11yProblems).
const a11yFails = "accessibility audit"

// endsUnlikeBoot begins the message of a case that ran through but is
// the last of its part to run, which leaves the phone unlike a fresh boot
// (partLeaks): the parts after it in one Shell see it, a part on a stack
// of its own does not.
const endsUnlikeBoot = "ends its part unlike a fresh boot"

// previousFailed begins the message of a case skipped by require-previous.
const previousFailed = "needs the case before it, which did not pass"

// partMark begins a part of the script: its cases go on from the boot and
// the cases above them in the part, never from another part's.
const partMark = "#part "

// lastRan is the last case of this part that ran before this one, or was
// skipped for the one before it (require-previous): the cases skipped for
// the environment or --only in between do not count. With none, it is the
// last case of the part skipped for the environment: this one would go on
// from a case that did not run.
func (r *Runner) lastRan() (CaseResult, bool) {
	var skipped *CaseResult
	for _, c := range slices.Backward(r.Cases[min(r.partFrom, len(r.Cases)):]) {
		if c.Status != "SKIP" || strings.HasPrefix(c.Message, previousFailed) {
			return c, true
		}
		if skipped == nil && c.Message != notSelected {
			skipped = &c
		}
	}
	if skipped != nil {
		return *skipped, true
	}
	return CaseResult{}, false
}

// onlyCases are the cases --only runs, by their place in the script (1 for
// the first): those only matches and, for one that says require-previous,
// the cases of its part before it, back to one that neither goes on from
// the case before nor may be skipped for the environment (lastRan looks
// past those). added names the ones only does not match. Run alone, a case
// going on from another failed at its first wait: the chat sample's
// message menu case waits for the menu of the message the case before it
// sends.
func onlyCases(script string, only *regexp.Regexp) (run map[int]bool, added []string) {
	type scriptCase struct {
		name            string
		part            int
		previous, needs bool
	}
	var cases []scriptCase
	part := 0
	for _, l := range strings.Split(script, "\n") {
		l = strings.TrimSpace(l)
		cmd, _, _ := strings.Cut(l, " ")
		switch {
		case strings.HasPrefix(l, partMark):
			part++
		case strings.HasPrefix(l, "== "):
			cases = append(cases, scriptCase{name: strings.TrimPrefix(l, "== "), part: part})
		case len(cases) == 0 || cases[len(cases)-1].part != part:
		case cmd == "require-previous":
			cases[len(cases)-1].previous = true
		case strings.HasPrefix(cmd, "require-"):
			cases[len(cases)-1].needs = true
		}
	}
	run = map[int]bool{}
	for i, c := range cases {
		if !only.MatchString(c.name) {
			continue
		}
		run[i+1] = true
		for j := i - 1; c.previous && j >= 0 && cases[j].part == c.part; j-- {
			run[j+1] = true
			if !cases[j].previous && !cases[j].needs {
				break
			}
		}
	}
	for i, c := range cases {
		if run[i+1] && !only.MatchString(c.name) {
			added = append(added, strconv.Quote(c.name))
		}
	}
	return run, added
}

// onlyAdded: the case running is one --only runs only because a case it
// selects goes on from it (onlyCases). It goes on from what the cases
// above it left, as in the whole script, but its screens may also show
// what the cases --only leaves out left (the pinyin input case's chat
// holds the transfer #part chat's first stretch makes): its snapshots
// are not compared; the whole run compares them.
func (r *Runner) onlyAdded() bool {
	return r.Only != nil && r.cur != "(setup)" && !r.Only.MatchString(r.cur)
}

// ranThrough: the case did all its steps (it passed, or only its
// snapshots differ or it leaves reminders waiting).
func ranThrough(c CaseResult) bool {
	return c.Status == "PASS" || c.Status == "FAIL" && (strings.HasPrefix(c.Message, snapsDiffer) || strings.HasPrefix(c.Message, leavesWaiting) ||
		strings.HasPrefix(c.Message, a11yFails) || strings.HasPrefix(c.Message, endsUnlikeBoot))
}

// unlock enters the PIN on the lock screen, as a person would, if the phone
// is locked with one: a phone with a PIN starts locked (a restart, or the
// start over after a failed case), and keystored lets a fingerprint unlock
// only once the PIN has been entered since it started.
func (r *Runner) unlock(pin string) error {
	r.waitFor(func(string) bool { return r.C.lock.heard }, 3000)
	if !r.C.secureLocked() {
		return nil
	}
	pad := func(string) bool {
		if n := len(r.C.overlays); n > 0 {
			_, ok := r.C.overlays[n-1].(*lockPadOverlay)
			return ok
		}
		return false
	}
	if !pad("") {
		r.press(Named(KeyEnter))
	}
	if _, ok := r.waitFor(pad, 3000); !ok {
		return errors.New("the lock screen's PIN pad did not open")
	}
	for _, ch := range pin {
		r.typed(Runes(string(ch)))
		r.pump(10 * time.Millisecond)
	}
	r.press(Named(KeyEnter))
	if _, ok := r.waitFor(func(string) bool { return !r.C.Locked() }, 5000); !ok {
		return fmt.Errorf("the PIN %s did not unlock the phone", pin)
	}
	return nil
}

// keepState brings Keep up to date at a case's start. A copy that failed
// is not restored (Restore finds no whole copy).
func (r *Runner) keepState() {
	st, err := r.Keep.Save()
	if err != nil {
		fmt.Fprintf(r.Out, "  keep going: the state at the case's start was not kept: %v\n", err)
		return
	}
	r.kept.Cases++
	r.kept.Took += st.Took
	r.kept.Max = max(r.kept.Max, st.Took)
	r.kept.Bytes += st.Bytes
	r.C.Trace("state kept: %s", st)
}

// keepGoing hands the run to a phone started over, which goes on after
// line (the end of the failed case) with the cases, the capabilities
// called and the snapshots compared so far.
func (r *Runner) keepGoing(line int) error {
	path := r.ResumeFile
	if path == "" {
		path = filepath.Join(r.C.cfg.RunDir, "selftest-resume.json")
	}
	res := r.resume(Resume{Line: line, Case: "(setup)", Cases: r.Cases, CapStats: r.C.CapStats(), Pids: r.pids})
	res.Clock = r.caseClock
	raw, _ := json.Marshal(res)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "PHONE-SELFTEST-KEEP-GOING: the phone starts over for the case at line %d\n", line+1)
	return r.KeepGoing(path)
}

// wifiSimBack puts back what wifi-sim-own took out of range: the cases
// after it, a run that stops at a failure too, may use those networks.
func (r *Runner) wifiSimBack() {
	if back := r.wifiBack; back != nil {
		r.wifiBack = nil
		back()
	}
}

// speechEngine has phone-audiod's speech service speak with engine ("" the
// simulated one, pico) and its simulated engine go wrong as fault
// (tts.Fault; "" not at all). The Shell asks for the engine only as it
// connects to audiod, so it takes in the one switched to here
// (settings.get's speech).
func (r *Runner) speechEngine(fault, engine string) error {
	var st tts.State
	if err := r.C.audioRPC(svc.SpeechSim, map[string]string{"fault": fault, "engine": engine}, &st); err != nil {
		return err
	}
	r.C.heardVoice(st)
	r.speechFault = fault != "" || engine != ""
	return nil
}

// speechEngineEnd takes away the fault, or Pico, a case left on the speech
// service: the cases after it, a run that stops at a failure too, need the
// simulated voice, which says every language.
func (r *Runner) speechEngineEnd() {
	if r.speechFault {
		fmt.Fprintf(r.Out, "  speech-engine: its fault taken away at the end of the case: %v\n", r.speechEngine("", ""))
	}
}

// speechSay has phone-audiod's speech service say text in lang at once
// and waits for its voice to end in the mixer having played sound.
func (r *Runner) speechSay(lang, text string) error {
	r.heard = nil
	var st tts.State
	if err := r.C.audioRPC(svc.SpeechSay, map[string]any{"text": text, "lang": lang, "interrupt": true}, &st); err != nil {
		return fmt.Errorf("speech-say %s %q: %w", lang, text, err)
	}
	played := func(s audio.Stream) bool {
		return s.App == "system" && s.Name == "speech" && s.State == ui.PlayEnded && s.HeardMS > 0
	}
	var voice audio.Stream
	if _, ok := r.waitFor(func(string) bool {
		i := slices.IndexFunc(r.heard, played)
		if i >= 0 {
			voice = r.heard[i]
		}
		return i >= 0
	}, 15000); !ok {
		return fmt.Errorf("speech-say %s %q: %s took the line, but no voice of it ended having played sound (streams reported: %+v)", lang, text, st.Engine, r.heard)
	}
	fmt.Fprintf(r.Out, "PHONE-SPEECH %s %q: %s, %d ms of sound played (stream %s)\n", lang, text, st.Engine, voice.HeardMS, voice.ID)
	return nil
}

// smsGoOn lets the phone-smsd a case stopped and did not kill go on: the
// cases after it, a run that stops at a failure too, need it.
func (r *Runner) smsGoOn() {
	if pid := r.smsStopped; pid != 0 {
		r.smsStopped = 0
		err := syscall.Kill(pid, syscall.SIGCONT)
		fmt.Fprintf(r.Out, "  sms-stop: phone-smsd %d let go on at the end of the case: %v\n", pid, err)
	}
}

// failTrail is what every failed case prints after why it failed: the
// screen it failed on and front (how far the app in front without a page
// has got), both taken before the case's end put back what it changed;
// the app processes; the Shell's log since the case began.
func (r *Runner) failTrail(screen string, front []string) {
	fmt.Fprintf(r.Out, "  screen:\n%s", indent(screen))
	fmt.Fprintf(r.Out, "  processes:\n")
	for _, l := range slices.Concat(front, r.C.ProcReport()) {
		fmt.Fprintf(r.Out, "    %s\n", l)
	}
	if l, err := r.failLog(r.caseLog); err != nil {
		fmt.Fprintf(r.Out, "  shell log: none (%v)\n", err)
	} else {
		fmt.Fprintf(r.Out, "  shell log:\n    %s\n", strings.Join(l, "\n    "))
	}
}

// failLog is the Shell's log as a failed case prints it, what the Shell
// did meanwhile (a join's answers from iwd among it): the lines logged
// since from, where the log ended as the case began. Of more than
// failLogHead+failLogTail lines the first failLogHead and the last
// failLogTail, with the count left out between; to fewer than failLogLines
// the lines before the case are added up to that many. Each line is cut at
// failLogRunes. The error says why there is none.
const (
	failLogLines = 40
	failLogHead  = 20
	failLogTail  = 80
	failLogRunes = 300
	// failLogRead: the most read of the case's lines, from their end.
	failLogRead = 1 << 20
)

func (r *Runner) failLog(from int64) ([]string, error) {
	f, err := os.Open(r.shellLog())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if from > size {
		from = 0
	}
	read := func(at, end int64) []string {
		raw := make([]byte, end-at)
		n, _ := f.ReadAt(raw, at)
		raw = raw[:n]
		if at > 0 && at != from {
			_, raw, _ = bytes.Cut(raw, []byte("\n"))
		}
		if s := strings.TrimRight(string(raw), "\n"); s != "" {
			return strings.Split(s, "\n")
		}
		return nil
	}
	at := max(from, size-failLogRead)
	lines := read(at, size)
	switch n := len(lines); {
	case n > failLogHead+failLogTail:
		gap := fmt.Sprintf("… %d lines …", n-failLogHead-failLogTail)
		if at > from {
			gap = fmt.Sprintf("… %d lines, and before them all but the case's last %d bytes …", n-failLogHead-failLogTail, failLogRead)
		}
		lines = slices.Concat(lines[:failLogHead], []string{gap}, lines[n-failLogTail:])
	case n < failLogLines:
		before := read(max(0, from-16<<10), from)
		lines = append(before[max(0, len(before)-(failLogLines-n)):], lines...)
	}
	var out []string
	for _, l := range lines {
		if kept, more := cutRunes(l, failLogRunes); more {
			l = kept + "…"
		}
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no line", r.shellLog())
	}
	return out, nil
}

func indent(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString("  | " + l + "\n")
	}
	return b.String()
}

// untimedLogLine is a line of the app's log without the date and time a Go
// app's log writes after the prefix sdk.New gives it ("<app-id>: ").
func untimedLogLine(id, line string) string {
	const stamp = "2006/01/02 15:04:05 "
	rest, ok := strings.CutPrefix(line, id+": ")
	if !ok || len(rest) < len(stamp) {
		return line
	}
	if _, err := time.Parse(stamp, rest[:len(stamp)]); err != nil {
		return line
	}
	return id + ": " + rest[len(stamp):]
}

// logEnds is where each log in the run directory ends now.
func (r *Runner) logEnds() map[string]int64 {
	paths, _ := filepath.Glob(filepath.Join(r.C.cfg.RunDir, "*.log"))
	ends := make(map[string]int64, len(paths))
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			ends[filepath.Base(p)] = st.Size()
		}
	}
	return ends
}

// noLog fails if a line the running case added to the log of a service
// or an app of this run (<name>.log in the run directory) holds text. A
// log that is not there fails too: nothing would be checked.
func (r *Runner) noLog(name, text string) error {
	if name == "" || text == "" {
		return errors.New("no-log <service|app-id> <text>")
	}
	file := filepath.Base(name) + ".log"
	raw, err := os.ReadFile(filepath.Join(r.C.cfg.RunDir, file))
	if err != nil {
		return fmt.Errorf("no log of %s: %w", name, err)
	}
	if from := r.caseLogs[file]; from <= int64(len(raw)) {
		raw = raw[from:]
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.Contains(l, text) {
			return fmt.Errorf("%s logged %q in this case: %s", name, text, l)
		}
	}
	return nil
}

// recordMark begins the line a record step prints.
const recordMark = "PHONE-SELFTEST-RECORD: "

// record is the record step: the next whole line holding text that the
// running case added to <name>.log in the run directory, after the one
// the case's last record of that text took; printed as it is, nothing in
// it judged.
func (r *Runner) record(arg string) error {
	arg, ms := lastNum(strings.TrimSpace(arg), 5000)
	name, text, _ := strings.Cut(arg, " ")
	if text = strings.TrimSpace(text); name == "" || text == "" {
		return errors.New("record <app-id|service|shell> <text> [ms]")
	}
	file := filepath.Base(name) + ".log"
	key := file + "\n" + text
	from, ok := r.recorded[key]
	if !ok {
		from = r.caseLogs[file]
	}
	var found string
	if _, ok := r.waitFor(func(string) bool {
		raw, _ := os.ReadFile(filepath.Join(r.C.cfg.RunDir, file))
		if from > int64(len(raw)) {
			return false
		}
		at := from
		for _, l := range strings.SplitAfter(string(raw[from:]), "\n") {
			if !strings.HasSuffix(l, "\n") {
				break
			}
			at += int64(len(l))
			l = strings.TrimSuffix(l, "\n")
			if strings.Contains(l, text) && (file != "shell.log" || !scriptTrace.MatchString(l)) {
				found, from = l, at
				return true
			}
		}
		return false
	}, ms); !ok {
		return fmt.Errorf("no line holding %q added to %s in this case after those recorded", text, file)
	}
	if r.recorded == nil {
		r.recorded = map[string]int64{}
	}
	r.recorded[key] = from
	fmt.Fprintf(r.Out, "%s%s: %s\n", recordMark, name, found)
	return nil
}

// lastNum splits a trailing integer argument off, e.g. "<contact name> 3000".
func lastNum(arg string, def int) (string, int) {
	if i := strings.LastIndex(arg, " "); i > 0 {
		if n, err := strconv.Atoi(arg[i+1:]); err == nil {
			return arg[:i], n
		}
	}
	return arg, def
}

// pick picks the tile, row or value titled name as a person does (the
// pick step).
func (r *Runner) pick(arg string) error {
	name, ms := lastNum(strings.TrimSpace(arg), 8000)
	var p picked
	r.waitFor(func(string) bool {
		p = pickOn(r.C, name)
		return p.key != "" || p.arrows || p.front || slices.Contains(p.titles, name)
	}, ms)
	switch {
	case p.front:
		return nil
	case p.arrows:
		for _, k := range p.keys {
			r.press(Named(k))
			r.pump(40 * time.Millisecond)
		}
		moved := strings.Join(p.keys, " ")
		if moved == "" {
			moved = "no arrow"
		}
		if p.at(r.C) != name {
			return fmt.Errorf("%s on %s did not reach %s", moved, p.where, name)
		}
		r.C.Trace("pick %s: %s and OK on %s", name, moved, p.where)
		r.press(Named(KeyEnter))
	case p.key != "":
		r.C.Trace("pick %s: key %s on %s", name, p.key, p.where)
		r.typed(Runes(p.key))
	case slices.Contains(p.titles, name):
		return fmt.Errorf("no key reaches %s on %s (%s)", name, p.where, strings.Join(p.titles, ", "))
	default:
		return fmt.Errorf("nothing titled %s on %s (%s)", name, p.where, strings.Join(p.titles, ", "))
	}
	r.pump(40 * time.Millisecond)
	return nil
}

// picked is what pickOn found for a name on what is in front.
type picked struct {
	// where: the chooser's heading, the choice row's menu or the screen's
	// ID; titles: what is there to pick.
	where  string
	titles []string
	// key: the tile's key, a chooser's digit or the menu grid's; none past
	// the last.
	key string
	// arrows: a list's row, a menu tile past the last key or a value in
	// a choice row's menu, which keys (arrows, maybe none) move the focus
	// onto before OK.
	arrows bool
	keys   []string
	// front: no chooser came, the app named so is in front.
	front bool
	// menu: the choice row's menu the value is in.
	menu *menuOverlay
}

// at is what OK picks now where p was found: the value the choice row's
// menu is on while it is on top, else the focused row of the page on top.
func (p picked) at(c *Core) string {
	if p.menu != nil {
		if vis := p.menu.visible(); c.topOverlay() == p.menu && p.menu.sel < len(vis) {
			return choiceValue(vis[p.menu.sel])
		}
		return ""
	}
	if v := c.current().top(); v != nil && v.focused() != nil {
		return nodeLabel(v.focused())
	}
	return ""
}

// choiceValue is a choice row's value as its menu lists it, without the
// tick of the one in force (actionLabel).
func choiceValue(e menuEntry) string {
	return strings.TrimPrefix(e.label, actionLabel(ui.Action{Checked: true}))
}

// pickOn finds the first tile, row or value titled name: on a chooser or
// a choice row's menu on top, on the menu grid or a folder in front, or
// else on the list in front (its focusable rows) unless the app in front
// is the one named so.
func pickOn(c *Core, name string) (p picked) {
	switch o := c.topOverlay().(type) {
	case *shareOverlay:
		p.where = o.heading()
		for i, t := range o.targets {
			if p.key == "" && t.M.Name == name && i < 9 {
				p.key = strconv.Itoa(i + 1)
			}
			p.titles = append(p.titles, t.M.Name)
		}
		return p
	case *menuOverlay:
		if o.anchor == "" {
			break
		}
		p.where, p.menu = fmt.Sprintf("the menu of %s on %s", o.title, c.ScreenID()), o
		at := -1
		for i, e := range o.visible() {
			if at < 0 && choiceValue(e) == name {
				at = i
			}
			p.titles = append(p.titles, choiceValue(e))
		}
		if at >= 0 {
			k := KeyDown
			if at < o.sel {
				k = KeyUp
			}
			p.arrows, p.keys = true, slices.Repeat([]string{k}, max(at-o.sel, o.sel-at))
		}
		return p
	}
	a := c.current()
	p.where = c.ScreenID()
	if !a.system && a.M.Name == name {
		p.front = true
		return p
	}
	v := a.top()
	if v == nil {
		return p
	}
	if a.system && menuGrid(v) {
		at := -1
		for j := range v.S.Body {
			if t := &v.S.Body[j]; isTile(t) {
				i := len(p.titles)
				if at < 0 && t.Title == name {
					at = j
					if i < len(menuGridKeys) {
						p.key = menuGridKeys[i : i+1]
					}
				}
				p.titles = append(p.titles, t.Title)
			}
		}
		if at >= 0 && p.key == "" && inGrid(v) {
			start, end := tileRun(v.S.Body, v.indexOf(v.focus))
			if start <= at && at < end {
				p.arrows, p.keys = true, gridKeys(v.indexOf(v.focus)-start, at-start, v.S.Columns)
			}
		}
		return p
	}
	focus, at := -1, -1
	for i, j := range v.focusables() {
		n := &v.S.Body[j]
		if n.ID == v.focus {
			focus = i
		}
		if at < 0 && nodeLabel(n) == name {
			at = i
		}
		p.titles = append(p.titles, nodeLabel(n))
	}
	if focus >= 0 && at >= 0 {
		k := KeyDown
		if at < focus {
			k = KeyUp
		}
		p.arrows, p.keys = true, slices.Repeat([]string{k}, max(at-focus, focus-at))
	}
	return p
}

// gridKeys are the arrow keys that move a grid's focus from tile from to
// tile to (moveInGrid): going down, along the row first (a row with one
// below it is full); otherwise up first, then along the row.
func gridKeys(from, to, cols int) []string {
	var keys []string
	along := func() {
		k, n := KeyRight, to%cols-from%cols
		if n < 0 {
			k, n = KeyLeft, -n
		}
		keys = append(keys, slices.Repeat([]string{k}, n)...)
	}
	rows := to/cols - from/cols
	if rows > 0 {
		along()
		return append(keys, slices.Repeat([]string{KeyDown}, rows)...)
	}
	keys = slices.Repeat([]string{KeyUp}, -rows)
	along()
	return keys
}

// onlyNum is the timeout of a step that takes no other argument
// ("painted 30000"): lastNum leaves a lone number to a wait's text.
func onlyNum(arg string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil {
		return n
	}
	return def
}

// wifiSeen is what the phone's Wi-Fi shows, for a step that failed on it.
func wifiSeen(w wifiRadio) string {
	st, err := w.state()
	switch {
	case err != nil:
		return "Wi-Fi: " + err.Error()
	case !st.Enabled:
		return "Wi-Fi off"
	}
	names := make([]string, 0, len(st.Networks))
	for _, n := range st.Networks {
		names = append(names, n.SSID)
	}
	return fmt.Sprintf("Wi-Fi on, %s, networks %q", st.State, names)
}

// cutIn is one try of wifi-join-cut-in: the station sets out for held,
// and once the kernel authenticates with held's access point the Shell
// joins ssid; given: the kernel gave that authentication up for the join.
// An attempt for held that ended first (or no authentication in time)
// leaves a join that interrupts nothing.
func (r *Runner) cutIn(w *iwdRadio, held, ssid, pass string, try, ms int) (given bool, l wifiLink, err error) {
	kernel, err := w.klog()
	if err != nil {
		return false, l, fmt.Errorf("the kernel's log: %v", err)
	}
	defer kernel.Close()
	first, err := w.setOutHeld(held, ssid, pass)
	if err != nil {
		return false, l, err
	}
	var seen []string
	var out, authing, answered bool
	for end := time.Now().Add(time.Duration(10000*max(1, r.Scale)) * time.Millisecond); !answered && !(out && authing); time.Sleep(5 * time.Millisecond) {
		lines := kernel.next()
		seen = append(seen, lines...)
		authing = kernelAuthing(authing, lines)
		out = out || w.settingOut(held)
		select {
		case err := <-first:
			if !out {
				return false, l, fmt.Errorf("iwd answered %s before the station set out for %q (%s)", iwdSaid(err), held, wifiSeen(w))
			}
			answered = true
		default:
		}
		if time.Now().After(end) {
			if !out {
				return false, l, fmt.Errorf("the station did not set out for %q (%s)", held, wifiSeen(w))
			}
			break
		}
	}
	cut := w.connect(ssid, ui.WifiArgs{SSID: ssid, Passphrase: pass})
	_ = w.holdAP(false)
	if !answered {
		<-first
	}
	given = slices.ContainsFunc(append(seen, kernel.next()...), wifiAuthCut.MatchString)
	if cut != nil {
		return given, l, fmt.Errorf("joining %q (try %d): %v (an authentication given up: %v; %s)", ssid, try, cut, given, wifiSeen(w))
	}
	if _, ok := r.waitFor(func(string) bool { l, _ = w.link(); return l.ssid == ssid && l.addr != "" }, ms); !ok {
		return given, l, fmt.Errorf("on %q with address %q, want %q with an address (try %d; %s)", l.ssid, l.addr, ssid, try, wifiSeen(w))
	}
	return given, l, nil
}

// fingerAskMs is how long the finger step waits for the sensor to wait for
// a finger (scaled); only a touch nothing asks for waits it out.
const fingerAskMs = 1500

func (r *Runner) step(cmd, arg string) error {
	r.watchToasts(cmd)
	r.watchAudio(cmd)
	defer r.holdBoot(cmd)
	switch cmd {
	case "key-if":
		// key-if <key> <text> [ms]: press the key if the text shows within
		// the time (a dialog only some devices raise), else go on.
		name, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
		text, ms := lastNum(rest, 3000)
		k, ok := keyNames[name]
		if !ok && utf8.RuneCountInString(name) != 1 {
			return fmt.Errorf("unknown key %q", name)
		}
		if _, shown := r.waitFor(func(s string) bool { return strings.Contains(s, strings.TrimSpace(text)) }, ms); shown {
			if ok {
				r.press(Named(k))
			} else {
				r.typed(Runes(name))
			}
			r.pump(40 * time.Millisecond)
		}
	case "pick":
		return r.pick(arg)
	case "screen-auto":
		r.C.SetScreenAuto(strings.TrimSpace(arg) == "on")
	case "cpu-charge":
		id, ms := lastNum(strings.TrimSpace(arg), 0)
		r.C.ChargeCPU(strings.TrimSpace(id), time.Duration(ms)*time.Millisecond)
	case "screen-use":
		if strings.TrimSpace(arg) == "clear" {
			r.C.ClearScreenTime()
			break
		}
		id, m := lastNum(strings.TrimSpace(arg), 0)
		r.C.ChargeScreenTime(strings.TrimSpace(id), time.Duration(m)*time.Minute)
	case "bgcpu":
		// bgcpu <app-id> <ms> [timeout ms]: wait until the app's background CPU of the day reaches ms.
		f := strings.Fields(arg)
		if len(f) < 2 {
			return errors.New("bgcpu <app-id> <ms> [timeout ms]")
		}
		want, _ := strconv.Atoi(f[1])
		ms := 10000
		if len(f) > 2 {
			ms, _ = strconv.Atoi(f[2])
		}
		got := func() time.Duration {
			for _, u := range r.C.CPUUsage() {
				if u.ID == f[0] {
					return u.Background
				}
			}
			return 0
		}
		if _, ok := r.waitFor(func(string) bool { return got() >= time.Duration(want)*time.Millisecond }, ms); !ok {
			return fmt.Errorf("%s used %s in the background, not %d ms", f[0], got(), want)
		}
	case "no-light":
		r.C.SetLightPresent(strings.TrimSpace(arg) != "on")
	case "no-prox":
		r.C.SetProximityPresent(strings.TrimSpace(arg) != "on")
	case "prox":
		want, ms := lastNum(strings.TrimSpace(arg), 5000)
		words := map[proximity]string{proxUnknown: "none", proxNear: "near", proxFar: "far"}
		if want != "none" && want != "near" && want != "far" {
			return errors.New("prox near|far|none [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return words[r.C.callTouch.prox] == want }, ms); !ok {
			return fmt.Errorf("the proximity sensor reads %s, want %s", words[r.C.callTouch.prox], want)
		}
	case "sound-switch":
		return r.C.SetSoundSwitch(strings.TrimSpace(arg))
	case "lid":
		switch a := strings.TrimSpace(arg); a {
		case "shut", "open":
			return r.lid(a == "shut")
		}
		return errors.New("lid shut|open")
	case "sku-outer":
		switch a := strings.TrimSpace(arg); a {
		case "on", "off":
			r.C.SetOuterSKU(a == "on")
		default:
			return errors.New("sku-outer on|off")
		}
	case "outer", "outer-gone":
		text, ms := lastNum(strings.TrimSpace(arg), 5000)
		text = strings.TrimSpace(text)
		shown := ""
		if _, ok := r.waitFor(func(string) bool {
			can := r.C.RenderOuter()
			if can == nil {
				shown = "(the phone has no outer display that holds its picture)\n"
				return false
			}
			shown = can.Plain()
			return strings.Contains(shown, text) == (cmd == "outer")
		}, ms); !ok {
			if cmd == "outer" {
				return fmt.Errorf("the outer display does not show %q:\n%s", text, shown)
			}
			return fmt.Errorf("the outer display still shows %q:\n%s", text, shown)
		}
	case "sos":
		// sos countdown|calling <number>|none [ms]: waits for the SOS's state.
		f := strings.Fields(arg)
		n := map[bool]int{true: 2, false: 1}[len(f) > 0 && f[0] == "calling"]
		if len(f) < n || len(f) > n+1 {
			return errors.New("sos countdown|calling <number>|none [ms]")
		}
		want, ms := strings.Join(f[:n], " "), 5000
		if len(f) > n {
			var err error
			if ms, err = strconv.Atoi(f[n]); err != nil {
				return errors.New("sos countdown|calling <number>|none [ms]")
			}
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.sosStage() == want }, ms); !ok {
			return fmt.Errorf("the SOS is at %q, not %q", r.C.sosStage(), want)
		}
	case "call-route":
		want, ms := lastNum(strings.TrimSpace(arg), 5000)
		want = strings.TrimSpace(want)
		if _, ok := r.waitFor(func(string) bool { return r.C.callTouch.route == want }, ms); !ok {
			return fmt.Errorf("the Shell has the call's sound on %q, not %q", r.C.callTouch.route, want)
		}
	case "outer-mode":
		want, ms := lastNum(strings.TrimSpace(arg), 5000)
		want = strings.TrimSpace(want)
		got := ""
		if _, ok := r.waitFor(func(string) bool {
			if f := r.C.outer.shown; f != nil {
				got = f.Mode
			}
			return got == want
		}, ms); !ok {
			return fmt.Errorf("the outer display is in mode %q, not %q", got, want)
		}
	case "buttons-only":
		r.C.SetButtonsOnly(strings.TrimSpace(arg) == "on")
	case "sku-touch":
		switch a := strings.TrimSpace(arg); a {
		case "on", "off":
			r.C.SetTouchSKU(a == "on")
		case "none":
			r.C.SetNoTouchSKU()
		default:
			return errors.New("sku-touch on|off|none")
		}
	case "soft-keypad":
		f := strings.Fields(arg)
		ms := 3000
		if len(f) > 1 {
			ms, _ = strconv.Atoi(f[1])
		}
		if len(f) == 0 {
			return fmt.Errorf("usage: soft-keypad qwerty|email|url|password|text|address|digits|phone|date|none [ms]")
		}
		want := strings.TrimPrefix(f[0], "none")
		got := ""
		if _, ok := r.waitFor(func(string) bool { got = r.C.keypadLayout(); return got == want }, ms); !ok {
			return fmt.Errorf("the on-screen keypad is %q, want %q", got, want)
		}
	case "power-key":
		switch a := strings.TrimSpace(arg); a {
		case "on", "off":
			r.C.SetPowerKey(a == "on")
		case "sku":
			r.C.SetPowerKey(r.C.cfg.SKU.PowerKey)
		default:
			return fmt.Errorf("power-key on|off|sku")
		}
	case "alarm-in":
		secs, label, _ := strings.Cut(strings.TrimSpace(arg), " ")
		n, err := strconv.Atoi(secs)
		if err != nil {
			return fmt.Errorf("alarm-in <seconds> <label>")
		}
		if err := r.C.AlarmIn(time.Duration(n)*time.Second, label); err != nil {
			return err
		}
	case "system-sleep":
		r.C.SetSleep(strings.TrimSpace(arg) == "on")
	case "suspend-holder":
		return r.suspendHolder(arg)
	case "slept":
		n, ms := lastNum(strings.TrimSpace(arg), 5000)
		want, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return fmt.Errorf("slept <times> [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { got, _ := r.C.Sleeps(); return got-r.caseSleeps >= want }, ms); !ok {
			got, _ := r.C.Sleeps()
			return fmt.Errorf("slept %d times in this case, not %d (awake: %s)%s", got-r.caseSleeps, want, r.C.AwakeDetail(), r.audiodSays())
		}
	case "awake":
		want, ms := lastNum(strings.TrimSpace(arg), 5000)
		want = strings.TrimSpace(want)
		if _, ok := r.waitFor(func(string) bool { _, why := r.C.Sleeps(); return why == want }, ms); !ok {
			n, _ := r.C.Sleeps()
			return fmt.Errorf("awake for %q, not %q (slept %d times)%s", r.C.AwakeDetail(), want, n, r.audiodSays())
		}
	case "usb-quiet":
		if _, ok := r.waitFor(func(string) bool { return r.C.usbQuiet() == "" }, onlyNum(arg, 5000)); !ok {
			return fmt.Errorf("the computer's link is not quiet: %s", r.C.usbQuiet())
		}
	case "tap":
		r.drawNow()
		if err := r.C.tapText(strings.TrimSpace(arg)); err != nil {
			return err
		}
	case "screen":
		state, ms := lastNum(strings.TrimSpace(arg), 5000)
		off := strings.TrimSpace(state) == "off"
		if _, ok := r.waitFor(func(string) bool {
			return r.C.ScreenOff() == off && r.C.panelSettled()
		}, ms); !ok {
			return fmt.Errorf("the screen is not %s (off %v, panel on %v%s)", state, r.C.ScreenOff(), r.C.screen.panel, r.C.panelWhy())
		}
	case "screen-key":
		name := strings.TrimSpace(arg)
		k, ok := keyNames[name]
		if !ok {
			return fmt.Errorf("unknown key %q", name)
		}
		r.press(Named(k))
		r.pump(40 * time.Millisecond)
	case "finger":
		// finger <name>: touch the simulated fingerprint sensor with that finger as soon as it
		// waits for one: the prompt's wait (enrolling, a payment) reaches phone-keystored after
		// the screen shows the prompt, and a sensor still off drops the touch. A case that
		// touches a sensor nothing asks for gets the touch after fingerAskMs, as it is then.
		name := strings.TrimSpace(arg)
		r.C.fingerWake()
		var err error
		if _, ok := r.waitFor(func(string) bool {
			var read bool
			read, err = r.C.simTouch(name, true)
			return read || err != nil
		}, fingerAskMs); !ok {
			_, err = r.C.simTouch(name, false)
		}
		if err != nil {
			return err
		}
		r.pump(100 * time.Millisecond)
	case "fingerprint-at":
		place := strings.TrimSpace(arg)
		switch place {
		case "own":
			place = ""
		case ui.FingerprintOKKey:
		default:
			return fmt.Errorf("fingerprint-at %q: ok-key or own", place)
		}
		if err := r.C.SetFingerPlace(place); err != nil {
			return err
		}
	case "fingerprint-power":
		state, ms := lastNum(strings.TrimSpace(arg), 5000)
		want := strings.TrimSpace(state) == "on"
		var last error
		if _, ok := r.waitFor(func(string) bool {
			on, err := r.C.FingerPowered()
			last = err
			return err == nil && on == want
		}, ms); !ok {
			return fmt.Errorf("the fingerprint sensor is not powered %s (%v)", state, last)
		}
	case "pay-pin":
		f := strings.Fields(arg)
		if len(f) != 2 {
			return fmt.Errorf("pay-pin <old> <new>")
		}
		if err := r.C.SetPayPIN(f[0], f[1]); err != nil {
			return fmt.Errorf("pay-pin: %v", err)
		}
	case "unlock":
		return r.unlock(strings.TrimSpace(arg))
	case "lock-pin":
		return r.lockPIN(strings.TrimSpace(arg))
	case "lock-finger":
		return r.lockFinger(arg)
	case "locked":
		// locked on|off [ms]: wait for the lock (any kind) to be on or off.
		state, ms := lastNum(strings.TrimSpace(arg), 5000)
		want := strings.TrimSpace(state) == "on"
		if _, ok := r.waitFor(func(string) bool { return r.C.Locked() == want }, ms); !ok {
			return fmt.Errorf("the phone is not locked %s", state)
		}
	case "backlight":
		rest, ms := lastNum(arg, 5000)
		want, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil {
			return fmt.Errorf("backlight <percent> [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.Backlight() == want }, ms); !ok {
			return fmt.Errorf("backlight at %d%%, want %d%%", r.C.Backlight(), want)
		}
	case "keylight":
		rest, ms := lastNum(arg, 5000)
		want := -1
		if rest = strings.TrimSpace(rest); rest != "off" {
			n, err := strconv.Atoi(rest)
			if err != nil {
				return fmt.Errorf("keylight <percent>|off [ms]")
			}
			want = n
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.KeyLight() == want }, ms); !ok {
			return fmt.Errorf("keyboard backlight at %d%%, want %d%% (-1: off)", r.C.KeyLight(), want)
		}
	case "lux":
		lux, err := strconv.ParseFloat(strings.TrimSpace(arg), 64)
		if err != nil || math.IsNaN(lux) || math.IsInf(lux, 0) || lux < 0 {
			return fmt.Errorf("lux <lux>: a number, 0 or more")
		}
		if !r.C.SetLux(lux) {
			return fmt.Errorf("lux: the light sensor is a real one")
		}
	case "light":
		want, ms := lastNum(strings.TrimSpace(arg), 5000)
		want = strings.TrimSpace(want)
		if _, ok := r.waitFor(func(string) bool { return r.C.Light() == want }, ms); !ok {
			return fmt.Errorf("the notification light shows %q", r.C.Light())
		}
	case "led":
		what, ms := lastNum(strings.TrimSpace(arg), 5000)
		var want bool
		switch strings.TrimSpace(what) {
		case "torch on":
			want = true
		case "torch off":
		default:
			return fmt.Errorf("usage: led torch on|off [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.TorchLit() == want }, ms); !ok {
			return fmt.Errorf("the torch's LED lit %v, want %v", r.C.TorchLit(), want)
		}
	case "light-blinks":
		ns, ms := lastNum(strings.TrimSpace(arg), 15000)
		n, _ := strconv.Atoi(strings.TrimSpace(ns))
		if _, ok := r.waitFor(func(string) bool { return r.C.LightBlinks() >= int64(n) }, ms); !ok {
			return fmt.Errorf("the light blinked %d times with the slow blink's period, not %d", r.C.LightBlinks(), n)
		}
	case "usb-cable":
		return r.C.PlugUSB(strings.TrimSpace(arg) == "on")
	case "factory", "factory-result", "factory-usb", "factory-station", "factory-keys", "factory-screen":
		return r.factoryStep(cmd, arg)
	case "usb-get", "usb-put":
		path, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
		addr, pass := r.usbSharing()
		return r.computer(addr, func(do httpDo, _ dialPort, base string) error {
			method, body, want := "GET", "", http.StatusOK
			if cmd == "usb-put" {
				method, body, want = "PUT", text, http.StatusCreated
			}
			req, err := http.NewRequest(method, base+path, strings.NewReader(body))
			if err != nil {
				return err
			}
			req.SetBasicAuth("kario", pass)
			resp, err := do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			if resp.StatusCode != want {
				return fmt.Errorf("%s %s: %s", method, path, resp.Status)
			}
			if cmd == "usb-get" && !strings.Contains(string(got), text) {
				return fmt.Errorf("GET %s has no %q: %.300s", path, text, got)
			}
			return nil
		})
	case "sandbox-read":
		return r.sandboxRead(arg)
	case "sandbox-net":
		return r.sandboxNet(arg)
	case "ipv6-default":
		return r.ipv6Default(arg)
	case "fetch-server":
		return r.fetchServe(arg)
	case "fetch-got":
		return r.fetchGot(arg)
	case "fetch-trust":
		return r.fetchTrustStep(arg)
	case "tls-server":
		return r.tlsServe(arg)
	case "app-svc":
		return r.appSvcStep(arg)
	case "keep-server", "keep-send", "keep-got", "keep-conns", "keep-reset", "keepalive", "keepalive-due", "keepalive-net":
		return r.keepStep(cmd, arg)
	case "fdstore":
		return r.fdStoreStep(arg)
	case "shell-log":
		// shell-log <text>: a line of the Shell's own log that holds
		// text, copied into the report.
		var found string
		if _, ok := r.waitFor(func(string) bool {
			raw, _ := os.ReadFile(r.shellLog())
			found = shellLogLine(string(raw), arg)
			return found != ""
		}, 5000); !ok {
			return fmt.Errorf("no line holding %q in the Shell's log", arg)
		}
		fmt.Fprintf(r.Out, "PHONE-SHELL-LOG: %s\n", found)
	case "usb-port":
		// usb-port <port> open|closed: the computer can (or cannot) connect
		// to the phone's port; open within a while, as a server the Shell
		// starts (phone-devssh, devssh.go) is up only after a moment.
		f := strings.Fields(arg)
		if len(f) != 2 {
			return errors.New("usb-port <port> open|closed")
		}
		port, _ := strconv.Atoi(f[0])
		addr, _ := r.usbSharing()
		end := time.Now().Add(time.Duration(10*max(1, r.Scale)) * time.Second)
		return r.computer(addr, func(_ httpDo, dial dialPort, _ string) error {
			for {
				conn, err := dial(port)
				if conn != nil {
					conn.Close()
				}
				switch {
				case f[1] == "open" && err != nil && time.Now().Before(end):
					time.Sleep(200 * time.Millisecond)
					continue
				case f[1] == "open" && err != nil:
					return fmt.Errorf("port %d is closed to the computer: %v", port, err)
				case f[1] == "closed" && err == nil:
					return fmt.Errorf("port %d is open to the computer", port)
				}
				return nil
			}
		})
	case "usb-refused":
		if addr, _ := r.usbSharing(); addr != "" {
			return fmt.Errorf("still sharing on %s", addr)
		}
		err := r.computer("", func(do httpDo, _ dialPort, base string) error {
			req, _ := http.NewRequest("GET", base+"/", nil)
			resp, err := do(req)
			if err == nil {
				resp.Body.Close()
				return fmt.Errorf("the computer still reaches the phone: %s", resp.Status)
			}
			return nil
		})
		if err != nil && strings.Contains(err.Error(), "still reaches") {
			return err
		}
	case "usb-helper":
		return r.usbHelperCmd(arg)
	case "usb-put-big":
		return r.usbPutBig(arg)
	case "usb-mtp":
		return r.usbMTPCmd(arg)
	case "dev", "dev-ssh":
		return r.devCmd(arg, cmd == "dev-ssh")
	case "dev-debug":
		return r.devDebugOpen(arg)
	case "dev-debug-send":
		return r.devDebugSend(arg)
	case "dev-debug-wait":
		return r.devDebugWaitStep(arg)
	case "dev-debug-end":
		return r.devDebugEnd()
	case "dev-rm":
		return r.devRemove(arg)
	case "dev-forward":
		return r.devForwardStep(arg)
	case "dev-key":
		return r.devKeyStep(arg)
	case "dev-keys":
		n, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return errors.New("usage: dev-keys <n>")
		}
		if got := len(r.C.devKeyList()); got != n {
			return fmt.Errorf("the phone remembers %d computers' keys, not %d", got, n)
		}
	case "dev-login":
		return r.devLoginStep(arg)
	case "dev-login-hold":
		return r.devLoginHold(arg)
	case "dev-login-ended":
		return r.devLoginEnded(arg)
	case "tcp-listen":
		return r.tcpListenStep(arg)
	case "pkg-install":
		return r.pkgInstall(strings.TrimSpace(arg))
	case "pkg-uninstall":
		return r.pkgUninstall(strings.TrimSpace(arg))
	case "jscache":
		return r.jsCacheCmd(arg)
	case "app-bench":
		return r.appBench(arg)
	case "key":
		// key [ctrl+][shift+]<name> [n]: shift+ as Shift held (selecting
		// text), ctrl+ as Ctrl held (← → a word at a time).
		// The power key's presses are made keyGap apart (burstAt), which
		// the Shell counts its bursts by; the quick view waits for the
		// presses still to come (pressesLeft), a runner held up between
		// two of them opening it in the middle of the burst otherwise.
		name, n := lastNum(arg, 1)
		name, shift, ctrl := keyMods(name)
		k, ok := keyNames[name]
		if !ok && name != "space" {
			return fmt.Errorf("unknown key %q", name)
		}
		var made time.Time
		for i := 0; i < n; i++ {
			switch {
			case name == "space":
				r.typed(Runes(" "))
			case k == KeyPower:
				made = burstAt(made, keyGap)
				r.C.nfc.pressesLeft = n - 1 - i
				r.press(Key{Name: k, Shift: shift, Ctrl: ctrl, At: made})
			default:
				r.press(Key{Name: k, Shift: shift, Ctrl: ctrl})
			}
			r.pump(keyGap)
		}
	case "button":
		return r.button(arg)
	case "button-burst":
		return r.buttonBurst(arg)
	case "touch":
		return r.touch(arg)
	case "in-view":
		return r.inView(arg)
	case "touchscreen":
		return r.touchscreen(arg)
	case "usb-plug":
		return r.usbPlug(arg)
	case "chr":
		// chr <character> [n]: the key pressed n times with Chr held.
		ch, n := lastNum(arg, 1)
		if len([]rune(ch)) != 1 {
			return fmt.Errorf("usage: chr <character> [n]")
		}
		for i := 1; i <= n; i++ {
			r.typed(Key{Name: KeyRunes, Runes: []rune(ch), Chr: i})
			r.pump(40 * time.Millisecond)
		}
	case "tel":
		// tel ring <number> [busy] | tel sms <from> <text> | tel lock <pin>: drive the simulated baseband.
		f := strings.SplitN(arg, " ", 3)
		var err error
		switch {
		case len(f) == 3 && f[0] == "ring" && f[2] == "busy":
			// The network gives the caller busy (call waiting off): the ring
			// is refused and the phone is told of no call.
			if err := r.C.TelHook(svc.TelSimRing, map[string]string{"number": f[1]}); err == nil || err.Error() != svc.TelErrCallerBusy {
				return fmt.Errorf("tel ring %s busy: telephonyd answered %v, not %q", f[1], err, svc.TelErrCallerBusy)
			}
			r.pump(300 * time.Millisecond)
			for _, call := range r.C.cells {
				if call.Number == f[1] {
					return fmt.Errorf("tel ring %s busy: the phone has a call from %s (%s)", f[1], f[1], call.State)
				}
			}
		case len(f) >= 2 && f[0] == "ring":
			err = r.C.TelHook(svc.TelSimRing, map[string]string{"number": f[1]})
		case len(f) == 2 && f[0] == "hangup":
			err = r.C.TelHook(svc.TelSimHangup, map[string]string{"number": f[1]})
		case len(f) >= 2 && f[0] == "ended":
			want, ms := lastNum(strings.TrimPrefix(arg, "ended "), 5000)
			want = strings.TrimSpace(want)
			var seen []string
			if _, ok := r.waitFor(func(string) bool {
				seen = r.C.cellEnds
				return slices.ContainsFunc(seen, func(e string) bool { return strings.HasSuffix(e, " "+want) })
			}, ms); !ok {
				return fmt.Errorf("no call ended %s (telephonyd ended %q)", want, seen)
			}
			r.C.cellEnds = nil
		case len(f) == 3 && f[0] == "state":
			// A call's state as telephonyd last told the Shell, which the
			// screen may not show: the status bar has a call the user hung
			// up as being hung up until it ends, whatever its state.
			rest, ms := lastNum(f[2], 5000)
			var seen []string
			if _, ok := r.waitFor(func(string) bool {
				seen = seen[:0]
				for _, call := range r.C.cells {
					if call.Number == f[1] {
						seen = append(seen, call.State)
					}
				}
				return slices.Contains(seen, rest)
			}, ms); !ok {
				return fmt.Errorf("no call of %s %s (the Shell has it %q)", f[1], rest, seen)
			}
		case len(f) >= 2 && f[0] == "slow":
			ms := strings.Fields(strings.TrimPrefix(arg, "slow "))
			args := map[string]int{}
			for i, k := range []string{"dial_ms", "answer_ms", "sms_ms", "setup_ms", "hangup_ms"} {
				if i < len(ms) {
					n, perr := strconv.Atoi(ms[i])
					if perr != nil || n < 0 {
						return fmt.Errorf("usage: tel slow <dial-ms> [<answer-ms>] [<sms-ms>] [<setup-ms>] [<hangup-ms>]")
					}
					args[k] = n
				}
			}
			err = r.C.TelHook(svc.TelSimSlow, args)
		case len(f) == 3 && f[0] == "sms":
			err = r.C.TelHook(svc.TelSimSMS, map[string]string{"from": f[1], "text": f[2]})
		case len(f) == 3 && f[0] == "held":
			err = r.C.TelHook(svc.TelSimSMS, map[string]any{"from": f[1], "text": f[2], "held": true})
		case len(f) == 3 && f[0] == "flash":
			err = r.C.TelHook(svc.TelSimSMS, map[string]any{"from": f[1], "text": f[2], "class": 0})
		case len(f) == 1 && f[0] == "kill":
			err = r.C.TelKill(func(cond func() bool) bool {
				_, ok := r.waitFor(func(string) bool { return cond() }, 15000)
				return ok
			})
		case len(f) == 3 && f[0] == "cb":
			cb := strings.SplitN(arg, " ", 4)
			ch, e1 := strconv.Atoi(f[1])
			serial, e2 := strconv.Atoi(strings.Fields(f[2])[0])
			if e1 != nil || e2 != nil || len(cb) < 4 {
				return fmt.Errorf("usage: tel cb <channel> <serial> <text>")
			}
			err = r.C.TelHook(svc.TelSimCB, map[string]any{"channel": ch, "serial": serial, "text": cb[3]})
		case len(f) >= 2 && f[0] == "pending":
			rest, ms := lastNum(strings.TrimPrefix(arg, "pending "), 5000)
			want, perr := strconv.Atoi(strings.TrimSpace(rest))
			if perr != nil {
				return fmt.Errorf("usage: tel pending <n> [ms]")
			}
			n := -1
			if _, ok := r.waitFor(func(string) bool {
				var pending []json.RawMessage
				if r.C.telRPC(svc.TelSMSPending, nil, &pending) == nil {
					n = len(pending)
				}
				return n == want
			}, ms); !ok {
				return fmt.Errorf("telephonyd holds %d unacknowledged events, want %d", n, want)
			}
		case len(f) == 2 && f[0] == "lock":
			err = r.C.TelHook(svc.TelSimLock, map[string]string{"pin": f[1]})
		case len(f) >= 2 && f[0] == "ussd":
			// The network asks a question by USSD (a reply ends it).
			err = r.C.TelHook(svc.TelSimUSSD, map[string]any{"text": strings.TrimPrefix(arg, "ussd "), "request": true})
		case f[0] == "network":
			err = r.C.TelHook(svc.TelSimNetwork, simNetworkArgs(strings.Fields(arg)[1:]))
		case len(f) >= 2 && f[0] == "roaming" && f[1] == "off":
			err = r.C.TelHook(svc.TelSimRoam, map[string]string{})
		case len(f) >= 2 && f[0] == "roaming" && len(f[1]) >= 5 && len(f[1]) <= 6:
			args := map[string]string{"net_mcc": f[1][:3], "net_mnc": f[1][3:]}
			if len(f) == 3 {
				args["operator"] = f[2]
			}
			err = r.C.TelHook(svc.TelSimRoam, args)
		case len(f) == 2 && f[0] == "ims":
			err = r.C.TelHook(svc.TelSimIMS, map[string]string{"state": f[1]})
		case len(f) == 2 && f[0] == "card" && (f[1] == "in" || f[1] == "out"):
			err = r.C.TelHook(svc.TelSimTray, map[string]bool{"in": f[1] == "in"})
		case len(f) == 2 && f[0] == "coverage" && (f[1] == "on" || f[1] == "off"):
			err = r.C.TelHook(svc.TelSimCoverage, map[string]bool{"on": f[1] == "on"})
		default:
			err = fmt.Errorf("usage: tel ring <number> | tel ring <number> busy | tel hangup <number> | tel state <number> <state> [ms] | tel slow <dial-ms> [<answer-ms>] [<sms-ms>] [<setup-ms>] [<hangup-ms>] | tel sms <from> <text> | tel held <from> <text> | tel kill | tel cb <channel> <serial> <text> | tel pending <n> [ms] | tel lock <pin> | tel ussd <text> | tel network <sim-mcc> <network-mcc> [<nitz-minutes>] | tel roaming <mcc><mnc> [<name>] | tel roaming off | tel ims <state> | tel card in|out | tel coverage on|off")
		}
		if err != nil {
			return err
		}
		r.pump(100 * time.Millisecond)
	case "audio":
		// audio <category> | audio paused <category> | audio idle: wait for
		// what phone-audiod reports. A stream it reported in that state since
		// the last input or audio step counts too (watchAudio); idle is now.
		rest, ms := lastNum(arg, 8000)
		f := strings.Fields(rest)
		idle := len(f) == 1 && f[0] == "idle"
		in := func(s audio.Stream) bool {
			switch {
			case len(f) == 2 && f[0] == ui.PlayPaused:
				return s.Category == f[1] && s.State == ui.PlayPaused
			case len(f) == 1 && !idle:
				return s.Category == f[0] && s.State == ui.PlayPlaying
			}
			return false
		}
		want := func(streams []audio.Stream) bool {
			if idle {
				for _, s := range streams {
					if s.State == ui.PlayPlaying && s.Category != audio.Notify && s.Category != audio.Speech {
						return false
					}
				}
				return true
			}
			return slices.ContainsFunc(streams, in)
		}
		var last []audio.Stream
		_, ok := r.waitFor(func(string) bool {
			st, err := r.C.AudioState()
			last = st
			return (err == nil && want(st)) || slices.ContainsFunc(r.heard, in)
		}, ms)
		if !ok {
			heard := r.heard
			r.heard = nil
			return fmt.Errorf("audio %s: streams are %+v (reported since the last input or audio step: %+v)", rest, last, heard)
		}
		// audiod answers before the Shell has run its broadcast, and the
		// steps after act on the Shell's copy (the system menu's pause or
		// resume entry).
		shell := func() []audio.Stream { return slices.Collect(maps.Values(r.C.streams)) }
		_, ok = r.waitFor(func(string) bool { return want(shell()) || slices.ContainsFunc(r.heard, in) }, ms)
		heard := r.heard
		r.heard = nil
		if !ok {
			return fmt.Errorf("audio %s: phone-audiod reports %+v but the Shell's own copy is %+v (heard since the last input or audio step: %+v)", rest, last, shell(), heard)
		}
	case "push":
		// push [voip] [normal] [sealed] <app-id> <title> | <body> | <data>: as the app's server.
		var o TestPush
		for {
			word, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
			switch word {
			case "voip":
				o.Kind = "voip"
			case "normal":
				o.Priority = "normal"
			case "sealed":
				o.Seal = true
			case "other":
				o.Other = true
			default:
				goto parsed
			}
			arg = rest
		}
	parsed:
		id, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
		var fields []string
		for _, f := range strings.SplitN(rest, "|", 3) {
			fields = append(fields, strings.TrimSpace(f))
		}
		if err := r.C.SendTestPush(id, o, fields...); err != nil {
			return fmt.Errorf("push: %w", err)
		}
	case "timeshift":
		sec, _ := strconv.Atoi(arg)
		r.C.SetClockSkew(time.Duration(sec) * time.Second)
		r.pump(600 * time.Millisecond)
	case "long":
		if k, ok := keyNames[arg]; ok {
			r.press(Key{Name: k, Long: true})
		} else {
			r.typed(LongRunes(arg))
		}
		r.pump(40 * time.Millisecond)
	case "keypad":
		r.C.SetKeypad(arg)
	case "fn-layer":
		layer := map[string]string{}
		for _, kv := range strings.Fields(arg) {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" || len([]rune(v)) != 1 {
				return fmt.Errorf("fn-layer: %q is not <key>=<character>", kv)
			}
			layer[k] = v
		}
		r.C.SetFnLayer(layer)
	case "imemode":
		r.C.SetIMEMode(arg)
	case "gui-env":
		f := strings.Fields(arg)
		if len(f) != 2 {
			return fmt.Errorf("usage: gui-env <name> <value>")
		}
		if r.Watch == nil {
			return nil
		}
		has := func(string) bool {
			raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", r.Watch.G.Pid()))
			return strings.Contains("\x00"+string(raw), "\x00"+f[0]+"="+f[1]+"\x00")
		}
		if _, ok := r.waitFor(has, 5000); !ok {
			return fmt.Errorf("the renderer (pid %d) does not have %s=%s", r.Watch.G.Pid(), f[0], f[1])
		}
	case "locale":
		f := strings.Fields(arg)
		if len(f) != 2 {
			return fmt.Errorf("usage: locale <lang> <zone>")
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.Language() == f[0] && r.C.ZoneName() == f[1] }, 5000); !ok {
			return fmt.Errorf("the language is %s and the time zone %s", r.C.Language(), r.C.ZoneName())
		}
	case "setting":
		f := strings.Fields(arg)
		if len(f) != 2 && len(f) != 3 {
			return fmt.Errorf("usage: setting <key> <value> [<text>]")
		}
		v, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return err
		}
		args := ui.SettingArgs{Key: f[0], Value: v}
		if len(f) == 3 {
			args.Text = f[2]
		}
		if ok, err := r.C.appNetSetting(args); ok {
			return err
		}
		if ok, err := r.C.locationSetting(args); ok {
			return err
		}
		// As Settings asks: lock_pin, and developer_mode 1 with a
		// lock-screen PIN set, raise the system's PIN screen, which the
		// script then types into.
		logged := func(err error) {
			if err != nil {
				r.C.log.Printf("selftest: setting %s: %v", args.Key, err)
			}
		}
		if r.C.securitySetting(args, logged) || r.C.oemSetting(args, logged) || r.C.devModeSetting(args, logged) {
			return nil
		}
		var sosErr error
		if r.C.sosSetting(args, func(err error) { sosErr = err }) {
			return sosErr
		}
		return r.C.settingsSet(f[0], v)
	case "pkg-tamper":
		f := strings.Fields(arg)
		a := r.C.AppByID(f[0])
		if len(f) != 2 || a == nil || !a.M.installed {
			return fmt.Errorf("usage: pkg-tamper <installed app-id> <file>")
		}
		fh, err := os.OpenFile(filepath.Join(a.M.dir, f[1]), os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		_, err = fh.Write([]byte{0})
		fh.Close()
		return err
	case "camera-frames":
		rest, ms := lastNum(arg, 5000)
		n, _ := strconv.Atoi(strings.TrimSpace(rest))
		if _, ok := r.waitFor(func(string) bool { f, _ := r.C.MediaInfo()["frames"].(float64); return int(f) >= n }, ms); !ok {
			return fmt.Errorf("the camera captured fewer than %d frames", n)
		}
	case "camera-off":
		ms, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			ms = 10000
		}
		on := ""
		if _, ok := r.waitFor(func(string) bool { on, _ = r.C.MediaInfo()["camera_on"].(string); return on == "" }, ms); !ok {
			return fmt.Errorf("the %s camera is still on", on)
		}
	case "camera-pattern":
		return r.cameraPattern(arg)
	case "audio-output":
		if err := r.audioOutput(strings.Fields(arg)); err != nil {
			return err
		}
	case "mic":
		ms, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return errors.New("usage: mic <ms>")
		}
		if err := r.C.audioRPC(svc.AudioMicTake, map[string]int{"ms": ms}, nil); err != nil {
			return fmt.Errorf("mic: %w", err)
		}
	case "audio-channels":
		f := strings.Fields(arg)
		if len(f) < 2 || len(f) > 3 || (f[0] != "mono" && f[0] != "stereo") {
			return errors.New("usage: audio-channels mono|stereo <balance> [ms]")
		}
		want, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return err
		}
		ms := 5000
		if len(f) == 3 {
			if ms, err = strconv.Atoi(f[2]); err != nil {
				return err
			}
		}
		var st struct {
			Mono    bool    `json:"mono"`
			Balance float64 `json:"balance"`
		}
		if _, ok := r.waitFor(func(string) bool {
			return r.C.audioRPC(svc.AudioState, nil, &st) == nil && st.Mono == (f[0] == "mono") && math.Abs(st.Balance-want) < 1e-9
		}, ms); !ok {
			return fmt.Errorf("phone-audiod plays mono %v, balance %v", st.Mono, st.Balance)
		}
	case "audio-volume":
		f := strings.Fields(arg)
		if len(f) < 2 || len(f) > 3 {
			return errors.New("usage: audio-volume <category> <level> [ms]")
		}
		want, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return err
		}
		ms := 5000
		if len(f) == 3 {
			if ms, err = strconv.Atoi(f[2]); err != nil {
				return err
			}
		}
		var st struct {
			Volumes map[string]float64 `json:"volumes"`
		}
		if _, ok := r.waitFor(func(string) bool {
			return r.C.audioRPC(svc.AudioState, nil, &st) == nil && math.Abs(st.Volumes[f[0]]-want) < 1e-9
		}, ms); !ok {
			return fmt.Errorf("phone-audiod's %s volume is %v", f[0], st.Volumes[f[0]])
		}
	case "spoken":
		text, ms := lastNum(strings.TrimSpace(arg), 5000)
		text = strings.TrimSpace(text)
		var lines []string
		if _, ok := r.waitFor(func(string) bool {
			var last int
			lines, last = r.C.spokenSince(r.spoken)
			for i, l := range lines {
				if !strings.Contains(l, text) {
					continue
				}
				if r.C.HasAudio() && !r.C.speechHas(l) {
					return false
				}
				r.spoken = last - len(lines) + i + 1
				return true
			}
			return false
		}, ms); !ok {
			return fmt.Errorf("the screen reader did not say %q; it said %q", text, lines)
		}
	case "speech-engine":
		fault, engine := strings.TrimSpace(arg), ""
		switch fault {
		case "ok":
			fault = ""
		case "pico":
			fault, engine = "", "pico"
		case "":
			return errors.New("usage: speech-engine stuck|fail|ok|pico")
		}
		if err := r.speechEngine(fault, engine); err != nil {
			return fmt.Errorf("speech-engine: %w", err)
		}
	case "speech-say", "speech-refused":
		lang, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if text = strings.TrimSpace(text); text == "" {
			return fmt.Errorf("usage: %s <lang> <text>", cmd)
		}
		if cmd == "speech-say" {
			return r.speechSay(lang, text)
		}
		err := r.C.audioRPC(svc.SpeechSay, map[string]any{"text": text, "lang": lang, "interrupt": true}, nil)
		if err == nil {
			return fmt.Errorf("phone-audiod's speech service took %q in %s", text, lang)
		}
		fmt.Fprintf(r.Out, "  speech-refused %s: %v\n", lang, err)
	case "unspoken":
		ms, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return errors.New("usage: unspoken <ms>")
		}
		_, from := r.C.spokenSince(r.spoken)
		r.pump(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
		r.C.Render()
		if lines, last := r.C.spokenSince(from); len(lines) > 0 {
			r.spoken = last
			return fmt.Errorf("the screen reader said %q", lines)
		}
		r.spoken = from
	case "a11y-shortcut":
		rest, ms := lastNum(arg, 5000)
		want := strings.TrimSpace(rest)
		if want == "-" {
			want = ""
		}
		var got string
		if _, ok := r.waitFor(func(string) bool { got = r.C.settings.A11y.Shortcut; return got == want }, ms); !ok {
			return fmt.Errorf("the accessibility shortcut is %q, want %q", got, want)
		}
	case "frame-a11y":
		// The value may be a number (magnify 2), so the wait is only
		// a third field.
		f := strings.Fields(arg)
		ms := 5000
		if len(f) == 3 {
			n, err := strconv.Atoi(f[2])
			if err != nil {
				return errors.New("usage: frame-a11y <field> <value> [ms]")
			}
			f, ms = f[:2], n
		}
		if len(f) != 2 {
			return errors.New("usage: frame-a11y <field> <value> [ms]")
		}
		var got string
		if _, ok := r.waitFor(func(string) bool {
			fr := &Frame{Theme: r.C.settings.Theme}
			r.C.lookFrame(fr)
			raw, _ := json.Marshal(fr)
			var m map[string]json.RawMessage
			_ = json.Unmarshal(raw, &m)
			if got = string(m[f[0]]); got == "" {
				got = "-"
			}
			return got == f[1]
		}, ms); !ok {
			return fmt.Errorf("frame %s is %s, want %s", f[0], got, f[1])
		}
	case "a11y-setting":
		f := strings.Fields(arg)
		ms := 5000
		if len(f) == 3 {
			n, err := strconv.Atoi(f[2])
			if err != nil {
				return errors.New("usage: a11y-setting <field> <value> [ms]")
			}
			f, ms = f[:2], n
		}
		if len(f) != 2 {
			return errors.New("usage: a11y-setting <field> <value> [ms]")
		}
		var got string
		if _, ok := r.waitFor(func(string) bool {
			raw, _ := json.Marshal(r.C.settings.A11y)
			var m map[string]json.RawMessage
			_ = json.Unmarshal(raw, &m)
			got = string(m[f[0]])
			var s string
			if json.Unmarshal(m[f[0]], &s) == nil {
				got = s
			}
			if got == "" {
				got = "-"
			}
			return got == f[1]
		}, ms); !ok {
			return fmt.Errorf("the Shell's accessibility %s is %s, want %s", f[0], got, f[1])
		}
	case "vibrated":
		ms := onlyNum(arg, 5000)
		base := r.vibrations
		if _, ok := r.waitFor(func(string) bool { return r.C.Vibrations() > base }, ms); !ok {
			return fmt.Errorf("no vibration")
		}
		r.vibrations = r.C.Vibrations()
	case "mem-low", "mem-tight":
		n, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return fmt.Errorf("usage: %s <n>", cmd)
		}
		if cmd == "mem-low" {
			r.C.SimulateLowMemory(n)
		} else {
			r.C.SimulateTightMemory(n)
		}
		for range n {
			r.C.checkMemory()
			r.pump(40 * time.Millisecond)
		}
	case "mem-fill":
		return r.memFill(strings.TrimSpace(arg))
	case "mem-press":
		return r.memPress(strings.TrimSpace(arg))
	case "oom-score":
		// oom-score <app-id [pages]|shell|renderer|unit <name>> <min> [max]:
		// its oom_score_adj is within min..max (an app's after its next
		// housekeeping, a unit's main process once systemd has one).
		f := strings.Fields(arg)
		who := ""
		if len(f) > 1 {
			who, f = f[0], f[1:]
			switch {
			case f[0] == "pages":
				who, f = who+" pages", f[1:]
			case who == "unit":
				who, f = "unit "+f[0], f[1:]
			}
		}
		var lo, hi int
		var err error
		if len(f) >= 1 {
			lo, err = strconv.Atoi(f[0])
			hi = lo
		}
		if err == nil && len(f) == 2 {
			hi, err = strconv.Atoi(f[1])
		}
		if who == "" || len(f) < 1 || len(f) > 2 || err != nil {
			return fmt.Errorf("usage: oom-score <app-id [pages]|shell|renderer|unit <name>> <min> [max]")
		}
		var got int
		if _, ok := r.waitFor(func(string) bool { got, err = r.C.OOMScore(who); return err == nil && got >= lo && got <= hi }, 8000); !ok {
			if err != nil {
				return err
			}
			return fmt.Errorf("oom_score_adj of %s is %d, want %d..%d", who, got, lo, hi)
		}
	case "storage-free":
		var free, total uint64
		if arg = strings.TrimSpace(arg); arg != "real" {
			mb, err := strconv.ParseUint(arg, 10, 64)
			if err != nil {
				return fmt.Errorf("usage: storage-free <MB>|real")
			}
			free, total = mb<<20, storageSimTotal
		}
		r.C.SimulateStorage(free, total)
		r.pump(40 * time.Millisecond)
	case "appenv":
		f := strings.Fields(arg)
		if len(f) != 3 {
			return fmt.Errorf("usage: appenv <app-id> <name> <value>")
		}
		a := r.C.AppByID(f[0])
		if a == nil || a.proc == nil {
			return fmt.Errorf("%s is not running", f[0])
		}
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", a.proc.Pid))
		if err != nil {
			return err
		}
		want := f[1] + "=" + f[2]
		for _, kv := range strings.Split(string(raw), "\x00") {
			if kv == want {
				return nil
			}
		}
		return fmt.Errorf("%s does not have %s", f[0], want)
	case "gui-crash":
		if r.Watch == nil {
			return fmt.Errorf("no pixel renderer")
		}
		old := r.Watch.G
		pid := old.Pid()
		if err := old.Kill(); err != nil {
			return err
		}
		select {
		case <-old.Done():
		case <-time.After(time.Duration(5*max(1, r.Scale)) * time.Second):
			return fmt.Errorf("renderer %d did not exit", pid)
		}
		r.restartGUI()
		if r.Watch == nil || r.Watch.G.Pid() == pid {
			return fmt.Errorf("the watchdog did not start a new renderer")
		}
		if len(r.GUI.last) == 0 {
			return fmt.Errorf("the new renderer did not get the current frame")
		}
		fmt.Fprintf(r.Out, "PHONE-GUI-RESTARTED %s (pid %d → %d)\n", r.GUI.Info(), pid, r.GUI.Pid())
	case "gui-stop":
		// The renderer stopped whole, as a frame loop stuck for good: its
		// watchdog (paintwatch.go) ends it and RendererWatch starts another.
		if r.Watch == nil {
			return fmt.Errorf("no pixel renderer")
		}
		old := r.Watch.G
		if !old.Info().Has("alive") {
			return fmt.Errorf("the renderer (%s) is not watched (no feature alive)", old.Info())
		}
		pid := old.Pid()
		if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
			return err
		}
		t0, limit := time.Now(), paintStuck+paintBeat+time.Duration(5*max(1, r.Scale))*time.Second
		for r.Watch != nil && r.Watch.G == old && time.Since(t0) < limit {
			r.pump(100 * time.Millisecond)
		}
		if r.Watch == nil {
			return fmt.Errorf("the renderer could not be started again")
		}
		if r.Watch.G == old {
			_ = old.Kill()
			return fmt.Errorf("the stopped renderer %d was not ended within %s", pid, limit)
		}
		if len(r.GUI.last) == 0 {
			return fmt.Errorf("the new renderer did not get the current frame")
		}
		fmt.Fprintf(r.Out, "PHONE-GUI-RESTARTED %s (pid %d stopped, ended after %s; now %d)\n", r.GUI.Info(), pid, time.Since(t0).Round(time.Second), r.GUI.Pid())
	case "type", "type-keyboard":
		for _, ch := range arg {
			k := Runes(string(ch))
			k.Full = cmd == "type-keyboard"
			r.typed(k)
			r.pump(10 * time.Millisecond)
		}
		r.pump(40 * time.Millisecond)
	case "fill":
		r.keysFirst()
		v := r.C.current().top()
		if v == nil || v.focused() == nil || v.focused().Kind != ui.KindInput {
			return fmt.Errorf("fill: no input has focus")
		}
		v.inputs[v.focus] = r.fillText(arg)
		r.C.postFrame()
		r.pump(40 * time.Millisecond)
	case "wait-re":
		// wait-re <regexp> [ms]: for text that moves on (a play position).
		pat, ms := lastNum(arg, 8000)
		re, err := regexp.Compile(strings.TrimSpace(pat))
		if err != nil {
			return err
		}
		if _, ok := r.waitFor(func(s string) bool { return re.MatchString(s) || slices.ContainsFunc(r.toasts, re.MatchString) }, ms); !ok {
			return fmt.Errorf("nothing matching %q appeared", pat)
		}
	case "wait", "gone":
		text, ms := lastNum(arg, 8000)
		want := cmd == "wait"
		shown := func(s string) bool { return strings.Contains(s, text) }
		if _, ok := r.waitFor(func(s string) bool { return shown(s) == want || want && slices.ContainsFunc(r.toasts, shown) }, ms); !ok {
			if want {
				return fmt.Errorf("text %q did not appear", text)
			}
			return fmt.Errorf("text %q did not go away", text)
		}
	case "no-toast":
		text, ms := lastNum(arg, 1000)
		shown := func(s string) bool { return strings.Contains(s, text) }
		up := func(string) bool {
			return r.C.toast != nil && shown(r.C.toast.body) || slices.ContainsFunc(r.toasts, shown)
		}
		if _, ok := r.waitFor(up, ms); ok {
			return fmt.Errorf("a toast with %q showed: %q", text, r.toasts)
		}
	case "frames":
		_, ms := lastNum(arg, 5000)
		n, _ := strconv.Atoi(strings.Fields(arg)[0])
		base := r.C.FramesSeen()
		if _, ok := r.waitFor(func(string) bool { return r.C.FramesSeen()-base >= n }, ms); !ok {
			return fmt.Errorf("only %d media frames reached the screen", r.C.FramesSeen()-base)
		}
	case "painted":
		ms := onlyNum(arg, 8000)
		if _, ok := r.waitFor(func(string) bool { ok, _ := r.C.WebPainted(); return ok }, ms); !ok {
			_, why := r.C.WebPainted()
			return fmt.Errorf("the page is not painted: %s", why)
		}
	case "pages-ended":
		n, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return fmt.Errorf("usage: pages-ended <n>")
		}
		if got := r.C.LowMemoryPageStops(); got < n {
			return fmt.Errorf("%d background apps' pages were ended for low memory, want at least %d", got, n)
		}
	case "web-procs":
		n, _ := strconv.Atoi(strings.TrimSpace(arg))
		if got := r.C.WebProcsStarted(); got != n {
			return fmt.Errorf("%d web processes were started, want %d", got, n)
		}
	case "web-ended":
		n, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return fmt.Errorf("usage: web-ended <n>")
		}
		if got := r.C.WebProcsEnded() - r.caseWebEnded; got != n {
			return fmt.Errorf("%d web processes ended without the Shell asking since the case began, want %d", got, n)
		}
	case "web-video":
		st, missing := webVideoState(webGstDir, imagePatented(), findWebDecoder("/dev"))
		if want := strings.TrimSpace(arg); st != want {
			lacks := ""
			if len(missing) > 0 {
				lacks = "; " + webGstDir + " lacks " + strings.Join(missing, ", ")
			}
			return fmt.Errorf("the web view's videos are %s, want %s%s", st, want, lacks)
		}
	case "video-formats":
		return r.videoFormats()
	case "music-formats":
		return r.musicFormats()
	case "amr-record":
		return r.amrRecord()
	case "masked":
		if !strings.Contains(r.C.Capture().Plain(), "▒") {
			return fmt.Errorf("secure content is not masked in the snapshot")
		}
	case "sleep":
		ms, _ := strconv.Atoi(arg)
		r.pump(time.Duration(ms) * time.Millisecond)
	case "rebooted":
		// rebooted [ms]: the phone restarts before ms pass; the script goes
		// on after this line, in the Shell that starts over (SaveResume).
		ms, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			ms = 20000
		}
		r.pump(time.Duration(ms*max(1, r.Scale)) * time.Millisecond)
		return errors.New("the phone did not restart")
	case "theft-server", "theft-bound", "theft-code", "theft-remove", "theft-bind-other", "theft-ask", "theft-flash", "device-id", "state-file", "device-wipe",
		"oem-unlock":
		return r.theftStep(cmd, arg)
	case "shell-stopped":
		return r.shellStoppedStep(strings.TrimSpace(arg))
	case "freeze-after":
		ms, _ := strconv.Atoi(arg)
		r.C.SetFreezeAfter(time.Duration(ms) * time.Millisecond)
	case "at":
		// at <screen-id>: wait until that screen is on top ("sys.idle", or
		// "<app-id>/<screen-id>").
		rest, ms := lastNum(arg, 8000)
		id, err := r.accountIDs(strings.TrimSpace(rest))
		if err != nil {
			return fmt.Errorf("at %s: %v", strings.TrimSpace(rest), err)
		}
		at := func() bool { s := r.C.ScreenID(); return s == id || strings.HasSuffix(s, "/"+id) }
		if _, ok := r.waitFor(func(string) bool { return at() }, ms); !ok {
			return fmt.Errorf("at %s: the screen is %s", id, r.C.ScreenID())
		}
	case "nfc":
		return r.nfcStep(arg)
	case "display":
		return r.displayStep(arg)
	case "accel":
		return r.accelStep(arg)
	case "thermal":
		return r.thermalStep(arg)
	case "phone-memory":
		mb, err := strconv.Atoi(strings.TrimSpace(arg))
		switch {
		case strings.TrimSpace(arg) == "real":
			mb = 0
		case err != nil || mb <= 0:
			return fmt.Errorf("usage: phone-memory <MB>|real")
		}
		r.C.SetPhoneMemory(mb)
	case "location":
		return r.locationStep(arg)
	case "mms", "flashes", "sms", "files-drop":
		return r.mmsStep(cmd, arg)
	case "ota":
		return r.otaStep(arg)
	case "push-sealed":
		// push-sealed <app-id>: the app has received end-to-end encrypted
		// push data (from its server).
		rest, ms := lastNum(arg, 8000)
		id := strings.TrimSpace(rest)
		if _, ok := r.waitFor(func(string) bool { return r.C.SealedPushes(id) > 0 }, ms); !ok {
			return fmt.Errorf("%s received no sealed push data", id)
		}
	case "pushgw-kill":
		// The gateway instance the device is connected to dies; the device
		// must move to another.
		gws, cur := r.C.PushGateways()
		name := ""
		for i, gw := range gws {
			if gw == cur {
				name = []string{"phone-pushgw", "phone-pushgw-b"}[min(i, 1)]
			}
		}
		if name == "" {
			return fmt.Errorf("pushd is not connected to a known gateway (%q of %v)", cur, gws)
		}
		if err := r.KillService(name); err != nil {
			return err
		}
		if _, ok := r.waitFor(func(string) bool { _, now := r.C.PushGateways(); return now != "" && now != cur }, 8000); !ok {
			return fmt.Errorf("the device did not move off %s", cur)
		}
	case "push-net":
		// push-net <network>[|<network>…] [ms]: pushd is connected on a
		// connection it made on the network it was told last, one of these.
		rest, ms := lastNum(arg, 8000)
		want := strings.TrimSpace(rest)
		var st PushNet
		if _, ok := r.waitFor(func(string) bool {
			st = r.C.PushNetState()
			return st.Connected && st.Session == st.Network && slices.Contains(strings.Split(want, "|"), st.Network)
		}, ms); !ok {
			return fmt.Errorf("pushd: %+v, want connected on the network it was told last (%q)", st, want)
		}
	case "net-send":
		f := strings.Fields(arg)
		if len(f) != 2 || (f[1] != "sent" && f[1] != "blocked") {
			return fmt.Errorf("usage: net-send <app-id> <sent|blocked>")
		}
		send := r.C.sendAs
		if !r.C.perAppFirewall() {
			send = r.C.policySend
		}
		err := send(f[0])
		switch {
		case f[1] == "sent" && err != nil:
			return fmt.Errorf("%s could not send: %v", f[0], err)
		case f[1] == "blocked" && err == nil:
			return fmt.Errorf("%s sent past the firewall", f[0])
		case f[1] == "blocked" && !errors.Is(err, syscall.EPERM):
			return fmt.Errorf("%s: %v, want the firewall's EPERM", f[0], err)
		}
		fmt.Fprintf(r.Out, "PHONE-NET-SEND: %s %s (%s)\n", f[0], f[1], map[bool]string{true: "the firewall", false: "the Shell's policy"}[r.C.perAppFirewall()])
	case "perm-state":
		key, perm, state, ms, ok := r.permArgs(arg)
		if !ok {
			return fmt.Errorf("usage: perm-state <key> <perm> <state> [ms]")
		}
		var got string
		if _, ok := r.waitFor(func(string) bool {
			got = firstNonEmpty(r.C.broker.perms[key][perm], "ask")
			return got == state
		}, ms); !ok {
			return fmt.Errorf("%s %s is %s, want %s", key, perm, got, state)
		}
	case "perm-set":
		key, perm, state, _, ok := r.permArgs(arg)
		if !ok || state != "granted" && state != "denied" && state != "ask" {
			return fmt.Errorf("usage: perm-set <key> <perm> granted|denied|ask")
		}
		b := r.C.broker
		if b.perms[key] == nil {
			b.perms[key] = map[string]string{}
		}
		if state == "ask" {
			delete(b.perms[key], perm)
		} else {
			b.perms[key][perm] = state
		}
		b.save()
	case "perm-grant":
		return r.permGrant(arg)
	case "cgroup":
		f, ms := strings.Fields(arg), 8000
		if len(f) == 4 {
			n, err := strconv.Atoi(f[3])
			if err != nil {
				return fmt.Errorf("usage: cgroup <app-id> <file> <value> [ms]")
			}
			f, ms = f[:3], n
		}
		if len(f) != 3 {
			return fmt.Errorf("usage: cgroup <app-id> <file> <value> [ms]")
		}
		if r.C.cg == nil {
			return fmt.Errorf("no per-app cgroups")
		}
		var got string
		if _, ok := r.waitFor(func(string) bool { got = r.C.cg.value(f[0], f[1]); return got == f[2] }, ms); !ok {
			return fmt.Errorf("cgroup %s %s is %q, want %q", f[0], f[1], got, f[2])
		}
	case "mem-event":
		f, ms := strings.Fields(arg), 8000
		var err error
		if len(f) == 4 {
			ms, err = strconv.Atoi(f[3])
			f = f[:3]
		}
		atLeast := 0
		if err == nil && len(f) == 3 {
			atLeast, err = strconv.Atoi(f[2])
		}
		if len(f) != 3 || err != nil {
			return fmt.Errorf("usage: mem-event <app-id> <event> <at-least> [ms]")
		}
		if r.C.cg == nil {
			return fmt.Errorf("no per-app cgroups")
		}
		var got int64
		if _, ok := r.waitFor(func(string) bool {
			got = cgKey(r.C.cg.value(f[0], "memory.events"), f[1])
			return got >= int64(atLeast)
		}, ms); !ok {
			return fmt.Errorf("%s: memory.events %s is %d, want at least %d", f[0], f[1], got, atLeast)
		}
	case "kernel":
		if handled, err := r.kernelReadStep(arg); handled {
			return err
		}
		f := strings.Fields(arg)
		if len(f) < 2 || f[0] != "missing" && f[0] != "fallback" {
			return fmt.Errorf("usage: kernel missing|fallback <name>...|none, or kernel sysctl|absent|log ...")
		}
		k := r.C.kernel
		missing, fallback := slices.Sorted(maps.Keys(k.Missing)), slices.Sorted(maps.Keys(k.Fallback))
		fmt.Fprintf(r.Out, "PHONE-KERNEL: Linux %s, cgroups %s, Landlock ABI %d, missing %v, fallback %v\n",
			k.Release, k.Cgroups, k.Sandbox.Landlock, missing, fallback)
		got, why := missing, k.Missing
		if f[0] == "fallback" {
			got, why = fallback, k.Fallback
		}
		want := slices.Sorted(slices.Values(f[1:]))
		if len(want) == 1 && want[0] == "none" {
			want = nil
		}
		if !slices.Equal(got, want) {
			return fmt.Errorf("kernel %s %v, want %v: %v", f[0], got, want, why)
		}
	case "mp-build":
		f := strings.Fields(arg)
		if len(f) < 3 {
			return fmt.Errorf("usage: mp-build <example> <host-app-id> <file> [tamper|ads]")
		}
		if err := r.C.buildMiniProgram(f[0], f[1], f[2], len(f) > 3 && f[3] == "tamper", len(f) > 3 && f[3] == "ads"); err != nil {
			return err
		}
	case "pkg-build":
		f := strings.Fields(arg)
		if len(f) < 3 {
			return fmt.Errorf("usage: pkg-build <example> <app-id> <file> [tamper|ads]")
		}
		if err := r.C.buildExample(f[0], f[1], f[2], len(f) > 3 && f[3] == "tamper", len(f) > 3 && f[3] == "ads"); err != nil {
			return err
		}
	case "app-file-drop":
		f := strings.Fields(arg)
		var a *App
		if len(f) == 2 {
			a = r.C.AppByID(f[0])
		}
		if a == nil {
			return fmt.Errorf("usage: app-file-drop <app-id> <file>")
		}
		return os.Remove(r.C.appFile(a, f[1]))
	case "widget":
		f := strings.Fields(arg)
		var a *App
		if len(f) == 2 && f[1] == "off" {
			a = r.C.AppByID(f[0])
		}
		if a == nil {
			return fmt.Errorf("usage: widget <app-id> off")
		}
		return r.C.setWidget(a, "", "")
	case "ime-remote":
		// ime-remote on|off [ms]: keys go (or no longer go) to phone-imed.
		f := strings.Fields(arg)
		ms := 5000
		if len(f) > 1 {
			ms, _ = strconv.Atoi(f[1])
		}
		want := len(f) > 0 && f[0] == "on"
		if _, ok := r.waitFor(func(string) bool { return r.C.IMERemote(want) == want }, ms); !ok {
			return fmt.Errorf("input method remote=%v, want %v", !want, want)
		}
	case "power":
		// power <level> [charging [fast|weak]]: weak, a source the battery
		// discharges on (a computer's USB port).
		f := strings.Fields(arg)
		level, _ := strconv.Atoi(f[0])
		charging := len(f) > 1 && f[1] == "charging"
		r.C.SetPower(Power{Level: level, Charging: charging, Fast: len(f) > 2 && f[2] == "fast", Draining: charging && len(f) > 2 && f[2] == "weak"})
		r.pump(200 * time.Millisecond)
	case "job":
		// job <app> <id> runs <n> [ms] | job <app> <id> stops <n> [ms] |
		// job <app> <id> with <other id>
		f, ms := strings.Fields(arg), 3000
		if len(f) == 5 && f[2] != "with" {
			ms, _ = strconv.Atoi(f[4])
			f = f[:4]
		}
		if len(f) != 4 {
			return fmt.Errorf("job <app> <id> runs <n> [ms] | stops <n> [ms] | with <id>")
		}
		ok := func(string) bool {
			runs, batch := r.C.JobRuns(f[0], f[1])
			want, _ := strconv.Atoi(f[3])
			switch f[2] {
			case "with":
				_, other := r.C.JobRuns(f[0], f[3])
				return batch != 0 && batch == other
			case "stops":
				return r.C.JobStops(f[0], f[1]) == want
			case "waits":
				return strings.Contains(r.C.JobHeld(f[0], f[1]), f[3])
			}
			return runs == want
		}
		if _, done := r.waitFor(ok, ms); !done {
			runs, batch := r.C.JobRuns(f[0], f[1])
			return fmt.Errorf("job %s: %d runs, last in wake %d, stopped %d times, waiting for %q", f[1], runs, batch, r.C.JobStops(f[0], f[1]), r.C.JobHeld(f[0], f[1]))
		}
	case "job-add":
		// job-add <app> <id> <every-min> [charging] [unmetered] [network]:
		// the app schedules a job (job.schedule).
		f := strings.Fields(arg)
		a := r.C.AppByID(f[0])
		every := 0
		if len(f) >= 3 {
			every, _ = strconv.Atoi(f[2])
		}
		if a == nil || len(f) < 3 {
			return fmt.Errorf("usage: job-add <app-id> <id> <every-min> [charging] [unmetered] [network]")
		}
		args := ui.JobArgs{ID: f[1], EveryMin: every, Charging: slices.Contains(f[3:], "charging"), Unmetered: slices.Contains(f[3:], "unmetered"),
			Network: slices.Contains(f[3:], "network")}
		return r.C.scheduleJob(a, args)
	case "job-cancel":
		f := strings.Fields(arg)
		if len(f) != 2 || r.C.AppByID(f[0]) == nil {
			return fmt.Errorf("usage: job-cancel <app-id> <id>")
		}
		r.C.cancelJob(r.C.AppByID(f[0]), f[1])
	case "data-charge", "data-usage", "net-blocked": // const-check: ok (a step's name, not the notification's)
		return r.dataStep(cmd, arg)
	case "store-publish":
		// store-publish <example> <version> [rollout <percent>] [paid]: a
		// developer publishes through the store backend, to everyone or
		// staged, as it is or sold.
		f := strings.Fields(arg)
		rollout, paid := 100, len(f) > 2 && f[len(f)-1] == "paid"
		if paid {
			f = f[:len(f)-1]
		}
		if len(f) == 4 && f[2] == "rollout" {
			rollout, _ = strconv.Atoi(f[3])
		} else if len(f) != 2 {
			return fmt.Errorf("store-publish <example> <version> [rollout <percent>] [paid]")
		}
		if err := r.C.PublishExample(f[0], f[1], rollout, paid); err != nil {
			return err
		}
	case "review":
		return r.reviewStep(arg)
	case "store-rollout":
		// store-rollout <app-id> <version> <percent>: its developer moves a
		// staged version.
		f := strings.Fields(arg)
		if len(f) != 3 {
			return fmt.Errorf("store-rollout <app-id> <version> <percent>")
		}
		percent, _ := strconv.Atoi(f[2])
		if err := r.C.RolloutExample(f[0], f[1], percent); err != nil {
			return err
		}
	case "store-takedown":
		// store-takedown <app-id> <reason>: the store staff take an app down.
		id, reason, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if err := r.C.TakedownExample(id, reason); err != nil {
			return err
		}
	case "store-relist":
		// store-relist <app-id> <reason>: the store staff withdraw its
		// takedown.
		id, reason, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if err := r.C.RelistExample(id, reason); err != nil {
			return err
		}
	case "store-products":
		// store-products <app-id> <json>: its developer sets the app's price
		// and in-app products.
		id, list, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if err := r.C.ProductsExample(id, json.RawMessage(list)); err != nil {
			return err
		}
	case "store-pay":
		// store-pay: the simulated payment service is paid the store's last
		// order.
		if err := r.C.PayExample(); err != nil {
			return err
		}
	case "store-refund":
		f := strings.Fields(arg)
		if len(f) != 2 {
			return fmt.Errorf("store-refund <app-id> <product>")
		}
		if err := r.C.RefundSubscriptionExample(f[0], f[1]); err != nil {
			return err
		}
	case "store-phone":
		// store-phone <account> <device-id> <name>: another phone of the
		// Kario account signed in syncs its purchases, so the store lists
		// it.
		f := strings.SplitN(strings.TrimSpace(arg), " ", 3)
		if len(f) != 3 {
			return fmt.Errorf("store-phone <account> <device-id> <name>")
		}
		if err := r.C.OtherPhoneExample(f[0], f[1], f[2]); err != nil {
			return err
		}
	case "music-import":
		// Copies the sample music files into the media library, as a USB
		// transfer would.
		src := filepath.Join(filepath.Dir(r.C.cfg.AppsDir), "examples", "music")
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(r.C.musicDir(), 0o700); err != nil {
			return err
		}
		for _, e := range ents {
			raw, err := os.ReadFile(filepath.Join(src, e.Name()))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(r.C.musicDir(), e.Name()), raw, 0o600); err != nil {
				return err
			}
		}
	case "app-pid":
		// app-pid <id> save | same: the process survives a Shell restart.
		id, op, _ := strings.Cut(arg, " ")
		pid := r.C.AppPid(id)
		if pid == 0 {
			return fmt.Errorf("%s is not running", id)
		}
		if op == "save" {
			if r.pids == nil {
				r.pids = map[string]int{}
			}
			r.pids[id] = pid
			return nil
		}
		if was := r.pids[id]; was != pid {
			return fmt.Errorf("%s runs as pid %d, was %d: it was restarted", id, pid, was)
		}
	case "adopted":
		if !r.C.Adopted(strings.TrimSpace(arg)) {
			return fmt.Errorf("%s was not taken over from the previous Shell", arg)
		}
	case "mem-report":
		fmt.Fprintln(r.Out, MemReport())
	case "app-log":
		// app-log <app-id> <prefix>: the app's log line that starts so,
		// copied into the report (numbers an app measured on the device).
		id, prefix, _ := strings.Cut(strings.TrimSpace(arg), " ")
		var found string
		if _, ok := r.waitFor(func(string) bool {
			raw, _ := os.ReadFile(filepath.Join(r.C.cfg.RunDir, filepath.Base(id)+".log"))
			for _, l := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(l, prefix) || strings.HasPrefix(untimedLogLine(id, l), prefix) {
					found = l
				}
			}
			return found != ""
		}, 5000); !ok {
			return fmt.Errorf("no line %q in %s's log", prefix, id)
		}
		fmt.Fprintf(r.Out, "PHONE-APP-LOG: %s: %s\n", id, found)
	case "record":
		return r.record(arg)
	case "no-log":
		name, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
		return r.noLog(name, strings.TrimSpace(text))
	case "ime-kill":
		pid, err := r.C.IMEPid()
		if err != nil {
			return err
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			return err
		}
	case "svc-kill":
		return r.svcKill(strings.TrimSpace(arg))
	case "bt-kill":
		return r.btKill()
	case "wifi-kill":
		return r.wifiKill()
	case "unit-watchdog":
		return r.unitWatchdogStep(arg)
	case "unit-hang":
		return r.unitHang(arg)
	case "unit-log":
		return r.unitLog(arg)
	case "sms-kill":
		var wait func(cond func() bool) bool
		switch strings.TrimSpace(arg) {
		case "":
		case "wait":
			wait = func(cond func() bool) bool {
				_, ok := r.waitFor(func(string) bool { return cond() }, 15000)
				return ok
			}
		default:
			return fmt.Errorf("usage: sms-kill [wait]")
		}
		pid := r.smsStopped
		r.smsStopped = 0
		if err := r.C.SMSKill(pid, wait); err != nil {
			return err
		}
	case "sms-stop":
		// The supervisor would start the next smsd within a second of a
		// kill, before a runner a loaded machine holds up has looked at
		// what came meanwhile.
		if r.smsStopped != 0 {
			return fmt.Errorf("phone-smsd %d is stopped already", r.smsStopped)
		}
		pid, err := r.C.SMSStop()
		if err != nil {
			return err
		}
		r.smsStopped = pid
	case "alerts":
		rest, ms := lastNum(strings.TrimSpace(arg), 5000)
		want, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil {
			return fmt.Errorf("usage: alerts <n> [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return r.C.AlertsShown() == want }, ms); !ok {
			return fmt.Errorf("%d emergency alerts shown, want %d", r.C.AlertsShown(), want)
		}
	case "appstop", "appclear":
		id := strings.TrimSpace(arg)
		var gone error
		if r.C.ProcState(id) != ui.PlayStopped {
			if err := r.C.KillApp(id); errors.Is(err, os.ErrProcessDone) {
				gone = err
			} else if err != nil {
				return err
			}
		}
		// The process can be gone before the Shell has taken its exit in.
		ended := func(string) bool { a := r.C.appByID(id); return a == nil || !a.running }
		if _, ok := r.waitFor(ended, 5000); !ok {
			return fmt.Errorf("%s did not stop", id)
		}
		// Gone before the kill: an end for memory (the low-memory killer
		// ends a frozen app the round is about to stop) is what the step
		// wants; any other end, a crash, still fails it.
		if gone != nil {
			at, why, ok := r.C.EndedForMemory(id)
			if a := r.C.appByID(id); !ok && a != nil {
				return fmt.Errorf("%s had already ended, not for memory (%s): %v", id, a.exitedHow, gone)
			} else if !ok {
				return fmt.Errorf("%s had already ended: %v", id, gone)
			}
			fmt.Fprintf(r.Out, "  appstop %s: already ended for memory at %s (%s)\n", id, at.Format("15:04:05.000"), why)
		}
		r.C.ForgetTombstone(id)
		if cmd == "appclear" {
			if err := r.C.ClearAppData(id); err != nil {
				return err
			}
		}
	case "appkill":
		if err := r.C.KillApp(strings.TrimSpace(arg)); err != nil {
			return err
		}
	case "wifi-ap":
		// "metered": its DHCP server sends Android's metered hint (only
		// the simulated radios' can).
		f := strings.Fields(arg)
		if len(f) != 2 && (len(f) != 3 || f[2] != "metered") {
			return fmt.Errorf("wifi-ap <ssid> <passphrase> [metered]")
		}
		hint := ""
		if len(f) == 3 {
			hint = ui.MeteredHintDHCP
		}
		switch w := r.C.wifi.(type) {
		case *simWifi:
			w.addNetwork(f[0], f[1], hint)
		case *iwdRadio:
			if hint != "" {
				return fmt.Errorf("wifi-ap: iwd's access point sends no metered hint")
			}
			if err := w.startAP(f[0], f[1]); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no Wi-Fi")
		}
	case "wifi-join":
		rest, ms := lastNum(arg, 30000)
		f := strings.Fields(rest)
		if len(f) != 2 || r.C.wifi == nil {
			return fmt.Errorf("usage: wifi-join <ssid> <passphrase> [ms] (with Wi-Fi)")
		}
		// iwd knows an access point that came up a moment ago only after a
		// scan (which state starts): a failed connect is tried again.
		w := r.C.wifi
		var l wifiLink
		var res chan error
		var next time.Time
		err := errors.New("not tried")
		if _, ok := r.waitFor(func(string) bool {
			if l, _ = w.link(); l.ssid == f[0] && l.addr != "" {
				return true
			}
			select {
			case err = <-res:
				res, next = nil, time.Now().Add(3*time.Second)
			default:
			}
			if res == nil && l.ssid != f[0] && time.Now().After(next) {
				res = make(chan error, 1)
				go func() {
					_, _ = w.state()
					res <- w.connect(f[0], ui.WifiArgs{SSID: f[0], Passphrase: f[1]})
				}()
			}
			return false
		}, ms); !ok {
			return fmt.Errorf("on %q with address %q, want %q with an address (connect: %v; %s)", l.ssid, l.addr, f[0], err, wifiSeen(w))
		}
		// As wifi.connect does.
		r.C.netMoved()
		fmt.Fprintf(r.Out, "PHONE-WIFI: on %q at %s\n", l.ssid, l.addr)
	case "wifi-boot":
		return r.wifiBootStep(arg)
	case "wifi-forget":
		if r.C.wifi == nil {
			return errors.New("wifi-forget: no Wi-Fi")
		}
		if err := r.C.wifi.forget(strings.TrimSpace(arg)); err != nil {
			return err
		}
		// As wifi.forget does.
		r.C.netMoved()
	case "wifi-eap-ap":
		f := strings.Fields(arg)
		if len(f) != 4 {
			return fmt.Errorf("wifi-eap-ap <ssid> <user> <password> <domain>")
		}
		switch w := r.C.wifi.(type) {
		case *simWifi:
			w.addEnterprise(f[0], f[1], f[2], f[3])
		case *iwdRadio:
			if err := w.startEAP(eapTestDir, f[0], f[1], f[2], f[3]); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no Wi-Fi")
		}
	case "wifi-psk-ap":
		f := strings.SplitN(strings.TrimSpace(arg), " ", 4)
		if len(f) != 4 || f[0] != "wpa2" && f[0] != "wpa3" || f[1] != "2.4" && f[1] != "5" || strings.TrimSpace(f[3]) == "" {
			return fmt.Errorf("wifi-psk-ap wpa2|wpa3 2.4|5 <passphrase> <ssid>")
		}
		switch w := r.C.wifi.(type) {
		case *simWifi:
			w.addNetwork(f[3], f[2], "")
		case *iwdRadio:
			if err := w.startPSK(eapTestDir, f[3], f[2], f[0] == "wpa3", f[1] == "5", r.C.locale.wifiCountry); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no Wi-Fi")
		}
	case "wifi-sim-own":
		w, ok := r.C.wifi.(*simWifi)
		switch {
		case !ok:
			return fmt.Errorf("wifi-sim-own: no simulated Wi-Fi")
		case r.wifiBack != nil:
			return fmt.Errorf("wifi-sim-own: earlier access points are away already")
		}
		back, err := w.ownOnly()
		if err != nil {
			return fmt.Errorf("wifi-sim-own: %v", err)
		}
		r.wifiBack = back
	case "wifi-join-cut-in":
		// A join that interrupts another still authenticating: the
		// station on its way to the hostapd access point's network
		// (wifi-psk-ap), whose hostapd is held so it answers no
		// authentication, when the Shell joins ssid as Settings does.
		// iwd says the station set out before the kernel authenticates
		// (under load a join then interrupted nothing), so the join
		// waits for the kernel's line. mac80211 gives such an
		// authentication up within a second or so, and a join that
		// comes after it interrupts nothing: up to three tries, each
		// after ssid's access point let the phone go (leaveAP). iwd
		// lists an access point that came up a moment ago only after a
		// scan (which state starts).
		rest, ms := lastNum(arg, 30000)
		f := strings.Fields(rest)
		w, ok := r.C.wifi.(*iwdRadio)
		if len(f) != 2 || !ok || w.klog == nil {
			return fmt.Errorf("usage: wifi-join-cut-in <ssid> <passphrase> [ms] (with iwd)")
		}
		held := w.apNet()
		listed := func() bool {
			_, ok := r.waitFor(func(string) bool { _, _ = w.state(); return w.listed(held, f[0]) }, 15000)
			return ok
		}
		if held == "" || !listed() {
			return fmt.Errorf("iwd lists no %q or %q (%s)", held, f[0], wifiSeen(w))
		}
		defer func() { _ = w.holdAP(false) }()
		var given bool
		var l wifiLink
		for try := 1; !given && try <= 3; try++ {
			restarted, err := w.leaveAP(f[0], f[1], time.Now().Add(time.Duration(3000*max(1, r.Scale))*time.Millisecond))
			if err != nil {
				return fmt.Errorf("leaving %q (try %d): %v", f[0], try, err)
			}
			if restarted {
				fmt.Fprintf(r.Out, "PHONE-WIFI: %q's access point kept the phone after it left (try %d): it went down and up again\n", f[0], try)
				if !listed() {
					return fmt.Errorf("iwd lists no %q or %q after its access point came up again (%s)", held, f[0], wifiSeen(w))
				}
			}
			if given, l, err = r.cutIn(w, held, f[0], f[1], try, ms); err != nil {
				return err
			}
		}
		r.C.netMoved()
		fmt.Fprintf(r.Out, "PHONE-WIFI: on %q at %s (an authentication given up: %v)\n", l.ssid, l.addr, given)
	case "wifi-ap-off":
		switch w := r.C.wifi.(type) {
		case *simWifi:
			w.removeNetwork(strings.TrimSpace(arg))
		case *iwdRadio:
			return w.stopPSK(strings.TrimSpace(arg))
		default:
			return fmt.Errorf("no Wi-Fi")
		}
	case "hotspot-client", "hotspot-client-off", "hotspot-ping", "hotspot-share", "wifi-client", "wifi-client-off",
		"hotspot-traffic", "hotspot-seen", "hotspot-ap", "hotspot-usage", "hotspot-pass", "hotspot-report":
		return r.hotspotStep(cmd, arg)
	case "switch-send", "files":
		return r.switchStep(cmd, arg)
	case "scan-code", "scan-tries", "scan-report":
		return r.scanStep(cmd, arg)
	case "clock-at", "clock-reset", "clock-machine", "clock-back", "calendar-import", "calendar-undo", "scheduled", "notified":
		return r.calendarStep(cmd, arg)
	case "radio":
		rest, ms := lastNum(arg, 8000)
		f := strings.Fields(rest)
		if len(f) != 2 || (f[1] != "on" && f[1] != "off") {
			return fmt.Errorf("usage: radio wifi|bt|bt-search|cell on|off [ms]")
		}
		want := f[1] == "on"
		on := func() (bool, error) {
			switch {
			case f[0] == "wifi" && r.C.wifi != nil:
				st, err := r.C.wifi.state()
				return st.Enabled, err
			case f[0] == "bt" && r.C.bt != nil:
				st, err := r.C.bt.state()
				return st.Enabled, err
			case f[0] == "bt-search" && r.C.bt != nil:
				st, err := r.C.bt.state()
				return st.Discovering, err
			case f[0] == "cell" && r.C.tel != nil:
				return r.C.tel.Radio, nil
			}
			return false, fmt.Errorf("no %s", f[0])
		}
		var now bool
		var err error
		if _, ok := r.waitFor(func(string) bool { now, err = on(); return err == nil && now == want }, ms); !ok {
			return fmt.Errorf("%s is on: %v (%v), want %v", f[0], now, err, want)
		}
	case "data-cut":
		rest, ms := lastNum(arg, 5000)
		want := strings.TrimSpace(rest)
		if r.C.traffic == nil {
			return fmt.Errorf("no firewall")
		}
		var got []string
		if _, ok := r.waitFor(func(string) bool {
			got, _ = r.C.traffic.fw.Cut(cutMobile)
			return (want == "none" && len(got) == 0) || (len(got) == 1 && got[0] == want)
		}, ms); !ok {
			return fmt.Errorf("the firewall closes %v, want %s", got, want)
		}
	case "vpn-file", "vpn", "vpn-peer", "vpn-check", "vpn-drop", "vpn-net", "vpn-route", "vpn-lock":
		return r.vpnStep(cmd, arg)
	case "cell-veth", "cell-link":
		return r.cellStep(cmd, arg)
	case "first-clock":
		return r.firstClockStep(arg)
	case "setup":
		return r.setupStep(arg)
	case "carddav-server", "carddav-book", "carddav-card", "carddav-has", "carddav-net", "carddav-contact", "carddav-group", "caldav-event", "caldav-delete", "caldav-has",
		"caldav-schedule", "caldav-invite", "caldav-reply", "caldav-sent", "caldav-inbox", "account-code", "account-device", "account-revoke":
		return r.accountStep(cmd, arg)
	case "parent-server", "parent-bind", "parent-policy", "parent-report", "parent-locate", "parent-unbind", "parent-bound",
		"parent-asked", "parent-answer", "parent-purchases", "parent-purchase", "parent-reset", "parent-consent", "parent-consented":
		return r.familyStep(cmd, arg)
	case "bt-push", "bt-pull":
		name, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if cmd == "bt-push" && (name == "" || text == "") {
			return fmt.Errorf("usage: bt-push <name> <text>")
		}
		return r.C.peerRun(cmd == "bt-pull", name, strings.ReplaceAll(text, `\n`, "\r\n"))
	case "file-put":
		name, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
		clean, err := cleanFileName(name)
		if err != nil || text == "" {
			return fmt.Errorf("usage: file-put <name> <text>")
		}
		f, err := r.C.files.add(clean, []byte(strings.ReplaceAll(text, `\n`, "\r\n")), r.C.now())
		if err == nil {
			r.C.log.Printf("selftest: file %s (%s) put into Files", f.ID, f.Name)
		}
		return err
	case "photo-put":
		name, size, _ := strings.Cut(strings.TrimSpace(arg), " ")
		ws, hs, _ := strings.Cut(size, "x")
		w, werr := strconv.Atoi(ws)
		h, herr := strconv.Atoi(hs)
		if name == "" || werr != nil || herr != nil || w <= 0 || h <= 0 || w > maxPhotoSide || h > maxPhotoSide {
			return fmt.Errorf("usage: photo-put <name> <w>x<h> (at most %d a side)", maxPhotoSide)
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, samplePhoto("gen:"+name, w, h), &jpeg.Options{Quality: 90}); err != nil {
			return err
		}
		it, err := r.C.media.add(b.Bytes(), name, r.C.now().AddDate(0, 0, -30))
		if err == nil {
			r.C.log.Printf("selftest: photo %s (%s, %dx%d, %d bytes) put into the album", it.ID, name, w, h, it.Size)
		}
		return err
	case "photo-sample":
		return r.photoSample(arg)
	case "photo-shown":
		return r.photoShown(arg)
	case "photo-drop":
		name := strings.TrimSpace(arg)
		for _, it := range append([]*mediaItem(nil), r.C.media.items...) {
			if it.Name == name {
				r.C.media.remove(it)
			}
		}
	case "bt-peer-result":
		rest, ms := lastNum(arg, 15000)
		want, text, _ := strings.Cut(strings.TrimSpace(rest), " ")
		var res *peerResult
		if _, ok := r.waitFor(func(string) bool { res = r.C.peerDone(); return res != nil }, ms); !ok {
			return fmt.Errorf("the device's transfer has not ended")
		}
		var refused obex.ResponseError
		switch {
		case want == "ok" && res.err != nil:
			return fmt.Errorf("the device's transfer failed: %v", res.err)
		case want == "refused" && !errors.As(res.err, &refused):
			return fmt.Errorf("the device's transfer was not refused: %v", res.err)
		case text != "" && !strings.Contains(res.book, text):
			return fmt.Errorf("the phone book lacks %q:\n%s", text, res.book)
		}
	case "bt-audio-source":
		_, ms := lastNum(arg, 20000)
		return r.btAudioSource(ms)
	case "bt-inquiry":
		rest, ms := lastNum(arg, 25000)
		want := strings.TrimSpace(rest)
		if want != "yes" && want != "no" {
			return fmt.Errorf("usage: bt-inquiry yes|no [ms]")
		}
		return r.btInquiry(want == "yes", ms)
	case "bt-bridge":
		return r.btBridgeStep(arg)
	case "hal-host":
		return r.halHostStep(arg)
	case "hal-radio":
		return r.halRadioStep(arg)
	case "sensor-hal":
		return r.sensorHalStep(arg)
	case "audio-hal":
		return r.audioHalStep(arg)
	case "decoders":
		return r.decodersStep(arg)
	case "web-sound":
		return r.webSoundStep(arg)
	case "tee-ta":
		return r.teeTAStep(arg)
	case "tee-clients":
		return r.teeClientsStep(arg)
	case "keystore-tee":
		return r.keystoreTEEStep(arg)
	case "tee-data":
		return r.teeDataStep(arg)
	case "tee-reset":
		return r.teeResetStep(arg)
	case "tee-pin":
		return r.teePINStep(arg)
	case "tee-pin-enroll":
		return r.teePINEnrollStep(arg)
	case "tee-pin-reboot":
		return r.teePINRebootStep(arg)
	case "datakeys-tee":
		return r.datakeysTEEStep(arg)
	case "boardprobe":
		return r.boardprobeStep(arg)
	case "cryptbench":
		return r.cryptbenchStep(arg)
	case "speech-unit":
		return r.speechUnitStep(arg)
	case "credential":
		return r.credentialStep(arg)
	case "sealed":
		return r.sealedStep(strings.TrimSpace(arg))
	case "bt-peer-got":
		rest, ms := lastNum(arg, 10000)
		name, text, _ := strings.Cut(strings.TrimSpace(rest), " ")
		var got []byte
		if _, ok := r.waitFor(func(string) bool { got = r.C.peerGot(name); return got != nil }, ms); !ok || !strings.Contains(string(got), text) {
			return fmt.Errorf("the device got %q as %s, want %q in it", got, name, text)
		}
	case "bt-peer-code":
		code := strings.TrimSpace(arg)
		if code == "" || strings.ContainsAny(code, " \t") {
			return fmt.Errorf("usage: bt-peer-code <code>|none")
		}
		if _, ok := r.C.bt.(obexPeer); !ok {
			return fmt.Errorf("no Bluetooth")
		}
		if code == "none" {
			code = ""
		}
		r.C.radios.obex.setCode(code)
	case "bt-keyboard", "bt-keyboard-type", "bt-screen", "bt-giveup", "bt-gone":
		b, ok := r.C.bt.(*simBT)
		if !ok {
			return fmt.Errorf("%s: only on the simulated radio", cmd)
		}
		a := strings.TrimSpace(arg)
		switch cmd {
		case "bt-keyboard":
			b.addKeyboard(a)
			return nil
		case "bt-screen":
			b.addPeer(a, true)
			return nil
		case "bt-giveup":
			return b.giveUpPairing()
		case "bt-gone":
			return b.removePeer(a)
		}
		n, err := strconv.Atoi(a)
		switch {
		case a == "enter":
			n = -1
		case err != nil || n < 0:
			return fmt.Errorf("usage: bt-keyboard-type <n>|enter")
		}
		return b.typeOnKeyboard(n)
	case "bt-peer":
		return r.btPeer(strings.TrimSpace(arg))
	case "bt-pair":
		return r.btPair(arg)
	case "bt-oldphone":
		shape, name, _ := strings.Cut(strings.TrimSpace(arg), " ")
		ph, err := btphone.New(shape)
		if err != nil || strings.TrimSpace(name) == "" {
			return fmt.Errorf("usage: bt-oldphone android|iphone <name> (%v)", err)
		}
		switch b := r.C.bt.(type) {
		case *simBT:
			r.C.radios.obex.asks(ph)
			b.addOldPhone(strings.TrimSpace(name), ph)
		case *bluezRadio:
			if err := b.setOldPhone(strings.TrimSpace(name), ph); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no Bluetooth")
		}
	case "bt-oldphone-allow":
		a := strings.TrimSpace(arg)
		if a != "yes" && a != "no" {
			return fmt.Errorf("usage: bt-oldphone-allow yes|no")
		}
		return r.C.radios.obex.answer(a == "yes")
	case "lowmem-kill":
		if err := r.C.EndInBackground(strings.TrimSpace(arg)); err != nil {
			return err
		}
	case "ended-itself":
		// ended-itself <app-id> [ms]: the app the Shell last asked to end
		// has exited by itself, not killed once its grace was up.
		id, ms := lastNum(strings.TrimSpace(arg), 8000)
		id = strings.TrimSpace(id)
		if _, ok := r.waitFor(func(string) bool { ended, _ := r.C.EndedItself(id); return ended }, ms); !ok {
			return fmt.Errorf("%s was not asked to end, or has not exited", id)
		}
		if _, itself := r.C.EndedItself(id); !itself {
			return fmt.Errorf("%s did not end by itself: killed once its grace was up", id)
		}
	case "appterm":
		id, ms := lastNum(strings.TrimSpace(arg), int(stopGrace/time.Millisecond))
		id = strings.TrimSpace(id)
		last := func() CrashRecord {
			if cs := r.C.Crashes(); len(cs) > 0 {
				return cs[len(cs)-1]
			}
			return CrashRecord{}
		}
		before, t0 := last(), time.Now()
		var proc *os.Process
		if a := r.C.appByID(id); a != nil {
			proc = a.proc
		}
		if err := r.C.TermApp(id); err != nil {
			return err
		}
		// the process signalled: a job may start the app again at once (the calendar's reminders, 23 ms later)
		ended := func(string) bool { a := r.C.appByID(id); return a == nil || !a.running || a.proc != proc }
		if _, ok := r.waitFor(ended, ms); !ok {
			return fmt.Errorf("%s still running %v after SIGTERM", id, time.Since(t0).Round(time.Millisecond))
		}
		fmt.Fprintf(r.Out, "PHONE-APP-TERM: %s: ended %d ms after SIGTERM\n", id, time.Since(t0).Milliseconds())
		if l := last(); l.App == id && !l.Time.Equal(before.Time) {
			return fmt.Errorf("%s ended on SIGTERM as a crash: %s", id, l.Reason)
		}
	case "saved", "revived", "revoked":
		id, ms := lastNum(arg, 8000)
		id = strings.TrimSpace(id)
		check := map[string]func(string) bool{"saved": r.C.HasSavedState, "revived": r.C.Revived, "revoked": r.C.Revoked}[cmd]
		if _, ok := r.waitFor(func(string) bool { return check(id) }, ms); !ok {
			return fmt.Errorf("%s: not %s", id, cmd)
		}
	case "appstate":
		rest, ms := lastNum(arg, 8000)
		f := strings.Fields(rest)
		if len(f) != 2 {
			return fmt.Errorf("usage: appstate <app-id> <frozen|running|stopped> [ms]")
		}
		// The process can be gone before the Shell has taken its exit in
		// (appstop): the next step acts on what the Shell has, a part's
		// boundary or the switcher's tombstone.
		state := func() string {
			s := r.C.ProcState(f[0])
			if a := r.C.appByID(f[0]); s == ui.PlayStopped && a != nil && a.running {
				return "gone, its exit not yet taken in"
			}
			return s
		}
		var seen stateTrail
		if _, ok := r.waitFor(func(string) bool {
			s, pid := state(), 0
			if a := r.C.appByID(f[0]); a != nil && a.running && a.proc != nil {
				pid = a.proc.Pid
			}
			seen.add(s, pid)
			return s == f[1]
		}, ms); !ok {
			return fmt.Errorf("%s is %s, want %s (in the wait: %s)", f[0], state(), f[1], seen)
		}
	case "snap":
		f := strings.Fields(arg)
		if len(f) == 0 || len(f) > 3 || slices.ContainsFunc(f[1:], func(s string) bool { return s != "busy" && s != "toast" }) ||
			len(f) == 3 && f[1] == f[2] {
			return fmt.Errorf("usage: snap <name> [busy] [toast]")
		}
		name := f[0]
		if err := r.busySettled(name, slices.Contains(f[1:], "busy")); err != nil {
			return err
		}
		r.stillsSettled(name)
		if slices.Contains(f[1:], "toast") {
			back, err := r.holdToast()
			if err != nil {
				return err
			}
			defer back()
		} else if err := r.toastSettled(name); err != nil {
			return err
		}
		return r.snapshot(name)
	default:
		return fmt.Errorf("unknown step %q", cmd)
	}
	return nil
}
