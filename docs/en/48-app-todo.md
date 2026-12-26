> English translation of [the Chinese original](../48-app-todo.md). The Chinese text is authoritative; keep both in sync.

# App-layer work for contributors

> What is not done yet in the built-in apps (`apps/`: Phone, Messages, Contacts, Settings, Gallery, the store's app, Clock, Calculator and the rest), the examples (`examples/`) and the SDK's conveniences for apps, one entry per piece of work, ordered by its value to users: what is missing and why it matters to someone with a keypad phone, where to start in the code, how to test it, and how big it is. The system (the Shell, the services, the renderer, the web view, the kernel, the images) is not listed here; where an entry needs a piece of it too, the entry says so.
> Status: every entry is **not implemented**; each was checked against the code when it was written down.

**The rule for maintainers**: app-layer work found while building the system is written down here as an entry instead of being done then. An entry says what is missing and why it matters, where to start, how to test it and how big it is; no dates, no promises. It goes under its app, in the order of its value to users. Whoever finishes an entry deletes it in the same pull request. The section numbers here change as entries come and go: other documents link to this file, never to its section numbers, and entries point to each other by title, not by number.

## 0. How to use this list

- **Size**: **small**, a day or two in one app; **medium**, a few days, perhaps in a second app or the SDK as well; **large**, it needs a design first and touches an interface of the system: agree on it in an issue before writing code. **Good first**: can be done without knowing the Shell's insides first. **Keypad**: matters most on a phone with keys and no touch screen. The same apps run on every phone, and none of the three reference phones (ref-t9, ref-qwerty, ref-flip) has a touch screen ([24](24-sku-framework.md) §9.2.1).
- Before you start: read [38](38-contributing.md) §1 (the sign-off, translations, documents), and say in an issue which entry you are taking, so that two people do not do the same one.
- Tests: a fix comes with a test that fails without it, a new behaviour with tests of its own. Go apps: `go test ./apps/<app>`; TypeScript apps and examples: `kario test` in their directory ([34](34-app-tutorial.md) §9); selftest cases go into `shell/selftest.script` and the case table of [13](13-prototype.md) §5, and run with `make selftest ONLY='<case name>'` (how to write them: [40](40-testing.md) §2). Text on the screen goes through `tr.T` or `tr()`, with zh-Hans, zh-Hant and es (`python3 scripts/i18n-check.py`). What CI will run: `python3 scripts/ci-plan.py --base origin/main` ([38](38-contributing.md) §7).
- Trying it with keys alone: `make preview` is the 12-key bar phone at the reference phones' screen size (480×640), `make preview DEVICE=bar-qwerty` a QWERTY one; go through every page with the arrow keys, OK, the soft keys and the digits alone.

| § | Work | Size | Good first | Keypad |
|------|------|------|------|------|
| 1.1 | Messages: recording a voice note and sending it in an MMS | large | | ✓ |
| 1.2 | Messages: playing voice notes and videos received in an MMS | medium | | |
| 1.3 | Messages: links in an MMS subject, Chinese domain names and rarer top-level domains written without `https://` | small | | ✓ |
| 2.1 | Every app: pages at Larger text | medium | ✓ | ✓ |
| 2.2 | Every app: picking one of a few values not yet on a choice row | medium | ✓ | ✓ |
| 5.1 | SDK: a still frame of a picked video | medium | | |
| 7.1 | Mini-programs: uploads, downloads and WebSocket | large | | |
| 8.1 | Store app: a broken download goes on where it stopped | large | | |
| 8.2 | Store app and Settings: a download's progress row, not re-read by the screen reader every second | small | ✓ | ✓ |
| 9.1 | Browser: keys in windows a page writes into, new windows of links and forms | medium | | |
| 9.2 | Browser: reading mode taking the text from the open page | medium | | ✓ |
| 10.1 | Settings: the Appearance preview in sight on short landscape screens | medium | | ✓ |

## 1. Messages

### 1.1 Recording a voice note and sending it in an MMS

- **Missing**: Messages cannot record a voice note. The system has AMR-NB's encoder (Go's `audio/amr`: `amr.NewWriter`, `amr.Encode`, and the program `phone-amrenc`; [11](11-platform-architecture.md) §18.1, "What records"), but only the system can use it: no call lets an app record from phone-audiod and get `audio/amr` back to hand to `sms.send`. `audio.record` gives raw 48 kHz samples only ([22](22-developer-api.md) §4.3), and `sms.send`'s `media` takes only photos of the library (`media:<id>`, at most 5, `shell/mmsshell.go`).
- **Why it matters**: typing on a 12-key pad is slow, saying it is quick; an `audio/amr` in an MMS is received by every phone, with nothing for the other person to install.
- **Where to start**: two halves. The system's half, agreed in an issue first: a new capability or a new version of `audio.record` ([22](22-developer-api.md) §2.3) where the Shell records and encodes and hands the recording to the app (as a file with the reply, [22](22-developer-api.md) §7) or, as with photos, gives it an ID `sms.send`'s `media` takes; in the foreground only, with the `microphone` permission; refused where the image has no AMR encoder (the patent switch: the `patented-encoders:` line of `/usr/share/phone/codecs`, which Go's `media/codecs` reads), and the app then does not offer it. The app's half in `apps/messages/main.go`: "Record a voice note" in a conversation's Options, a recording page (the length, stop, record again, send), sent as an `audio/amr` part. phone-audiod's microphone is still simulated (a real recording device is **not implemented**, [20](20-audio.md)), so both halves are built and tested on the developer machine first.
- **Test**: `go test ./apps/messages` recording one against a fake system and sending it, the part's type and size right; the system's half with tests of its own in `shell`, a refusal on an image without the encoder included; a selftest case; the documents [19](19-core-apps.md), [22](22-developer-api.md) §4.3 and [32](32-messaging.md).
- **Size**: large · keypad.

### 1.2 Playing voice notes and videos received in an MMS

- **Missing**: pictures received in an MMS show in the conversation, but a voice note (`audio/amr`) or a video shows only a line "Attachment: name (type, size)" and cannot be played (the message bubble in `apps/messages/main.go`). The Shell puts only a received `image/` part into the media library and gives it a `media` (`shell/mmsshell.go`); the app cannot reach the other parts.
- **Why it matters**: a voice note nobody can hear is a message lost; sending them (the entry above) without playing them is half the work.
- **Where to start**: the system's half, agreed in an issue first: a way for the app to play one part of a message, for instance handing voice notes and videos to the media library as pictures are, with a `media`, then the existing `audio.play {media}` and `video.open {media}` ([22](22-developer-api.md) §4.3, §4.6). The app's half: "Play" and "Pause" on that part of the bubble, its progress while it plays; calls in progress and silent mode as the system's sound rules have them ([20](20-audio.md)).
- **Test**: `go test ./apps/messages`: an MMS with a voice note received, "Play" making the right call; `shell`'s tests: the part handed over, and no other app reaching it; the documents [19](19-core-apps.md) and [32](32-messaging.md).
- **Size**: medium.

### 1.3 Links in an MMS subject, Chinese domain names and rarer top-level domains written without `https://`

- **Missing**: a message's "Open link" in its Options finds links in the message's text only (`messageLinks` in `apps/messages/links.go`), so a link in an MMS subject is not found. A link written without `http://` or `https://` is found only when it starts with `www.` or ends in one of 34 common top-level domains (`linkTLDs`): Chinese domain names (例子.中国) and other top-level domains are not; of two links with only a comma between them (`a.com,b.com`) only the second is found.
- **Why it matters**: delivery and bank messages often write their links without `https://`; a link not found has to be copied into the browser letter by letter.
- **Where to start**: the app's half is in `apps/messages/links.go`. Before it opens a link the system checks that the link is in that message's text and starts where a link may start (`linkInText` and `midLink` in `shell/links.go`, [22](22-developer-api.md) §1.1 `link.open`), and both sides must agree on where a link may start: links in the subject and Chinese domain names change both sides together; say so in an issue first.
- **Test**: `go test ./apps/messages` (new examples in `TestMessageLinks`); with the Shell's side changed, `go test -run LinkOpen ./shell`; the document [19](19-core-apps.md).
- **Size**: small · keypad.

## 2. Every app

### 2.1 Pages at Larger text

- **Missing**: Settings › Display and brightness › Large text has three steps (Standard, Large, Larger), and the 12-key phones' setup wizard has the step too ([19](19-core-apps.md) §1.7). The system's dialogs wrap at Larger, but the built-in apps' own pages have not been gone through page by page at Larger: nobody has looked for text cut short (ending in "…"), subtitles pushed out or rows that do not fit.
- **Why it matters**: 12-key phones are mostly bought for eyes that need help, and Larger is just what their users turn on.
- **Where to start**: `make preview` (the 12-key phone, 480×640), Larger turned on in Settings, then app by app and page by page. The fixes: shorter text; `wrap` for rows to be read whole (`Wrap` on `ui.Node`: the title and subtitle wrap instead of being cut); a TypeScript app can also show all its pages at once with `kario preview`'s `largeText` ([29](29-app-development.md) §5.2). One pull request per app.
- **Test**: soft-key labels and page titles are checked by `cd paint && cargo test --release fits`; the text inside a page has no automatic check: put screenshots from before and after in the pull request, and the maintainers record the pixel baselines again (`make pixel-baselines`, [40](40-testing.md)).
- **Size**: medium (small per app) · good first · keypad.

### 2.2 Picking one of a few values not yet on a choice row

- **Missing**: picking one of at most 8 values, the standard is the choice row: OK or a tap opens the values beside the row, on the value in force ([22](22-developer-api.md) §9.7, [26](26-design-system.md) §9). Settings' "Auto lock" and the like, Calendar's editor and Contacts' 「存到」 (Save to) already are; these are not yet:
  - Rows where OK steps to the next value (← → back and forth): the Settings Appearance page's own rows (`appearance.go`: Accent colour, Page transitions, Wallpaper style, Clock style, Icon style, to change like the others: OK opens the values beside the row, ← → still step one a press; its "Animations" and "Large text" are the Display page's two rows, which changed with it). With five or six values it takes several presses, and the values are never seen together. Settings' "Animations" (`menu.go`), "Refresh rate" (`display.go`), the choices in Accessibility (`a11y.go`), "Lock after screen off" (`security.go`), the hotspot (`hotspot.go`), data usage (`datausage.go`), enterprise Wi-Fi's EAP method and access points (`radios.go`, `apn.go`) and the choice settings an app declares in its manifest (`main.go`) became choice rows on 2026-12-25, keeping ← → (wt-settingschoicerows).
