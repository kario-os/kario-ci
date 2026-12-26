# Reading log: Kario Studio's example

A small app written with KarioUI to walk through Kario Studio's (`ide/vscode`, [README](../../ide/vscode/README.md)) live previews: pictures on every form factor without running the app, a change seen redrawn, the app running in the preview panel and loaded again on save, a breakpoint, the tests, a package. 中文：[README.md](README.md).

> Status: walked through on the developer machine (RHEL 8, Node.js 24). Kario Studio's end-to-end test (`ide/vscode`, `npm run e2e`) opens it in VSCodium and goes through §3, §4 and §6: the pictures on every form factor, drawn again after a save, the debug configuration written, F5 stopping at a breakpoint. §5's reload on save was measured with a script; §7 and §8 were run on the command line. **Not tried on a phone**.

## 1. The app

It keeps the page you are on in each book.

| Page | What is on it |
|------|---------------|
| The list (`Main`) | A row per book, its progress on the right (percent or pages, "Done" once read); last, how many books and how many finished; the right soft key Add |
| A book (`BookPage`) | Author, cover (once photographed), a progress bar, pages left; an input for the page you are on, OK labelled Log; Options has edit, mark as finished, photograph the cover, delete |
| The form (`EditPage`) | Title, author, pages (the number keypad); only once Save is pressed it says what is wrong: a title is needed, of at most 80 characters; pages are a whole number from 1 to 20000, not below the page already read |
| Settings (`SettingsPage`) | Sort (recently read, title, progress), a switch "Show finished books" (like the system Settings' switches), progress in percent or pages, delete every book |

The books and the settings are in storage (`state(…, { store })`) and outlive the app; what is typed into the form and the problem shown are handed to the tombstone (`state(…, { save })`), so when the system ends the app, or a save loads it again, it comes back on its page as it was. The cover is taken with the system's camera (`camera.capture`), the one permission the manifest asks for, its purpose "Photograph a book's cover", and the privacy label says photos stay on the phone. The interface is in Simplified and Traditional Chinese, English and Spanish.

| File | What it is |
|------|-----------|
| `manifest.json` | The manifest: the `camera` permission and its purpose, the privacy label, names and descriptions per language, the icon |
| `src/main.ts` | The four pages, the state, the actions |
| `src/books.ts` | The rules: the form's checks, sorting, progress; no interface, the tests call it directly |
| `src/previews.ts` | The previews: pages with sample state (§3); `kario build` leaves it out |
| `src/locale/*.json` | Simplified Chinese, Traditional Chinese and Spanish (English is the source) |
| `test/*.test.ts` | `kario test`'s 13 tests (§7) |
| `.vscode/` | `launch.json` and `tasks.json` as "Kario: Add a Debug Configuration" writes them (§6); `settings.json` names what the previews on every form factor are drawn on (§3) |
| `icon.png` | The icon (drawn by `tools/icons.py`) |
| `shots/` | The pictures in this walkthrough (§10) |

## 2. Open the folder

Install Kario Studio as [35](../../docs/en/35-quickstart.md) §2 says, and `make build`, `make paint` (the `kario` command and the renderer). Then File › Open Folder on `examples/studio-tour`: with a `manifest.json` and a `src/main.ts`, Studio takes it for a Kario project.

The `paths` in `tsconfig.json` point at this tree's `sdk/ts`, which is how the editor knows `@kario/ui`'s types and completes them. Copied elsewhere, the folder needs those three lines pointed at an `sdk/ts` there; without that it still builds and runs (`kario` carries the SDK), but the Problems view fills with errors and F5 first asks whether to debug anyway (§6).

## 3. Preview the views on every form factor

"Kario: Preview the Views on Every Form Factor" in the command palette (Ctrl+Shift+P). Studio runs `kario preview -json`: the pages `src/previews.ts` names are drawn without running the app and shown in a panel beside the editor. What they are drawn on, `.vscode/settings.json` says:

```jsonc
"kario.previewDevices": "bar-t9,bar-qwerty,communicator,bar-t9:1080x2180@4.5",
"kario.previewSkus": "ref-flip-qcm6490-4g"
```

The three form factors, a touch phone's screen (the OnePlus 6T's 1080×2180 at 4.5×) and a flip phone SKU. With both settings empty, the three form factors. Five previews on five targets, 25 pictures, in 1.35–1.86 s on the developer machine (the build included). They are in `.kario/preview/<target>/<preview>.png`; the touch one's directory is `bar-t9_1080x2180_4.5` (`_` for `:` and `@`, so that Windows can create it too).

```ts
preview("list-empty", Main, { state: () => given([]) });
preview("list-full", Main, { state: () => given(sample) });
preview("detail", BookPage, { params: { id: "b2" }, state: () => given(sample) });
preview("form-error", EditPage, { params: { id: "" }, state: () => { given(sample); fill({ title: "", author: "Ursula K. Le Guin", pages: "3OO" }); tried.set(true); } });
preview("large-text", Main, { largeText: true, state: () => given(sample) });
```

