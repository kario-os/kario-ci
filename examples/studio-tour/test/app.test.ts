// The reading log under a fake Shell (kario test): keys as the user presses
// them, the pages as the app sends them, storage and the tombstone as the
// system keeps them.
import { type App, type LaunchOptions, expectEqual, launch, test } from "@kario/test";
import type { Book } from "../src/books";

const moby: Book = { id: "b1", title: "Moby-Dick", author: "Herman Melville", pages: 635, read: 212, changed: 1 };
const withBooks = (books: Book[], o: LaunchOptions = {}) => launch({ storage: { books: JSON.stringify(books) }, ...o });
const stored = (app: { storage: Readonly<Record<string, string>> }): Book[] => JSON.parse(app.storage.books ?? "[]");

// "Show finished books" is a switch as Settings' are: the system draws it and
// the screen reader says "switch, on" from checked, so the row has no words
// for its state.
function showFinished(app: App): boolean {
  const n = app.find("finished");
  const ok = n?.actions?.find((a) => a.primary)?.label;
  expectEqual([n?.title, n?.role, n?.trailing, n?.subtitle, ok], ["Show finished books", "switch", undefined, undefined, "Switch"], "the finished books row");
  return !!n?.checked;
}

test("the first book: the form says what is wrong only once Save is pressed", async () => {
  const app = await launch();
  app.expect("No books yet");
  await app.key("f2");
  app.at("edit");
  app.expect("New book");
  expectEqual(app.focus, "title", "the focus");
  expectEqual(app.screen.actions?.find((a) => a.id === app.find("pages")?.submit)?.label, "Save", "what OK in the page count says");
  app.expectGone("A book needs a title");
  await app.key("f2");
  app.expect("A book needs a title");
  app.expect("A whole number of pages, 1 to 20000");
  await app.fill("Walden");
  await app.key("down");
  await app.fill("Henry David Thoreau");
  await app.key("down");
  await app.fill("3OO");
  await app.key("enter");
  app.at("edit");
  app.expectGone("A book needs a title");
  app.expect("A whole number of pages, 1 to 20000");
  await app.fill("352");
  await app.key("enter");
  app.at("book");
  expectEqual(app.toasts, ["Saved “Walden”"], "the toasts");
  app.expect("Page 0 of 352");
  expectEqual(stored(app).map((b) => [b.title, b.author, b.pages, b.read]), [["Walden", "Henry David Thoreau", 352, 0]], "storage");
  await app.key("esc");
  app.at("main");
  app.expect("Books: 1 · finished: 0");
});

test("the page the reader is on: logged with OK, a page past the end refused", async () => {
  const app = await withBooks([moby]);
  await app.key("enter");
  app.at("book");
  expectEqual(app.focus, "read", "the focus");
  expectEqual(app.screen.actions?.find((a) => a.id === "log")?.label, "Log", "what OK in the input says");
  await app.type("700");
  await app.key("enter");
  app.expect("A page from 0 to 635");
  expectEqual(stored(app)[0].read, 212, "unchanged");
  await app.type("300");
  await app.key("enter");
  app.expectGone("A page from 0 to 635");
  app.expect("Page 300 of 635");
  app.expect("Pages left: 335");
  expectEqual(stored(app)[0].read, 300, "stored");
  await app.choose("Mark as finished");
  app.expect("Finished");
  await app.key("esc");
  app.expect("Done");
});

test("editing a book: its pages not below the page it is on; Save goes back", async () => {
  const app = await withBooks([moby]);
  await app.key("e");
  app.at("edit");
  app.expect("Edit the book");
  app.expect("Moby-Dick");
  await app.key("down", 2);
  await app.fill("100");
  await app.key("f2");
  app.expect("You are already on page 212");
  await app.fill("640");
  await app.key("f2");
  app.at("main");
  expectEqual(app.toasts, ["Saved “Moby-Dick”"], "the toasts");
  expectEqual(stored(app)[0].pages, 640, "stored");
  expectEqual(stored(app)[0].read, 212, "the page kept");
});

test("deleting asks first; Delete every book empties the list", async () => {
  const app = await withBooks([moby, { ...moby, id: "b2", title: "Walden" }]);
  await app.key("enter");
  await app.choose("Delete");
  expectEqual(app.confirmed, ["Delete “Moby-Dick”?"], "the question");
  app.at("main");
  app.expectGone("Moby-Dick");
  await app.key("s");
  app.at("settings");
  await app.press("clear");
  expectEqual(app.confirmed.at(-1), "Delete every book in the list?", "the question");
  await app.key("esc");
  app.expect("No books yet");
});