- **Why it matters**: on a keypad phone, seeing all the values at once and picking one with a press is quicker than opening a page or stepping through them; the same kind of choice looks the same everywhere.
- **Where to start**: Go with `sdk.ChoiceRow` (of more than 8 values it gives `sdk.Open`, which the app answers with the page `sdk.ChoicePage`), TypeScript with KarioUI's `Choice`. A selftest case picks in the menu beside the row with `pick <value>` ([40](40-testing.md) §2, as Wallet's two rows do). Rows stepping with ← →: keep ← → (one value a press, quick) and make OK open the menu; Appearance's page too.
- **Test**: each app's tests look at the row's `Actions` (one per value, the one in force `Checked`, none `Primary`), failing on the old code; the selftest cases touched run with `make selftest ONLY='<case>'`; with the focus on such a row the centre soft key turns from 「选择」 (Choose), 「下一项」 (Next option) or 「下一个」 (Next) into 「菜单」 (Menu), and the pixel baselines touched are re-recorded by a maintainer.
- **Size**: medium (small per app) · good first · keys.

## 3. Clock

Nothing open in the Clock at present.

## 4. Gallery

Nothing open in the Gallery at present.

## 5. For app developers: the SDK and KarioUI

### 5.1 SDK: a still frame of a picked video

- **Missing**: an app gets a video from `media.pick@2` (`kind: "video"`: the file as it is and its entry, `mime`, `size`, `len_ms`, `w`, `h`, [22](22-developer-api.md) §4.6) but none of its frames: `video.open` hands the picture only to a `media` node, and the app gets no pixels. The system can take one: the Gallery's grid shows a video by a frame the Shell takes (`shell/thumbs.go`, `askVideo` in `shell/video.go`).
- **Why it matters**: a chat app sending a video gives the other person a poster, so that they know what it is before it downloads; today an app can only send none, or decode the video itself (an app has no decoder, and should not).
- **Where to start**: agree on the interface in an issue first: a new capability `media.thumb` (`{media, max_side}`, say, handing over a JPEG as a file with the reply, only for a video the app can see), or a still frame in `media.pick@2`'s entry. A new capability means: its name and level in `ui/caps.go` ([22](22-developer-api.md) §2.3), the Shell's permission table (`shell/broker.go`), `go run ./tools/tsgen`, the table of [22](22-developer-api.md) §4.6, and a probe of the compatibility suite ([22](22-developer-api.md) §11).
- **Test**: `shell`'s tests (a frame of a video the app can see, a refusal for one it cannot, `max_side`'s bounds); a helper with its tests in the Go and TypeScript SDKs; the chat sample's tests if it uses it.
- **Size**: medium.

