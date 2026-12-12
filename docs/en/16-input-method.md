> English translation of [the Chinese original](../16-input-method.md). The Chinese text is authoritative; keep both in sync.

# Input method: T9 keypad and QWERTY keyboard, Chinese and English, candidates and predictions

> Status: **prototype ✓** (`ime` + the separate process `phone-imed`; 7 selftest cases on this machine, 6 of them run on the device too, + unit tests; the on-screen keyboard has 3 selftest cases of its own, §7). The keys follow Nokia's conventions; the rationale and the differences are in [18](18-nokia-form-factors.md). Production to-dos are in §8, the remaining work in 57 (internal document).

## 0. Conclusions

- The input method is a **system service**, on the same layer as the security confirmation dialog: keys go to the input method first, and apps only receive the committed text, never the raw key presses; password fields bypass the input method.
- **Two keyboards, one engine**: the QWERTY keyboard and the T9 keypad.
- **Chinese**: full pinyin, incomplete syllables (`zhongg`), initial-letter abbreviations (`zg` → 中国, "China"), partial commit (commit 「我们」 ("we") first, and the remaining `zhongguo` keeps being composed), and **predictions** after a commit (中国 → 人 / 特色 / 政府…, i.e. "China" → "people" / "characteristics" / "government"…); the T9 keypad adds a **pinyin selection** row (`shou'ji / shou'li …`).
- **English**: the QWERTY keyboard does prefix **completion** (`phon` → phone / phones / phonetic); the T9 keypad does classic **T9 prediction** (`43556` → hello, words of the same length first).
- **Punctuation**: Chinese mode converts to full-width automatically (，。？！), but stays half-width right after a digit (`6.5`, `1,000`). E-mail and web address fields never get full-width: `1`'s punctuation bar is ASCII (as `1`'s multi-tap), the symbol table has only its ASCII page, and variants put no Chinese marks first ([10](10-keyboard-interaction-model.md) §2.1).
- **Input fields can declare a keyboard type**: `number` / `phone` type digits directly, `email` / `url` switch to English automatically, `date` / `time` are the system's date and time fields (the counterpart of Android's inputType, §4).
- **Dictionaries**: the AOSP Google Pinyin IME dictionary with 65105 entries + the AOSP LatinIME English word list with 60,000 words, both Apache-2.0.

## 1. Where it sits in the architecture

```
Keys ──► Shell ──RPC──► phone-imed (ime engine + user dictionary)
          ▲  every call brings back the full state  │ composing, candidates, predictions
          │                                         ▼  dictionary: share/phone/ime.dict, mapped into memory
   System draws the candidate bar ◄── state snapshot (pre-edit, candidate row, mode)
          │
   Committed text ──► input field value ──► app receives an action (with the values of all input fields on the page)
```

The `phone.Ui` protocol is unchanged: apps only receive the input field values on submit.

- **Separate process**: `phone-imed` holds the engine and the user dictionary; the Shell forwards keys to it and caches the state it gets back (pre-edit, candidate row, mode indicator, whether to open the symbol table, what `*` does now) for drawing, so drawing never waits on the service. Each call is limited to 2 seconds, so even a hung input method cannot hang the Shell. A pick never waits for the disk: the user dictionary is written after the answer (§5.1), and on a busy disk the pick still goes in at once.
- **Crash isolation**: when `phone-imed` crashes or does not answer within 2 seconds, the Shell immediately switches to its built-in copy of the same engine and typing continues (without the user dictionary, which belongs only to `imed`); it reconnects after 2 seconds. On the device, systemd restarts the service through socket activation; when the Shell started the service itself, the Shell restarts it. A word that is half-composed in the built-in engine is finished in the built-in engine before switching back to `imed`. When `imed` goes or hangs half-way through a word, the word is not lost: the Shell keeps the keys that composed it in `imed`, gives them to the built-in engine again, and the key pressed next does there what it does (Space, Enter, a digit to pick, Backspace to delete pinyin). The built-in engine has no user dictionary, so the candidates may be in another order than the user just saw: then a key that would commit (Space, Enter, a digit) commits nothing yet, the word stays, the candidate bar becomes the built-in engine's, and the user picks from what shows; Backspace and letters work as usual. Only when the text the keys commit again differs from what `imed` committed (`imed` had picked a part of the input by the user dictionary) is the word lost; the key pressed next then does not go to the input field either, so it cannot send the message or delete text already committed, and the key after it goes to the built-in engine.
- **Sandbox**: the systemd unit grants no network and no devices, and everything except its own state directory is read-only.