test("the settings order and filter the list, and outlive the process", async () => {
  const books = [moby, { ...moby, id: "b2", title: "Emma", pages: 400, read: 400, changed: 2 }, { ...moby, id: "b3", title: "Beowulf", pages: 100, read: 90, changed: 0 }];
  const app = await withBooks(books);
  const titles = () => app.screen.body.filter((n) => n.kind === "item").map((n) => n.title);
  expectEqual(titles(), ["Emma", "Moby-Dick", "Beowulf"], "recently read first");
  await app.key("s");
  expectEqual(showFinished(app), true, "finished books at first");
  await app.press("sort");
  app.expect("Title");
  await app.press("finished");
  expectEqual(showFinished(app), false, "finished books after OK");
  await app.press("percent");
  await app.key("esc");
  expectEqual(titles(), ["Beowulf", "Moby-Dick"], "by title, finished hidden");
  app.expect("90/100");
  const again = await launch({ storage: { ...app.storage } });
  again.expect("212/635");
  again.expectGone("Emma");
  await again.key("s");
  expectEqual(showFinished(again), false, "finished books after a restart");
});

test("a restart (kario run -watch on save) brings the form back as it was", async () => {
  const app = await withBooks([moby]);
  await app.key("f2");
  await app.fill("Walden");
  await app.key("down", 2);
  await app.fill("3OO");
  await app.key("f2");
  app.expect("A whole number of pages, 1 to 20000");
  await app.background();
  const again = await app.relaunch();
  again.at("edit");
  expectEqual(again.stack.map((s) => s.id), ["main", "edit"], "the pages");
  again.expect("Walden");
  again.expect("3OO");
  again.expect("A whole number of pages, 1 to 20000");
  again.focusOn("pages");
  await again.fill("352");
  await again.key("f2");
  again.at("book");
  expectEqual(stored(again).map((b) => b.title), ["Moby-Dick", "Walden"], "storage");
});

test("the cover: the system's camera takes it, the book keeps its id; a no is quiet", async () => {
  let answer: () => unknown = () => ({ id: "media:p7", kind: "image", title: "IMG_0007" });
  const app = await withBooks([moby], { capabilities: { "camera.capture": () => answer() } });
  await app.key("enter");
  await app.choose("Photograph the cover");
  expectEqual(app.calls.at(-1)?.cap, "camera.capture", "the call");
  expectEqual(app.find("cover")?.src, "media:p7", "the picture");
  expectEqual(stored(app)[0].cover, "media:p7", "stored");
  answer = () => {
    throw new Error("cancelled");
  };
  await app.choose("Photograph the cover again");
  expectEqual(app.toasts.length, 0, "no toast for a no");
  answer = () => {
    throw new Error("the camera is busy");
  };
  await app.choose("Photograph the cover again");
  expectEqual(app.toasts, ["No photo: the camera is busy"], "the toasts");
  expectEqual(stored(app)[0].cover, "media:p7", "the old one kept");
});

test("the disk full: the system says so, in its words or its dialog, and not Saved; with room again the next change writes them all", async () => {
  const told = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again.";
  let answer = { shown: false, text: told };
  const app = await withBooks([moby], { diskFull: true, capabilities: { "storage.full": () => answer } });
  await app.key("f2");
  await app.fill("Walden");
  await app.key("down", 2);
  await app.fill("352");
  await app.key("f2");
  app.at("book");
  expectEqual(app.toasts, [told], "the toasts");
  expectEqual(stored(app).map((b) => b.title), ["Moby-Dick"], "nothing written");
  answer = { shown: true, text: told };
  await app.choose("Mark as finished");
  app.expect("Finished");
  expectEqual(app.toasts, [told], "nothing beside the system's dialog");
  expectEqual(app.calls.filter((c) => c.cap === "storage.full").length, 2, "storage.full asked each time");
  app.diskFull = false;
  await app.key("esc");
  await app.key("s");
  await app.press("percent");
  expectEqual(stored(app).map((b) => [b.title, b.read]), [["Moby-Dick", 212], ["Walden", 352]], "both written");
  expectEqual(JSON.parse(app.storage.settings ?? "{}").percent, false, "the settings written");
  expectEqual(app.toasts, [told], "the toasts");
});

test("the disk full on a system without storage.full: the app says so itself", async () => {
  const app = await withBooks([moby], { lang: "es", diskFull: true });
  await app.key("f2");
  await app.fill("Walden");
  await app.key("down", 2);
  await app.fill("352");
  await app.key("f2");
  const own = "El almacenamiento del teléfono está lleno, así que el diario de lectura no se guardó. Se queda aquí mientras la app esté abierta; libera espacio en Configuración › Mi dispositivo › Almacenamiento.";
  expectEqual(app.toasts, [own], "the toasts");
  app.expect("Walden");
});

test("the pages in Spanish and Chinese", async () => {
  (await launch({ lang: "es" })).expect("Aún no hay libros");
  const zh = await withBooks([moby], { lang: "zh-Hans" });
  zh.expect("\u8bfb\u4e66\u8bb0\u5f55");
  zh.expect("\u5171 1 \u672c · \u8bfb\u5b8c 0 \u672c");
  await zh.key("s");
  const row = zh.find("finished");
  expectEqual([row?.title, row?.actions?.find((a) => a.primary)?.label], ["\u663e\u793a\u8bfb\u5b8c\u7684\u4e66", "\u5207\u6362"], "the switch and OK as in Settings");
});
