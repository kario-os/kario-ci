// The app of Kario Studio's walkthrough (README.md): a reading log written
// with KarioUI. A list of books, a page per book where the reader logs the
// page they are on, a form that adds or edits one (its number field
// checked), settings. The books and the settings are in storage; the
// form's draft and the problem shown are handed to the tombstone, so that a
// restart (kario run -watch on every save, or the system ending the app in
// the background) brings the page back as it was. A book's cover can be
// photographed (the manifest's one permission, camera). src/previews.ts
// names the pages Kario Studio draws without running the app.
import { Button, Image, Input, Item, List, Progress, Section, Text, act, app, call, cancelled, nav, page, state, storage, storageFull, tellStorageFull, toast, tr } from "@kario/ui";
import {
  type Book,
  type Draft,
  type Problem,
  type Settings,
  type Sort,
  SORTS,
  check,
  checkRead,
  defaultSettings,
  draftOf,
  emptyDraft,
  finished,
  fraction,
  percent,
  saveDraft,
  shown,
  wholeNumber,
} from "./books";

export const books = state<Book[]>([], { store: "books" });
export const settings = state<Settings>(defaultSettings, { store: "settings" });

// The edit form's inputs, as typed, and whether Save was pressed: the form
// shows its problems from then on.
export const draft = {
  title: state("", { save: "draft.title" }),
  author: state("", { save: "draft.author" }),
  pages: state("", { save: "draft.pages" }),
};
export const tried = state(false, { save: "draft.tried" });
// The book whose logged page was wrong, and the most it can be.
export const wrongRead = state<{ id: string; max: number } | null>(null, { save: "read.wrong" });

const find = (id: string) => books.value.find((b) => b.id === id);

function current(): Draft {
  return { title: draft.title.value, author: draft.author.value, pages: draft.pages.value };
}

export function fill(d: Draft): void {
  draft.title.set(d.title);
  draft.author.set(d.author);
  draft.pages.set(d.pages);
}

function problemText(p: Problem): string {
  switch (p.code) {
    case "empty":
      return tr("A book needs a title");
    case "long":
      return tr("A title has at most %d characters", p.max);
    case "below-read":
      return tr("You are already on page %d", p.read);
    case "range":
      return p.field === "read" ? tr("A page from 0 to %d", p.max) : tr("A whole number of pages, 1 to %d", p.max);
  }
}

// kept waits for a change of the books or the settings to be written, and
// then says done, if anything; storage writes in the background, and only
// its flush knows of a full disk. Not written, they stay in memory and the
// next change writes them all again.
function kept(done?: string): void {
  storage.flush().then(() => {
    if (done) toast(done);
  }, notSaved);
}

// notSaved: for want of space the system says so (its dialog leads to
// Settings › Storage); the app's own words where the system cannot.
function notSaved(err: unknown): void {
  if (!storageFull(err)) return console.warn("reading log not saved:", (err as Error).message);
  const own = () => toast(tr("The phone's storage is full, so the reading log was not saved. It stays here while the app is open; free some space in Settings › My device › Storage."));
  tellStorageFull().then((told) => told.shown || toast(told.text), own);
}

function sortLabel(s: Sort): string {
  return { recent: tr("Recently read"), title: tr("Title"), progress: tr("Progress") }[s];
}

function openForm(id: string): void {
  const b = find(id);
  fill(b ? draftOf(b) : emptyDraft);
  tried.set(false);
  nav.push(EditPage, { id });
}

function save(id: string): void {
  const old = find(id);
  const d = current();
  if (check(d, old?.read).length) {
    tried.set(true);
    return;
  }
  const b = saveDraft(d, Date.now(), old);
  books.update((list) => (old ? list.map((x) => (x.id === id ? b : x)) : [...list, b]));
  tried.set(false);
  kept(tr("Saved “%s”", b.title));
  if (old) nav.pop();
  else nav.replace(BookPage, { id: b.id });
}

function setRead(id: string, read: number): void {
  books.update((list) => list.map((b) => (b.id === id ? { ...b, read, changed: Date.now() } : b)));
  kept();
}

function logRead(b: Book, text: string): void {
  const p = checkRead(b, text);
  if (p?.code === "range") {
    wrongRead.set({ id: b.id, max: p.max });
    return;
  }
  wrongRead.set(null);
  setRead(b.id, wholeNumber(text)!);
}

function remove(id: string): void {
  books.update((list) => list.filter((b) => b.id !== id));
  kept();
}

function removeAll(): void {
  books.set([]);
  kept();
}

// The system's viewfinder takes the photo and keeps it in the photo
// library; the book keeps its id. The first time, the system asks for the
// camera with the manifest's purpose.
async function photograph(id: string): Promise<void> {
  try {
    const photo = await call("camera.capture");
    books.update((list) => list.map((b) => (b.id === id ? { ...b, cover: photo.id } : b)));
    kept();
  } catch (err) {
    if (!cancelled(err)) toast(tr("No photo: %s", (err as Error).message));
  }
}