## 2. Keys

The keys follow Nokia: the T9 keypad follows Series 40 / S60, the QWERTY keyboard follows the E71 / E90. The key-by-key rationale is in [18](18-nokia-form-factors.md) §3 and §4.

**T9 keypad**

| Key | Pinyin | Smart English | Abc / abc / ABC (multi-tap) |
|----|------|----------|--------------------------|
| 2–9 | The digit string is split by syllable encoding | T9 prediction | Repeated presses cycle through letters; confirmed after about 1 second or with ▶ |
| `*` | Next pinyin | Next word | Open the symbol table |
| `0` | Syllable separator | Commit and add a space | Space |
| `1` | Syllable separator | Commit and open the punctuation bar | Punctuation by multi-tap |
| ▼ | Enter numbered mode; after that, 1–5 select a character directly | Same as left | — |
| ▲ | Back to the pinyin row; ◀ ▶ choose a pinyin, OK / ▼ lock it | Page through | — |
| ◀ ▶ | Move the candidate highlight | ▶ commits without a space, ◀ previous word | ▶ confirms the current letter |
| OK | Commit | Commit | Confirm the current letter |
| C / Backspace | Delete one digit | Same as left | Cancel the current letter |
| Back | Cancel the composition / close the prediction bar | Same as left | Same as left |

Stroke mode (§5.3): 1 horizontal, 2 vertical, 3 left-falling, 4 dot, 5 turning, typed in writing order; 6 stands in for a stroke you cannot remember; 7–9 are unused; after ▼, 1–5 select a character and OK commits, the same as in pinyin. The pre-edit area shows the strokes typed so far as 一丨丿丶乛 (the symbols for horizontal, vertical, left-falling, dot and turning). While strokes are typed `*` does nothing; after ▼ it is the next character.

Where pinyin has one reading `*` is the next candidate, in the punctuation bar the next mark; while a multi-tap letter is not yet settled `*` puts it in and then opens the symbol table. The input method reports what `*` does now in every state (`State.Star`: `""` the symbol table, `next` the next match, `pinyin` the next pinyin reading, `none` nothing, `types` typed as it is, in 123 and on a keyboard), and the on-screen keypad writes 「符号」 (Symbols), 「下一个」 (Next), 「下一个拼音」 (Next pinyin) or nothing under `*` accordingly ([10](10-keyboard-interaction-model.md) §2.1).

| When not composing | Effect |
|------------|------|
| `#` short press | Switch mode: pinyin → strokes → smart English → Abc → abc → ABC (the order on China-market Nokia phones) |
| `#` long press | Switch to 123; long-press again to return to the previous mode |
| `*` short / long press | Open the system symbol table (press `*` again to page through it) |
| `1` | Open the punctuation bar |
| Long-press a digit | Type that digit directly |

After a commit the prediction bar appears with the first item highlighted, and OK picks it (the S60 approach); to send the message, first press Back to close the prediction bar.

**QWERTY keyboard**

| Key | Chinese | English |
|----|------|------|
| Letters | Pinyin | Compose a word |
| Space | Commit the current candidate | Commit and add a space |
| 1–5 | Pick the nth candidate | Same as left |
| ◀ ▶ / ▲ ▼ | Move the highlight / page through | Same as left |
| OK | Commit the current candidate | Same as left |
| Shift + letter | Type an uppercase English letter directly | — |
| A letter starting a sentence | — | Capitalised at the start of the field and after `.` `!` `?` (not in email or web address fields); the completions follow the case of the letters typed (`Hel` → Hello, `HEL` → HELLO) |
| Ctrl + Space | Toggle Chinese / English (F6 also works in a terminal) | Same as left |
| Chr / Sym | Open the system symbol table (F7 in a terminal); a key pressed in it turns it into that key's variants | Same as left |
| Chr held + key | Commits the word being composed, then types the key's variants, the next on each press (marks give their Chinese forms first: `.` → 。 …… ·, `,` → ， 、) | Accented letters in turn (`e` → é è ê ë …) |