## 7. The mini-program host

### 7.1 Uploads, downloads and WebSocket

- **Missing**: `phone.request` has `abort`, `complete` and binary answers (`responseType: "arraybuffer"`), but there are no uploads and downloads (`uploadFile`, `downloadFile`) and no WebSocket yet ([22](22-developer-api.md) §9.5).
- **Why it matters**: mini-programs moved over from WeChat use them often: uploading a photo, downloading a ticket, an order's status as it changes.
- **Where to start**: `apps/miniapp/request.go` and `apps/miniapp/runtime.js`; tasks and `abort()` as `phone.request` has them (the host stops the transfer by the number the runtime gives it and frees its place at once). For each, first agree on its limits in an issue (size, concurrency, only the declared server, no redirects), as strict as the present rules (the table of [22](22-developer-api.md) §9.5); the review rule is in [33](33-app-guidelines.md) §2.6. One pull request each.
- **Test**: as `apps/miniapp/request_test.go` (`TestRequestGoesNowhereElse`, `TestRequestAnswerIsBounded`, `TestRequestAbortFreesItsPlace` and the others): none of them reaches another server, each has a limit, going over it fails, and an aborted one frees its place at once.
- **Size**: large.

## 8. The store app

### 8.1 A broken download goes on where it stopped

- **Missing**: when the store app downloads a package and the connection breaks, or nothing comes for 30 s, the download fails ([07](07-ecosystem-and-store.md) §4.1, "Listing and download"); pressing Install or Update again downloads it from the start: a 32 MiB package cut off at 20 MiB loses those 20 MiB. The app keeps no partial file and sends no `Range`.
- **Why it matters**: keypad phones are often used where the signal is weak or changes cells on the move, and data costs money; a large app may never finish on such a link.
- **Where to start**: two halves. The system half is in the store server (kario-storesrv): it thins the package or makes the delta for each request and writes it out, without `Range`; first agree in an issue how one download gets the same bytes every time (for example by keeping a built package for a while under the app, version, the phone's architecture and the version it comes from, sent with `http.ServeContent` and an `ETag`). The app half is in `apps/store/main.go`'s download and `apps/store/fetch.go`: keep the partial file, ask again with `Range` and `If-Range`, and start over when the answer is not 206; when it is complete, check the catalogue's digest as now, and delete it and download again if it does not match.
- **Test**: with `apps/store/download_test.go`'s fake store: cut off halfway, the second press downloads only the rest, and the installed package's digest is right; a server whose package changed (another `ETag`) gives a download from the start; `go test ./apps/store`; the server half has its own tests.
- **Size**: large.

### 8.2 A download's progress row, not re-read by the screen reader every second

- **Missing**: while the store app downloads a package, its catalogue row says "Downloading 45% (14.4 / 32 MB)", refreshed about every second or every 5% ([07](07-ecosystem-and-store.md) §4.1, "Listing and download"). After Install the focus stays on that row, and the screen reader reads a focused row again when its subtitle changes, cutting off what it was reading: a screen reader user downloading a 32 MB app over weak 4G for minutes hears the row's start again about every second, and may never hear the percentage. Settings › System update's "N% done" row does the same.
- **Why it matters**: screen reader users know how far a download is only by listening; keypad phones are often used where the signal is weak, and a download takes minutes.
- **Where to start**: each of the two apps changes its own row, the Shell is unchanged: while the progress changes, the row gives the reader a coarser label (`A11yLabel`, [22](22-developer-api.md) §3: its title and the progress in 25% steps), which the reader reads again only when it changes, about 4 times a download; the subtitle on the screen still refreshes each time. The store's is its catalogue row in `apps/store/main.go`, Settings' the System update row in `apps/settings/main.go`.
- **Test**: each app's tests check the row's `A11yLabel`: unchanged from 1% to 24%, changed once at 25%, while the subtitle still changes each time, failing on the old code; `go test ./apps/store ./apps/settings`.
- **Size**: small · good first · keypad.

## 9. The browser

The browser has more than one page open ([14](14-tui-route-and-app-framework.md) §5, "The browser's pages", `apps/browser/pages.go`); these are what that step left out.

### 9.1 Keys in windows a page writes into, new windows of links and forms

- **Missing**: new windows a page opens with `window.open` open in new pages in the browser and stay tied to the page that opened them (`window.opener`, postMessage; when the page in one closes itself with `window.close()` the browser closes that page), blank windows the page writes into and blob: windows too (2026-12-25, wt-webblankwindow, **not tried on a phone**, [14](14-tui-route-and-app-framework.md) §5, "Navigation and security"). But the arrows do not move the ring in such a window (seen in the developer machine's container), nor in a new page a page of the same site opened with `window.open` (seen in the selftest on 2026-12-25; so since wt-webopener). New windows to data: addresses are not opened: WebKit loads no data: address in a top-level window a page opened (`allow-top-navigation-to-data-urls` is off), so it would be an empty page. `target=_blank` links (those saying `rel=opener` too) and forms sent to a new window still hand over an address that is opened anew: no opener, and a form's POST content is lost. New windows opened by character keys (digits, letters) on a page that takes the keys itself (a game, a map) are not opened either: the Shell counts OK, taps and forms sent only.
- **Why it matters**: on a keypad phone the buttons of a receipt, a print page or a same-site pop-up (sign-in, payment) cannot be pressed; a form sent to a new window loses its POST content.
- **Where to start**: it needs a part of the system; discuss it in an issue first. Written windows: `webview/nav.js` is a user script WebKit injects at a document's start (`webview/view.c`, `CALL_WORLD`), which does not run in a window the page only writes into and never loads; in such a view (one `view_window` made) phone-webview could run `nav.js` in that world itself when a key finds no `window.__phoneNav`, and then check whether the page's later `document.write` keeps it. Keys in a same-site pop-up and in a blob: window (of the opener's origin): a new window first holds a blank document, and a page of the same origin loading into it keeps its window; `nav.js` (`touch.js` alike) checks at its start whether it started already by the window (`window.__phoneNav`), so the copy started in the blank document stays, with the listeners it put on the window, and the page's own does not start. It should check by the document, the old copy doing nothing more. `target=_blank` links and forms let through in `view.c`'s `on_policy` (instead of said by their address) would come by `on_create`, with an opener (when the link says `rel=opener`) and the POST content. Opening data: windows would need phone-webview to put the data: content into the view itself (around WebKit's rule against phishing); ask the owner first.
- **Test**: `shell/webopenersandbox_test.go` with the real WebKit: `TestWebSandboxBlankWindow` now only logs whether ↓ moves the ring; make it want the ring on the receipt's "Close" and OK closing the window; a form sent to a new window loads in the new view with its POST content; ↓ in a same-site pop-up once shown puts the ring on its button, and OK presses it.
- **Size**: medium.

### 9.2 Reading mode taking the text from the open page

- **Missing**: `*`'s reading mode ([14](14-tui-route-and-app-framework.md) §5, "`*`'s reading mode") fetches the page again at its address (`readOver` in `apps/browser/read.go`), without the page's cookies or scripts: a page that shows its text only after a sign-in, or a single-page app whose scripts write it, comes back with no text, and reading mode only says so in a line; what comes back may also differ from the open page (content the page changed itself), and it costs a second download.
- **Why it matters**: reading news on a feature phone's small screen, a page of the text alone, laid out at the system's font size, reads better than the whole page with its ads, navigation and comments, and takes fewer screens; sites behind a sign-in and single-page apps are just the ones that cannot be read now.
- **Where to start**: with a part of the system; agree on it in an issue first: phone-webview takes the text from the open page (a new `web.control` op, [22](22-developer-api.md) §4.6.1; the HTML it hands over keeps only its text by `web/reader`'s rules, in the app's sandbox), with no second fetch; `readOver` uses it, and fetches again as now where there is no web view.
- **Test**: the system's half in the real WebKit as `TestWebSandboxDigitScroll` does: a page whose scripts write its text and one that shows it only with a cookie, the text taken right; `go test ./apps/browser`: `*` uses the text the op hands over, and `read_test.go`'s `TestPageReadingMode` still passes.
- **Size**: medium · keypad.

## 10. Settings

### 10.1 The Appearance preview in sight on short landscape screens

- **Missing**: the Appearance page's preview is the page's first node and scrolls with the list ([26](26-design-system.md) §8.4). On the 320×240 landscape QWERTY (bar-qwerty, ref-qwerty) a page's body is only 182 pixels, with room for two or three rows under the preview, and past the fourth theme the preview scrolls away; on the communicator (500×220) most of it is gone past the second; on the Effects page part of it scrolls away with the focus on All effects. On the T9 screen it all fits.
- **Why it matters**: on a landscape QWERTY one cannot see the last themes in the preview but by changing to them first, which is what the preview is there to spare.
- **Where to start**: the system's half, agreed in an issue first: a node of a page pinned at the top of the body, not scrolling with the list (a new field of `ui.Node`, say `pin`; shared files `ui/proto.go`, [23](23-renderer-protocol.md)), which phone-paint (`paint/src/paint.rs`'s layout and scrolling), the text UI (`shell/render.go`) and phone-gui all honour, the layout report and the `view` event's range leaving it out; or a canvas node drawn smaller, to scale, on a short landscape screen (phone-paint's `picture` caps it at 72% of the body only). The app's half: `preview` in `apps/settings/appearance.go` puts it on the canvas node.
- **Test**: a phone-paint unit test (the pinned node still at the top when scrolled to the end); a `shell` test (the range that shows); `apps/settings`'s `TestAppearancePage` seeing the canvas carry it; the case 「外观」 taking the focus to Terminal on a landscape screen and a snapshot there, the pixel baselines of bar-qwerty and communicator recorded again.
- **Size**: medium · keys.