| Preview | What it draws |
|---------|---------------|
| `list-empty` | The list with no books yet: a line saying the right soft key adds one |
| `list-full` | The list with five books |
| `detail` | Moby-Dick, read to page 212 |
| `form-error` | The form after Save: no title, the pages typed as "3OO" (the letter O) |
| `large-text` | The list with Settings › Large text on (`largeText: true`) |

The previews run one after another and nothing is put back between them, so each first sets every state its page reads with `given()`. The pages and the state are exported from `main.ts` for the previews to reach them.

The list on the T9 bar phone, the QWERTY bar phone, the landscape communicator and a touch phone's screen:

![T9](shots/list-full.en.png) ![QWERTY](shots/qwerty-list-full.en.png) ![Communicator](shots/communicator-list-full.en.png) ![Touch phone's screen](shots/touch-list-full.en.png)

A book, the form with its problems, large text:

![A book](shots/detail.en.png) ![The form with its problems](shots/form-error.en.png) ![Large text](shots/large-text.en.png)

In the large text one the last line is half under the soft key bar: with bigger text a screen holds less, which is what this preview is there to show.

The previews are drawn in English by default: the setting `kario.language` set to `zh-Hans` draws them in Chinese.

## 4. Change something, see the previews redrawn

A save of any file under `src/` draws the panel's pictures again; on the developer machine all 25 are drawn about 1.1–1.3 s after the save.

**A string**: change the list's title `title: tr("Reading")` in `src/main.ts` to `tr("My reading")` and save; the title changes in the English pictures. With a Chinese interface, change the translation of `"Reading"` in `src/locale/zh-Hans.json`, which is under `src/` too and redraws the same way. A new English message needs its translation in each of the three files under `src/locale`, or the Chinese and Spanish interfaces show the English (`scripts/i18n-check.py` lists what is missing).

**A colour and the layout**: move the list's last line, "Books: 5 · finished: 1", above the list, and change its colour from dim grey (`dim`) to the green of good news (`ok`):

```diff
     body: all.length
       ? [
+          Text(tr("Books: %d · finished: %d", all.length, done), { style: "ok" }),
           List(shown(all, s), (b) =>
             …
           ),
-          Text(tr("Books: %d · finished: %d", all.length, done), { style: "dim" }),
         ]
```

After the save:

![Before](shots/list-full.en.png) ![After](shots/list-full-edited.en.png)

Colours in KarioUI are styles with a meaning (`dim`, `ok`, `warn`, `big`), not colour values: the system decides what colour a style is.

## 5. Run in the preview panel, loaded again on save

"Kario: Run in the Preview Panel": Studio runs `kario run -preview ADDR -watch`, the app runs in the developer machine's Shell, and the pixel interface is in a panel. The device is the one in the status bar ("Kario: Choose the Device", the T9 bar phone by default). Click the panel and the keyboard is the phone's keys: the arrow keys, Enter for OK, Esc for back, Tab or F1 for Options, F2 for the right soft key; letters and digits type.

Try it: F2 (Add), type a title, ↓↓ to the pages, type `3OO`, F2 (Save): the form says the pages are wrong. Now change a word of the form's title `tr("New book")` in `src/main.ts` and save:

- the Kario channel of the Output panel gets `kario run: built again (main.js 18.2 KB), restarting the app`;
- about 0.7 s later the panel shows the new title, still on the form, with the title typed, `3OO`, the problem's line and the focus;
- the list (storage) is untouched, and still there after stopping and running in the preview panel again (the storage is in the developer machine's `~/.local/state/phone-sim/state/apps/com.example.studiotour/`).

When the build fails the old app runs on, and the error is in the Kario channel of the Output panel (`kario run: the build failed, the app runs on unchanged`).

Loading again restarts the app's process: the Shell has the app hand over its page stack and the state it gives the tombstone, ends it, starts the new build and brings it back on its page. What comes back: the page stack and the pages' parameters, `save` state, the focus, storage. What does not: state without `store` or `save` (it starts from its initial value), capability calls still waiting (a photo being taken), timers. To have a state survive a save, give it a `save` name, as the form's `draft` has.

This step had a trap, fixed now: with two saves about 1.5 s apart, the timer of the previous reload ended the new process before it handed its state over, and the app came back on the list with the form gone. Now the timer ends only the process it was waiting for ([29](../../docs/en/29-app-development.md) §5.2).

## 6. Set a breakpoint and debug

Two ways to start:

- The command "Kario: Debug (Node.js)": runs it as the preview panel does, with `-inspect`, and VS Code's own Node.js debugger attaches; the screen is in the panel as before.
- F5: the configuration "Kario: attach to the app" in `.vscode/launch.json` first runs the task `kario: debug` in `tasks.json` (`kario run … -inspect 127.0.0.1:9229 -brk`) and attaches once its `PHONE-PREVIEW:` line is out. The screen is at that line's address (open it in a browser or VS Code's Simple Browser).

The two files are what "Kario: Add a Debug Configuration" writes (`ide/vscode/test/examples.test.ts` checks). The task runs the `kario` on `PATH` (the one `make install-kario` puts into `~/.local/bin`); when the setting `kario.cli` names another, run "Add a Debug Configuration" again and it writes them with that.

Set a breakpoint on the line `const done = all.filter(finished).length;` of the list page in `src/main.ts` and press F5: it stops there as the page is drawn, hovering `all` shows the books, `all.length` can be evaluated in the Debug Console, F5 runs on. With reload on save on, a save restarts the app, and `"restart": true` in `launch.json` is there to attach the debugger to the new process (**not verified**). With TypeScript errors in the Problems view, VS Code asks on F5 whether to debug anyway (§2).

F5 used to stop at a message that the task had not ended and had no problem matcher: the `tasks.json` Studio wrote named the background task's begin pattern with the wrong key (`activesBegin` for `beginsPattern`), and VS Code dropped the matcher. Fixed now; the end-to-end test presses F5, stops on the line above and evaluates in its frame.

Debugging on a phone is "Kario: Debug on the Phone (Developer Mode)" ([29](../../docs/en/29-app-development.md) §5.5); this example was **not tried on a phone**.

## 7. Run the tests

"Kario: Run Tests" runs `kario test` in a terminal: the 5 tests in `test/books.test.ts` test the rules, the 8 in `test/app.test.ts` press keys against a fake Shell through the flows (the first book and the form's checks, logging a page, editing, deleting and its confirmation, settings and their outliving a restart, a restart as a reload on save does bringing the form back, the cover from a fake camera, Spanish and Chinese), in about a second on the developer machine:

```
✔ a restart (kario run -watch on save) brings the form back as it was (20.165996ms)
✔ the cover: the system's camera takes it, the book keeps its id; a no is quiet (13.470051ms)
…
ℹ tests 13
ℹ pass 13
```

How tests are written: [34](../../docs/en/34-app-tutorial.md) §9.

## 8. Package

"Kario: Package (.phoneapp)" runs `kario package` and writes `build/com.example.studiotour-1.0.phoneapp`, with the symbol file `.phonesym` beside it (the source map: for the store, not for phones). It signs with the development store in the setting `kario.signing.devStore` (phones in developer mode accept it), or the developer's key and the store's certificate in `kario.signing.key` and `kario.signing.cert`. Keep the development store outside the project (`~/devstore`, say), and keys out of git: `.gitignore` already names `dev.key`. On the command line:

```bash
kario package -devstore ~/devstore -o studio-tour.phoneapp examples/studio-tour
```

The package holds only what was built: `main.js` (11.5 KB minified), the manifest, the three translations, the icon, 32 KB in all; `src/previews.ts`, the tests, this walkthrough and its pictures are not in it. The manifest's permission, purpose and privacy label are seen and changed in the form of "Kario: Edit the Manifest"; publishing is [34](../../docs/en/34-app-tutorial.md) §11.

## 9. Timings and limits

On the developer machine (48 cores, RHEL 8, Node.js 24):

| What | From the save to | Time |
|------|------------------|------|
| Previews on every form factor (5 targets, 25 pictures) | bar-t9's picture drawn in Studio (the end-to-end test, 4 runs) | 1.06–1.29 s |
| The same, `kario preview -json` alone | the command done | 1.35–1.86 s (12.6–14.4 s before this change) |
| Previews (the default three form factors, 15 pictures) | the command done | 1.25–1.29 s (7.6–9.0 s before) |
| Run in the preview panel (`-watch`) | a new frame in the panel | 0.60–0.83 s, median 0.68 s (12 saves) |

The previews are faster because the targets are now drawn at once (at most half the processors), and no longer after the Shell's boot animation. The 0.7 s of the preview panel holds: a look at the files every 300 ms, 300 ms for the writes to settle, the build, the app's restart.

Limits:

- The flip phone SKU draws the same as the T9 bar phone: the simulator does not draw the outer display.
- There is no touch phone SKU (`kario skus` has none). `bar-t9:1080x2180@4.5` is only the screen's size and density; the keys are still T9 and soft keys, and touch is not simulated.
- The pixel renderer does not draw the text right of a progress bar (`Progress`'s `trailing`; the text interface does), so this app does not use it.
- The previews are evaluated only under Node and are still pictures; evaluating them on kario-jsrt is **not implemented**.
- The clock in the pictures' status bar is the time they were drawn.
- **Not tried on a phone**.

## 10. Drawing the pictures again

```bash
make build paint
scripts/studio-tour-shots.sh
```

The script copies the example to a temporary directory, draws it with `kario preview` once in Simplified Chinese and once in English, draws the list again after §4's change, and shrinks the pictures with `tools/pngshrink` to half size and 16 colours into `shots/` (`name.png` in Chinese, `name.en.png` in English), a few KB each.