Capitalisation, variants, the caret and selection are the Shell's ([18](18-nokia-form-factors.md) §4.2); the input method only provides `ime.Variants` (the table is in `ime/data/marks.json`) and `ime.SentenceStart`.

When not composing, these keys keep their usual meaning: OK submits, Back goes back, the arrow keys move the caret in a field with text and the focus elsewhere. On the QWERTY keyboard, once the prediction bar appears you press ◀ ▶ to move into it and choose; pressing OK directly still submits.

## 3. UI

| QWERTY pinyin | T9 pinyin (pinyin row + candidate row) | English completion |
|:--:|:--:|:--:|
| ![](../img/17-ime-pinyin.png) | ![](../img/18-ime-t9.png) | ![](../img/19-ime-english.png) |

- The input field shows the pinyin being composed (underlined); on the T9 keypad it shows the current pinyin reading.
- The candidate bar sits above the soft-key bar and **takes up body lines**, so the input field always stays visible.
- The right side of the status bar shows the mode: `中` (Chinese), `英` (English), `123`, and `中·九宫格` (Chinese · T9) on the T9 keypad.

## 4. Keyboard types for input fields

| `keyboard` | Behavior | Example |
|------------|------|------|
| (empty) | Chinese by default, switchable | Chat, notes |
| `number` | Bypasses the input method; digits are typed directly, and what it takes besides the digits is written in `accept` (an amount's `.`, the alarm's `+` and `:`) | Amount |
| `phone` | Same as above, and also takes a phone number's `*` `#` `+` | Mobile number |
| `email` | Switches to English automatically in this field and restores the previous mode on leaving it | Account, email address |
| `url` | Same as `email` | Server address, MMSC |
| `date` / `time` | The system's date and time fields: the app gives and gets `YYYY-MM-DD` or `HH:MM`, the user sees them in the region's order and edits one part at a time (← → select a part, ↑ ↓ or digits change it, `shell/datefield.go`) | Birthday, scheduled message |

The wallet's transfer form already uses them: 「对方账户」 (Recipient account) is `email`, 「金额」 (Amount) is `number` (`accept: "."`).

On a phone with a touchscreen and no keys that type (the OnePlus 6T) the Shell draws an on-screen keyboard under the focused field (`shell/softkeypad.go`, [10](10-keyboard-interaction-model.md) §2.1): text, `email`, `url` and password fields get the full keyboard; `number` gets the 9-key pad's digits, with a key for each of the first four characters in `accept`; `phone` adds `*` `#` (0 held is `+`); `date` and `time` add ↓ ↑ to step the part being edited. With 「设置 › 更多设置 › 屏幕键盘用九宫格」 (Settings › More settings › 9-key pad on screen, `soft_keypad_t9`, only on such phones) turned on, text fields get the 9-key pad instead, `email` and `url` the same under a row of `@ . - _ .com`, and password fields the digits.

## 5. Dictionaries and licenses

| Dictionary | Source | Size | Embedded size (gzip) |
|------|------|------|------|
| Chinese | AOSP PinyinIME `rawdict_utf16_65105_freq.txt` (words, frequencies, pinyin) | 65105 entries, 416 syllables | 632 KB |
| English | AOSP LatinIME `en_wordlist.combined.gz` (purely alphabetic words only, words marked offensive removed, top 60,000 kept) | 60000 words | 280 KB |
| Strokes | cnchar stroke-order data (MIT, `cnchar-order` 3.2.6), folded into five classes following the GB 13000.1 rules | 6939 characters | 41 KB |

Generator script: `tools/imedict/build.py`; license notices: `ime/data/NOTICE.*`. This LatinIME file has no bigrams, so English next-word prediction is learned from the word pairs the user has typed (§5.1).

