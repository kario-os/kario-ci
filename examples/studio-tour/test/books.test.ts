// The reading log's rules without the pages (kario test).
import { expectEqual, test } from "@kario/test";
import { type Book, type Draft, MAX_PAGES, check, checkRead, defaultSettings, percent, saveDraft, shown, wholeNumber } from "../src/books";

const book = (id: string, title: string, pages: number, read: number, changed: number): Book => ({ id, title, author: "", pages, read, changed });
const draft = (title: string, pages: string): Draft => ({ title, author: "", pages });

test("a draft needs a title of at most 80 characters and a whole number of pages", () => {
  expectEqual(check(draft("Walden", "352")), [], "a good draft");
  expectEqual(check(draft("  ", "352")), [{ field: "title", code: "empty" }], "a blank title");
  expectEqual(check(draft("📖".repeat(80), "352")), [], "80 characters, each two UTF-16 units");
  expectEqual(check(draft("x".repeat(81), "352")), [{ field: "title", code: "long", max: 80 }], "81 characters");
  for (const pages of ["", "3OO", "12.5", "-3", "0", String(MAX_PAGES + 1), "1e3"]) {
    expectEqual(check(draft("Walden", pages)), [{ field: "pages", code: "range", max: MAX_PAGES }], JSON.stringify(pages));
  }
  expectEqual(check(draft("Walden", ` ${MAX_PAGES} `)), [], "the most, spaces around");
  expectEqual(check(draft("", "x")).map((p) => p.field), ["title", "pages"], "both wrong");
});

test("a book's pages cannot go below the page its reader is on", () => {
  expectEqual(check(draft("Walden", "100"), 120), [{ field: "pages", code: "below-read", read: 120 }], "below");
  expectEqual(check(draft("Walden", "120"), 120), [], "the same page");
});

test("a logged page is a whole number from 0 to the book's pages", () => {
  const b = book("b1", "Walden", 352, 10, 0);
  expectEqual(checkRead(b, "0"), undefined, "0");
  expectEqual(checkRead(b, "352"), undefined, "the last page");
  for (const t of ["353", "", "ten", "-1"]) expectEqual(checkRead(b, t), { field: "read", code: "range", max: 352 }, JSON.stringify(t));
  expectEqual(wholeNumber(" 42 "), 42, "spaces around");
});

test("saving a draft makes a new book or changes one, keeping its page and cover", () => {
  const made = saveDraft({ title: " Walden ", author: " Thoreau ", pages: "352" }, 1_000_000);
  expectEqual(made, { id: "blfls", title: "Walden", author: "Thoreau", pages: 352, read: 0, changed: 1_000_000 }, "new");
  const old = { ...book("b1", "Walden", 352, 300, 5), cover: "media:p3" };
  expectEqual(saveDraft(draft("Walden, or Life in the Woods", "400"), 9, old), { ...old, title: "Walden, or Life in the Woods", pages: 400, changed: 9 }, "changed");
});

test("the list in each order; finished books hidden on request", () => {
  const list = [book("a", "Odyssey", 500, 50, 3), book("b", "emma", 400, 400, 1), book("c", "Beowulf", 100, 50, 2)];
  const ids = (s: Partial<typeof defaultSettings>) => shown(list, { ...defaultSettings, ...s }).map((b) => b.id);
  expectEqual(ids({}), ["a", "c", "b"], "recently read first");
  expectEqual(ids({ sort: "title" }), ["c", "b", "a"], "by title, case aside");
  expectEqual(ids({ sort: "progress" }), ["b", "c", "a"], "furthest along first");
  expectEqual(ids({ hideFinished: true }), ["a", "c"], "finished hidden");
  expectEqual(list.map((b) => b.id), ["a", "b", "c"], "the list itself untouched");
  expectEqual(percent(book("x", "x", 3, 2, 0)), 66, "rounded down");
});