const deleteAct = (b: Book, then?: () => void) =>
  act(
    "delete",
    tr("Delete"),
    () => {
      remove(b.id);
      then?.();
    },
    { group: "danger", confirm: tr("Delete “%s”?", b.title) },
  );

export const Main = page("main", () => {
  const s = settings.value;
  const all = books.value;
  const done = all.filter(finished).length;
  return {
    title: tr("Reading"),
    body: all.length
      ? [
          List(shown(all, s), (b) =>
            Item(b.title, {
              id: b.id,
              subtitle: b.author || undefined,
              trailing: finished(b) ? tr("Done") : s.percent ? `${percent(b)}%` : `${b.read}/${b.pages}`,
              onOk: act("open", tr("Open"), () => {
                wrongRead.set(null);
                nav.push(BookPage, { id: b.id });
              }),
              actions: [act("edit", tr("Edit"), () => openForm(b.id), { key: "e" }), deleteAct(b)],
            }),
          ),
          Text(tr("Books: %d · finished: %d", all.length, done), { style: "dim" }),
        ]
      : [Text(tr("No books yet"), { style: "big" }), Text(tr("The right soft key adds the first one."), { style: "dim" })],
    actions: [act("settings", tr("Settings"), () => nav.push(SettingsPage, undefined), { key: "s" })],
    right: act("add", tr("Add"), () => openForm("")),
  };
});

export const BookPage = page("book", (p: { id: string }) => {
  const b = find(p.id);
  if (!b) return { title: tr("Book"), body: [Text(tr("This book was deleted"), { style: "dim" })] };
  const wrong = wrongRead.value?.id === b.id ? wrongRead.value : null;
  return {
    title: b.title,
    focus: "read",
    body: [
      b.author && Text(b.author, { style: "dim" }),
      b.cover && Image(b.cover, { id: "cover", rows: 4 }),
      Progress(fraction(b), { text: tr("Page %d of %d", b.read, b.pages) }),
      finished(b) ? Text(tr("Finished"), { style: "ok" }) : Text(tr("Pages left: %d", b.pages - b.read), { style: "dim" }),
      Input("read", { placeholder: tr("The page you are on"), keyboard: "number", clear: true, submitId: "log", onSubmit: (v) => logRead(b, v) }),
      wrong && Text(problemText({ field: "read", code: "range", max: wrong.max }), { id: "read-problem", style: "warn" }),
    ],
    actions: [
      // The page's action with the input's submitId names OK in the input.
      act("log", tr("Log"), () => {}, { hidden: true }),
      act("edit", tr("Edit"), () => openForm(b.id)),
      act("finish", tr("Mark as finished"), () => setRead(b.id, b.pages)),
      act("cover", b.cover ? tr("Photograph the cover again") : tr("Photograph the cover"), () => photograph(b.id)),
      deleteAct(b, () => nav.pop()),
    ],
    right: act("edit", tr("Edit"), () => openForm(b.id)),
  };
});

export const EditPage = page("edit", (p: { id: string }) => {
  const old = find(p.id);
  const problems = tried.value ? check(current(), old?.read) : [];
  const about = (field: Problem["field"]) =>
    problems.filter((x) => x.field === field).map((x) => Text(problemText(x), { id: `${field}-problem`, style: "warn" }));
  const saveAct = act("save", tr("Save"), () => save(p.id));
  return {
    title: old ? tr("Edit the book") : tr("New book"),
    focus: "title",
    body: [
      Input("title", { placeholder: tr("Title"), value: draft.title }),
      about("title"),
      Input("author", { placeholder: tr("Author (optional)"), value: draft.author }),
      Input("pages", { placeholder: tr("Number of pages"), keyboard: "number", value: draft.pages, submitId: "save", onSubmit: () => save(p.id) }),
      about("pages"),
      Button(tr("Save"), saveAct),
    ],
    right: saveAct,
  };
});

export const SettingsPage = page("settings", () => {
  const s = settings.value;
  const set = (patch: Partial<Settings>) => {
    settings.set({ ...s, ...patch });
    kept();
  };
  const nextSort = SORTS[(SORTS.indexOf(s.sort) + 1) % SORTS.length];
  return {
    title: tr("Settings"),
    body: [
      Item(tr("Sort by"), { id: "sort", trailing: sortLabel(s.sort), onOk: act("sort", tr("Change"), () => set({ sort: nextSort })) }),
      Item(tr("Show finished books"), {
        id: "finished",
        role: "switch",
        checked: !s.hideFinished,
        onOk: act("finished", tr("Switch"), () => set({ hideFinished: !s.hideFinished })),
      }),
      Item(tr("Progress as"), {
        id: "percent",
        trailing: s.percent ? tr("Percent") : tr("Pages"),
        onOk: act("percent", tr("Change"), () => set({ percent: !s.percent })),
      }),
      Section(tr("Data")),
      Item(tr("Delete every book"), {
        id: "clear",
        onOk: act("clear", tr("Delete all"), removeAll, { group: "danger", confirm: tr("Delete every book in the list?") }),
      }),
    ],
  };
});

app(Main);