### 5.1 User dictionary, frequency adaptation, fuzzy pinyin

- **Frequency adaptation**: the number of times the user has picked each word is recorded, and candidates with higher counts rank first (`ime/user.go`).
- **User-coined words**: when one input is picked in several segments (for `wodemingzi`, first 「我的」 ("my"), then 「名字」 ("name")), the whole span is learned as one word; the next time the same pinyin is typed, in full pinyin or on the T9 keypad, it ranks first.
- **English next word**: the word the user types right after another word is recorded, so after `good` is picked, `morning` goes into the predictions.
- The user dictionary is stored in the state directory of `phone-imed` (`ime/user.json`), holds at most 5000 words, stays on the device only, and is never uploaded.
- **A pick does not wait for the disk** (`ime/user.go`): a pick answers first and one writer goroutine writes the user dictionary behind it; the picks made while it writes go into its next write. At most once a minute it writes with fsync and the copy (`statefile.WriteKeep`), otherwise it only renames, without fsync. The write used to be inside the pick, and the first pick of each `imed` was the synced one (file, copy, directory): on a busy disk (on a phone an update installing to the other slot, an app install, a camera burst; on the build machine a bitbake beside it) one fsync takes seconds, past the Shell's 2 seconds, so the Shell gave up on `imed` and the word being typed was lost (release chain r122's `make cts`, 2026-12-09: the label of 「闹钟：系统到点响铃」 typed as `qichuang` and Space was saved empty, §7). Now a slow disk only makes the write late: a crash loses what is not written yet (nothing on a quiet disk, where the writer starts at once and takes milliseconds; the last few seconds' on a busy one), a power cut what was picked since the last synced write began, a minute at most plus the time the disk takes for that write. When systemd stops `imed` (a shutdown, an update) it gets SIGTERM, waits for the write (30 seconds at most) and is then ended by that signal as before, so a stop loses no pick. The Shell's own built-in engine (which keeps a user dictionary only where there is no `imed`) writes the same way, and the Shell waits for it when it stops.
- **Fuzzy pinyin** (「设置 › 更多设置 › 模糊音」 (Settings › More settings › Fuzzy pinyin), QWERTY keyboard): z/zh, c/ch, s/sh, n/l, an/ang, en/eng and in/ing are treated as the same, and lookups expand these variants (including the last syllable that is not finished yet). The T9 keypad does no fuzzy matching: z and zh have digit codes of different lengths.

### 5.2 Binary dictionary

At build time, `phone-imedict` compiles the two word lists into a single read-only file, `share/phone/ime.dict` (6.6 MB), which is mapped into memory in full at run time. Lookups only touch the pages they need; those pages are clean page cache that the kernel can simply drop under memory pressure.

| Section | Contents |
|----|----|
| Header | Magic `PIMEDIC2`, checksums of the source word lists, offset and count of each section |
| String pool | Each string is one length byte followed by its content; deduplicated |
| Chinese entries | Sorted by frequency: word, pinyin (`zhong guo`) |
| English entries | Word, lowercase form, digit code, frequency |
| Index tables | Full pinyin, T9 digit code, abbreviation (at most 40 per key), by word (for predictions), English lowercase, English digit code, stroke code. Each table consists of fixed-length records (key, entry number) sorted by key, and by frequency within a key; lookups binary-search it in place |

- Only about 400 syllables are built into small tables when the file is opened (syllables, prefix expansion); everything else is read in place.
- If the file does not match the word lists embedded in the binary (different checksums), is truncated, or has a corrupted header, it is not used; data in the same format is generated in memory on the spot instead. Tests on the development machine take this path, and there is only one code path.
- In Yocto, `phone-imedict` is built a second time for the build host and run there, and the generated file is installed with the image; on the development machine `stage.sh` runs it directly.
- The stroke table is the 7th index table (the 11th section of the file): the key is the stroke code (`25112141`), and the value is the character's index among the Chinese entries (the entries are sorted by frequency, so the index is the frequency rank; rare characters missing from the word list are appended at the end, without pinyin). The magic was bumped to `PIMEDIC2` accordingly, so old files are invalidated automatically.

### 5.3 Stroke input

- **Five classes**: cnchar's 25 stroke shapes are folded into five classes following GB 13000.1: horizontal (including rising), vertical (including vertical hook), left-falling, dot (including right-falling), and turning (every other stroke with a turn). Generator script `tools/strokes-from-cnchar.py`, license notice `ime/data/NOTICE.cnchar`. A spot check of 「一 中 火 永 我 国 的 点」 (eight common characters) matches the standard stroke order.
- **Ordering**: characters whose strokes are exactly complete rank first (typing a single "horizontal" stroke puts 「一」 (yī, "one") first), and the rest follow by character frequency; 6 is a wildcard: only the part before it is used for the binary search, and what follows is compared entry by entry.
- **Data**: cnchar does not say where its stroke-order data comes from. Before production it must be fully checked against GB 13000.1 《汉字笔顺规范》 (the stroke-order specification for Chinese characters), and the data license must be confirmed (or switch to self-annotated data).

## 6. Measured resources (this machine)

| Item | Value |
|----|----|
| Dictionary open | Memory-mapped file, milliseconds; done when `imed` starts, before the first focus on a text input field |
| `phone-imed` resident | PSS about 9.8 MB, of which 4.2 MB is private memory (Go runtime and heap); the rest is about 3 MB of program code pages and about 2.6 MB of dictionary pages touched by lookups, all reclaimable clean pages |
| Shell | No longer holds a dictionary. The dictionary used to be built in the Shell's heap, which added about 25 MB of private memory to the Shell |
| Heap | After mapping the dictionary, the input method's own heap is about 0.1 MB; `imed` sets GOGC to 25, which keeps the heap at around 1 MB instead of the runtime's default 4 MB floor |
| Single candidate computation | Milliseconds |

## 7. Verification

| Case | Contents |
|------|------|
| Unit tests (`ime`) | Full pinyin, incomplete syllables, abbreviations, partial commit, T9 pinyin and pinyin selection, English completion, English T9, punctuation and mode switching; Nokia rules: multi-tap and timeout, sentence-initial capital in Abc, long-press digit, `*` next word / next pinyin / symbol table, `0` separates syllables, ▼ numbered selection, OK picks in the prediction bar |
| Selftest: QWERTY pinyin, candidates and predictions | `zhongguo` → `1中国` (candidate 1, 中国 "China") → Space commits → predictions appear → Enter sends → the bot replies 「收到：中国」 ("Received: 中国") |
| Unit test: dictionary | Query results from the mapped file and from the data generated on the spot match item by item; files that are truncated, have a wrong magic or do not match the word lists are rejected |
| Selftest: separate process | After `phone-imed` is killed, the first key is handled by the built-in engine, which types 「北京」 (Beijing) as usual and sends it; once `imed` restarts it takes over again and types 「上海」 (Shanghai) |
| Selftest: crash half-way through a word | With 「上海北京」 already in the field, `phone-imed` is killed while `shanghai` is being spelled: the Backspace pressed next deletes pinyin (the field shows 「上海北京shangha」, 「京」 is not deleted); `i` and Space then put 「上海」 in from the built-in engine; once `imed` restarts it takes over again; nothing is sent, and the field is emptied at the end. The first version failed before its change (Backspace deleted 「京」); since 2026-12-09 the built-in engine goes on with the word, where it used to be lost and the candidate bar went; **not verified** on the device |
| Unit tests: imed gone half-way through a word (Shell) | `TestImedLostMidWordKeepsTheWord`: `imed` hangs at Space, a digit, Backspace, OK on the 9-key pad, or before a tapped letter settles, or crashes before Enter or Backspace: the built-in engine goes on with the word and the key does what it does (the text put in is what an engine without a user dictionary puts in, Backspace leaves the pre-edit a letter shorter, the tapped letter goes in after its timeout); where `imed` ranked the candidates by the user dictionary, Space commits nothing yet, the word stays with the built-in engine's candidate bar, and the next Space puts in the built-in engine's first. Each failed before the change (the word lost, nothing put in). `TestImedLostMidWordKeepsTheKey`: where the built-in engine cannot compose the word again (`imed` had committed a part of it), the key pressed next does not go to the field (Backspace deletes nothing, Enter does not send the message), the candidate bar goes, and the key after it goes to the field |
| Unit tests: a pick on a busy disk (`ime`, imed, Shell) | `TestAPickDoesNotWaitForTheDisk` (`ime`): with the user dictionary's fsync held up, a pick still answers at once, three more picks meanwhile go into the next write, and the copy has only the first (once a minute); `TestAFailedWriteIsTriedAtTheNextPick`: a failed write (a read-only directory) is written with the next pick. `TestStopWritesThePicks` (`programs/imed`): a real `phone-imed` process, each fsync a second slow, answers a pick within 2 seconds and gets SIGTERM right after: it waits for the user dictionary's write, then ends by SIGTERM, with the pick in the file; without the wait the file is not there. `TestImedPickOnASlowDisk` (Shell): `imed`'s handler with a user dictionary whose fsync is held up throughout; the Shell types `qichuang` and Space: the candidate goes in and keys still go to `imed`. The three regression tests fail before the change (the pick waits past 10 s, 3 s; the Shell gives up on `imed` after 2 s and nothing goes in) |
| Selftest: T9 pinyin | `746854` → pinyin row `shou'ji` + candidate 「手机」 ("mobile phone") → commit and send |
| Selftest: T9 English and QWERTY English | `#` switches to English, `43556` → hello; QWERTY `phon` → Phone (capitalised at the start of the field) |
| Unit tests: what `*` does now (`ime`, Shell) | `TestStarSaysWhatStarDoes`: in twelve states `State.Star` agrees with what a press on `*` then does (nothing composed, a multi-tap letter not yet settled and the prediction bar: the symbol table; an English word, pinyin with one reading, the punctuation bar, strokes after ▼: the next match; pinyin with several readings: the next reading; amid strokes: nothing; in 123 and on a keyboard: typed as it is); `TestSoftKeypadStarSaysWhatItDoes`: on the on-screen keypad (a text field, an e-mail field) the line under `*` turns to 「下一个」 (Next) or 「下一个拼音」 (Next pinyin) as composing starts, is empty amid strokes and in 123, and is 「符号」 (Symbols) again once the word went in or was deleted; it fails before the change |
| Unit tests: case and variants (`ime`) | `Hel` completes to Hello, `HEL` to HELLO; where a sentence starts; `e`'s variants start é è, `N`'s are capitals, in pinyin mode `.` gives 。 …… first, a key without variants (`q`, the English `,`) has none |
| Selftest: T9 strokes | `#` switches to strokes; `2512` shows 「丨乛一丨」 in the pre-edit and 「中」 (zhōng, "middle") is among the candidates; `6334` (wildcard for the first stroke) puts 「火」 (huǒ, "fire") first; after sending, the bot replies 「收到：中火」 ("Received: 中火"); the unit test `TestStrokes` additionally checks that a single "horizontal" stroke puts 「一」 (yī, "one") first and that 7–9 do not enter the stroke code |
| Selftest: Nokia-style keys | `###` switches to Abc; multi-tap types `Hello`; long-press 5 types the digit; `*` opens the symbol table and picks 「。」 (full-width period); long-press `#` switches to 123 to type 6, long-press again to switch back; after sending, the bot replies 「收到：Hello5。6」 ("Received: Hello5。6") |
| Selftest: the on-screen keyboard (three cases, §4) | The alarm's time field gets the 9-key pad's digits, with a key each for `+` and `:`; with the 9-key pad on screen chosen, the label field gets the 9-key pad and multi-tap and pinyin work as usual; in a new contact the name and e-mail fields get the full keyboard and the number field the dialling 9-key pad. The cases are **not tried on a phone**; the owner set an alarm's time with the 9-key pad on the OnePlus 6T (report 009) |

## 8. Production to-dos

| Item | Description |
|----|------|
| Stroke data review and license | Fully check the stroke order of all 6939 characters against GB 13000.1 and confirm that the data source may be used commercially (§5.3) |
| Emoji and symbol panel, shuangpin (double pinyin) | As needed |
