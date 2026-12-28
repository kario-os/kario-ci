// A TypeScript app on kario-jsrt (29-app-development.md): notes in a list,
// an input that adds one, a page per note, a soft key, the clipboard
// capability, a photo from the system's picker read as a file, storage
// that outlives the process, the open page kept for a tombstone, and a
// timer that clears the status line.
import {
  call,
  cancelled,
  on,
  push,
  reset,
  storage,
  tr,
  update,
  type ActionEvent,
  type Node,
  type Screen,
} from "kario";

interface Note {
  text: string;
  at: number;
}

/** What the app hands over on leaving the screen (on "save"). */
interface Saved {
  open?: number;
}

let notes: Note[] = storage.get<Note[]>("notes") ?? [];
let open: number | undefined;
let status = "";
let statusTimer: number | undefined;

// keep writes the notes; storage writes them in the background, and only
// its flush knows of a full disk. Not written, they stay in memory and the
// next change writes them all again.
function keep(): void {
  storage.set("notes", notes);
  storage.flush().catch(notSaved);
}

/** notSaved: for want of space the system says so (its dialog leads to Settings › Storage); the app's own words where the system cannot. */
function notSaved(err: unknown): void {
  const message = (err as Error).message;
  if (!/No space left on device|Disk quota exceeded/.test(message)) return console.warn("notes not saved:", message);
  const show = (text: string) => {
    say(text);
    redraw();
  };
  const own = () => show(tr("The phone's storage is full, so the notes were not saved. They stay here while the app is open; free some space in Settings › My device › Storage."));
  call("storage.full").then((told) => told.shown || show(told.text), own);
}

/** say shows text under the notes for a few seconds. */
function say(text: string): void {
  status = text;
  clearTimeout(statusTimer);
  statusTimer = setTimeout(() => {
    status = "";
    redraw();
  }, 3000);
}

function statusLine(): Node[] {
  return status ? [{ kind: "text", style: "accent", text: status }] : [];
}

function mainScreen(): Screen {
  const body: Node[] = [
    { kind: "input", id: "new", placeholder: tr("Write a note"), submit: "add", clear: true },
    ...statusLine(),
  ];
  for (let i = notes.length - 1; i >= 0; i--) {
    body.push({
      kind: "item",
      id: `n${i}`,
      title: notes[i].text,
      actions: [
        { id: "open", label: tr("Open"), primary: true },
        { id: "copy", label: tr("Copy"), key: "c" },
        { id: "delete", label: tr("Delete"), group: "danger", confirm: tr("Delete this note?") },
      ],
    });
  }
  body.push(
    notes.length
      ? { kind: "text", style: "dim", text: tr("%d notes", notes.length) }
      : { kind: "text", style: "dim", text: tr("No notes yet") },
  );
  return {
    id: "main",
    title: tr("TypeScript notes"),
    focus: "new",
    body,
    actions: [
      { id: "photo", label: tr("Attach a photo"), key: "p" },
      { id: "clear", label: tr("Clear all"), group: "danger", confirm: tr("Delete all notes?") },
    ],
    right: "clear",
  };
}

function notePage(i: number): Screen {
  const n = notes[i];
  return {
    id: "note",
    title: tr("Note"),
    body: [
      { kind: "text", style: "big", text: n.text },
      { kind: "text", style: "dim", text: tr("%d characters", [...n.text].length) },
      { kind: "button", id: "copy", text: tr("Copy"), actions: [{ id: "copy", label: tr("Copy"), primary: true }] },
      ...statusLine(),
    ],
  };
}

function redraw(): void {
  update(mainScreen());
  if (open !== undefined && notes[open]) update(notePage(open));
}

async function copy(text: string): Promise<void> {
  try {
    await call("clipboard.set", { text });
    say(tr("Copied “%s” to the clipboard", text));
  } catch (err) {
    say(cancelled(err) ? tr("Not copied") : tr("Copy failed: %s", (err as Error).message));
  }
}

/** imageKind tells PNG from JPEG by the file's first bytes. */
function imageKind(head: Uint8Array): string {
  if (head[0] === 0x89 && head[1] === 0x50 && head[2] === 0x4e && head[3] === 0x47) return "PNG";
  if (head[0] === 0xff && head[1] === 0xd8) return "JPEG";
  return tr("not an image");
}

/** attach notes a photo the user picks: the system hands over that one file, read-only. */
async function attach(): Promise<void> {
  try {
    const it = await call("media.pick", { kind: "image" });
    const file = it.files[0];
    const kind = imageKind(file.read(8));
    const size = file.size;
    file.close();
    notes.push({ text: tr("%s photo “%s”: %d bytes", kind, it.title || it.id, size), at: Date.now() });
    keep();
    say(tr("Attached a photo"));
  } catch (err) {
    say(cancelled(err) ? tr("No photo attached") : tr("No photo: %s", (err as Error).message));
  }
}

on("start", (_arg: string, restored: unknown) => {
  reset(mainScreen());
  const saved = restored as Saved | undefined;
  if (saved?.open !== undefined && notes[saved.open]) {
    open = saved.open;
    push(notePage(open));
  }
});

on("action", async (e: ActionEvent) => {
  const i = e.node.startsWith("n") ? Number(e.node.slice(1)) : open;
  switch (e.action) {
    case "add": {
      const text = e.value.trim();
      if (!text) return;
      notes.push({ text, at: Date.now() });
      keep();
      say(tr("Added “%s”", text));
      break;
    }
    case "open":
      if (i === undefined || !notes[i]) return;
      open = i;
      push(notePage(i));
      return;
    case "copy":
      if (i !== undefined && notes[i]) await copy(notes[i].text);
      break;
    case "photo":
      await attach();
      break;
    case "delete":
      if (i !== undefined) notes.splice(i, 1);
      keep();
      break;
    case "clear":
      notes = [];
      keep();
      break;
  }
  redraw();
});

on("popped", (screen: string) => {
  if (screen === "note") open = undefined;
});

on("save", (): Saved => ({ open }));
