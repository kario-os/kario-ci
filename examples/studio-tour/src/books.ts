// The reading log's data and rules, apart from its pages: a book, what is
// wrong with the form that edits one, the order the list shows them in.
// It imports nothing, so the tests take it as it is.

export interface Book {
  /** Stable for the book's life: the list item's id and the detail page's parameter. */
  id: string;
  title: string;
  author: string;
  pages: number;
  /** The page the reader is on, 0 to pages. */
  read: number;
  /** When it last changed (ms since the epoch): the "recent" order. */
  changed: number;
  /** The photo of its cover, "media:p<N>": the system's photo library has the file. */
  cover?: string;
}

export type Sort = "recent" | "title" | "progress";

export const SORTS: readonly Sort[] = ["recent", "title", "progress"];

export interface Settings {
  sort: Sort;
  hideFinished: boolean;
  /** The list's trailing text: 38% rather than 120/320. */
  percent: boolean;
}

export const defaultSettings: Settings = { sort: "recent", hideFinished: false, percent: true };

export const MAX_TITLE = 80;
export const MAX_PAGES = 20000;

/** What the edit form holds: the inputs' text as typed. */
export interface Draft {
  title: string;
  author: string;
  pages: string;
}

export const emptyDraft: Draft = { title: "", author: "", pages: "" };

/** A problem with one field of a draft, or with the page a reader logs. */
export type Problem =
  | { field: "title"; code: "empty" }
  | { field: "title"; code: "long"; max: number }
  | { field: "pages"; code: "range"; max: number }
  | { field: "pages"; code: "below-read"; read: number }
  | { field: "read"; code: "range"; max: number };

export function finished(b: Book): boolean {
  return b.read >= b.pages;
}

export function fraction(b: Book): number {
  return b.pages > 0 ? Math.min(1, b.read / b.pages) : 0;
}

export function percent(b: Book): number {
  return Math.floor(fraction(b) * 100);
}

/** wholeNumber is the text as a number of pages: digits only, no sign or fraction. */
export function wholeNumber(text: string): number | undefined {
  const t = text.trim();
  return /^\d{1,6}$/.test(t) ? Number(t) : undefined;
}

/** check lists what is wrong with a draft; read is the page the book is on (0 for a new one). */
export function check(d: Draft, read = 0): Problem[] {
  const out: Problem[] = [];
  const title = d.title.trim();
  if (!title) out.push({ field: "title", code: "empty" });
  else if ([...title].length > MAX_TITLE) out.push({ field: "title", code: "long", max: MAX_TITLE });
  const n = wholeNumber(d.pages);
  if (n === undefined || n < 1 || n > MAX_PAGES) out.push({ field: "pages", code: "range", max: MAX_PAGES });
  else if (n < read) out.push({ field: "pages", code: "below-read", read });
  return out;
}

/** checkRead is what is wrong with a page the reader logs for b, if anything. */
export function checkRead(b: Book, text: string): Problem | undefined {
  const n = wholeNumber(text);
  return n === undefined || n > b.pages ? { field: "read", code: "range", max: b.pages } : undefined;
}

/** saveDraft is the book a valid draft makes: a new one (id and now given) or old changed. */
export function saveDraft(d: Draft, now: number, old?: Book): Book {
  const pages = wholeNumber(d.pages)!;
  const b: Book = {
    id: old?.id ?? `b${now.toString(36)}`,
    title: d.title.trim(),
    author: d.author.trim(),
    pages,
    read: Math.min(old?.read ?? 0, pages),
    changed: now,
  };
  if (old?.cover) b.cover = old.cover;
  return b;
}

export function draftOf(b: Book): Draft {
  return { title: b.title, author: b.author, pages: String(b.pages) };
}

/** shown is the list as the settings order and filter it. */
export function shown(books: readonly Book[], s: Settings): Book[] {
  const list = s.hideFinished ? books.filter((b) => !finished(b)) : [...books];
  switch (s.sort) {
    case "title":
      return list.sort((a, b) => a.title.localeCompare(b.title) || a.id.localeCompare(b.id));
    case "progress":
      return list.sort((a, b) => fraction(b) - fraction(a) || b.changed - a.changed);
    default:
      return list.sort((a, b) => b.changed - a.changed);
  }
}
