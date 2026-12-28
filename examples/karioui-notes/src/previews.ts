// Previews (kario preview): the notes page drawn with sample notes on each
// form factor, without the app running (34-app-tutorial.md §3). kario build
// leaves this file out.
import { preview } from "@kario/ui";
import { Main, notes } from "./main";

preview("empty", Main, { state: () => notes.set([]) });
preview("three", Main, {
  state: () =>
    notes.set([
      { text: "Milk", at: 1 },
      { text: "Bread", at: 2 },
      { text: "Call the dentist at 10", at: 3 },
    ]),
});
