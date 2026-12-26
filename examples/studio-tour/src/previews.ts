// Previews (kario preview; Kario Studio's "Preview the Views"): the pages
// with sample state, drawn on each form factor without the app running.
// They run one after another, so each sets every state its page reads.
// kario build leaves this file out.
import { preview } from "@kario/ui";
import { type Book, defaultSettings, emptyDraft } from "./books";
import { BookPage, EditPage, Main, books, fill, settings, tried, wrongRead } from "./main";

const DAY = 24 * 60 * 60 * 1000;
const NOW = Date.UTC(2026, 10, 28, 9);

export const sample: Book[] = [
  { id: "b1", title: "Pride and Prejudice", author: "Jane Austen", pages: 432, read: 432, changed: NOW - 9 * DAY },
  { id: "b2", title: "Moby-Dick", author: "Herman Melville", pages: 635, read: 212, changed: NOW - DAY },
  { id: "b3", title: "The Odyssey", author: "Homer", pages: 541, read: 48, changed: NOW - 3 * DAY },
  { id: "b4", title: "Walden", author: "Henry David Thoreau", pages: 352, read: 301, changed: NOW },
  { id: "b5", title: "Frankenstein", author: "Mary Shelley", pages: 280, read: 0, changed: NOW - 5 * DAY },
];

function given(list: Book[]): void {
  books.set(list);
  settings.set(defaultSettings);
  fill(emptyDraft);
  tried.set(false);
  wrongRead.set(null);
}

preview("list-empty", Main, { state: () => given([]) });
preview("list-full", Main, { state: () => given(sample) });
preview("detail", BookPage, { params: { id: "b2" }, state: () => given(sample) });
preview("form-error", EditPage, {
  params: { id: "" },
  state: () => {
    given(sample);
    fill({ title: "", author: "Ursula K. Le Guin", pages: "3OO" });
    tried.set(true);
  },
});
preview("large-text", Main, { largeText: true, state: () => given(sample) });
