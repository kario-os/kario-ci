// The tutorial's app under a fake Shell (kario test).
import { expectEqual, launch, test } from "@kario/test";
import type { App } from "@kario/test";

// The reminder's row is a switch as Settings' are, so the page shows no
// words for its state: the screen reader says "switch, on" from checked.
function reminderOn(app: App): boolean {
  const n = app.find("reminder");
  const ok = n?.actions?.find((a) => a.primary)?.label;
  expectEqual([n?.title, n?.role, n?.trailing, n?.subtitle, ok], ["Daily reminder", "switch", undefined, undefined, "Switch"], "the reminder's row");
  return !!n?.checked;
}

test("a note is added from the input, shown newest first, counted", async () => {
  const app = await launch();
  app.expect("No notes yet");
  await app.type("Milk");
  await app.key("enter");
  await app.type("Bread");
  await app.key("enter");
  app.expect("Added “Bread”");
  app.expect("2 notes");
  expectEqual(app.screen.body.filter((n) => n.kind === "item").map((n) => n.title), ["Bread", "Milk"], "the list");
  await app.wait("2 notes");
  await app.wait("Notes\nWrite a note\nBread", 4000);
});

test("OK opens a note; the clipboard is a capability; Back returns", async () => {
  const app = await launch({ capabilities: { "clipboard.set": () => ({}) } });
  await app.type("Milk");
  await app.key("enter");
  await app.key("down");
  await app.key("enter");
  app.at("note");
  app.expect("4 characters");
  await app.key("enter");
  app.expect("Copied “Milk”");
  expectEqual(app.calls.at(-1), { cap: "clipboard.set", args: { text: "Milk" } }, "the last call");
  await app.key("esc");
  app.at("main");
});

test("push data adds a note once; the app says so only when the system did not", async () => {
  const app = await launch({ capabilities: { "push.register": () => ({ token: "tok-1" }) } });
  expectEqual(app.calls[0], { cap: "push.register" }, "the first call");
  const push = (id: string, note: string, notified = false) =>
    app.event("push", JSON.stringify({ id, data: JSON.stringify({ note }), sent: 1, notified }));
  await push("p1", "Milk");
  app.expect("Received “Milk”");
  app.expect("1 notes");
  await push("p1", "Milk");
  app.expect("1 notes");
  await app.event("push", JSON.stringify({ id: "p2", data: "not JSON", sent: 1 }));
  await push("p3", "Bread", true);
  app.expect("2 notes");
  app.expectGone("Received “Bread”");
  await app.choose("Push and reminders");
  app.at("push");
  app.expect("tok-1");
});

test("the push token goes to the app's own server with fetch; a refusal says what the server answered", async () => {
  let status = 200;
  const app = await launch({
    capabilities: { "push.register": () => ({ token: "tok-1" }) },
    fetch: () => ({ status }),
  });
  await app.choose("Push and reminders");
  app.focusOn("server");
  await app.type("https://notes.example/");
  await app.key("enter");
  app.expect("Sent the token to https://notes.example");
  const req = app.fetches.at(-1)!;
  expectEqual(
    { url: req.url, method: req.method, type: req.headers["Content-Type"], body: JSON.parse(String.fromCharCode(...req.body!)) },
    { url: "https://notes.example/register", method: "POST", type: "application/json", body: { app: app.appId, token: "tok-1" } },
    "the request",
  );
  status = 403;
  await app.key("enter");
  app.expect("The server answered 403");
});

test("a note a push brought in the background is kept for the next process", async () => {
  const app = await launch();
  await app.background();
  await app.event("push", JSON.stringify({ id: "p1", data: JSON.stringify({ note: "Milk" }), sent: 1, notified: true }));
  app.kill();
  const again = await launch({ storage: { ...app.storage } });
  again.expect("Milk");
  again.expect("1 notes");
});

test("the daily reminder is a background job: it notifies, and turning it off cancels it", async () => {
  const app = await launch({ capabilities: { "job.schedule": () => ({ ok: true }), "job.cancel": () => ({ ok: true }) } });
  await app.type("Milk");
  await app.key("enter");
  await app.event("job", "digest");
  expectEqual(app.notifications, [], "the notifications while it is off");
  await app.choose("Push and reminders");
  expectEqual(reminderOn(app), false, "the reminder at first");
  await app.key("enter");
  expectEqual(reminderOn(app), true, "the reminder after OK");
  expectEqual(app.calls.at(-1), { cap: "job.schedule", args: { id: "digest", every_min: 1440 } }, "the call");
  await app.background();
  await app.event("job", "digest");
  expectEqual(app.notifications, [{ id: "digest", title: "1 notes", body: "Milk" }], "the notifications");
  const again = await app.relaunch();
  again.at("push");
  expectEqual(reminderOn(again), true, "the reminder after a tombstone");
  await again.key("enter");
  expectEqual(reminderOn(again), false, "the reminder turned off");
  expectEqual(again.calls.at(-1), { cap: "job.cancel", args: { id: "digest" } }, "the call");
});

test("the reminder switch shows at once, before the system answers", async () => {
  let answer: (v: unknown) => void = () => {};
  const app = await launch({ capabilities: { "job.schedule": () => new Promise((r) => (answer = r)) } });
  await app.choose("Push and reminders");
  await app.key("enter");
  expectEqual(reminderOn(app), true, "the reminder before the answer");
  answer({ ok: true });
  await app.settle();
  expectEqual(reminderOn(app), true, "the reminder after it");
});

test("a job the system refuses leaves the reminder off and says why", async () => {
  const app = await launch({
    capabilities: {
      "job.schedule": () => {
        throw new Error("a job needs an id and at least 15 minutes between runs");
      },
    },
  });
  await app.choose("Push and reminders");
  await app.key("enter");
  app.expect("Reminder not changed: a job needs an id and at least 15 minutes between runs");
  expectEqual(reminderOn(app), false, "the reminder");
});

test("a refused capability says why; cancelling says so", async () => {
  let answer = "the system said no";
  const app = await launch({
    capabilities: {
      "clipboard.set": () => {
        throw new Error(answer);
      },
    },
  });
  await app.type("Milk");
  await app.key("enter");
  await app.focusOn("Milk");
  await app.type("c");
  app.expect("Copy failed: the system said no");
  answer = "cancelled";
  await app.choose("Copy");
  app.expect("Not copied");
});

test("delete asks first, the right soft key clears all", async () => {
  const app = await launch();
  for (const t of ["a", "b", "c"]) {
    await app.type(t);
    await app.key("enter");
  }
  app.focusOn("b");
  await app.choose("Delete");
  expectEqual(app.confirmed, ["Delete this note?"], "the confirmations");
  app.expect("2 notes");
  await app.key("f2");
  app.expect("No notes yet");
});

test("notes outlive the process; the open note comes back after a tombstone", async () => {
  const app = await launch();
  await app.type("Milk");
  await app.key("enter");
  await app.press("Milk");
  app.at("note");
  await app.background();
  const again = await app.relaunch();
  again.at("note");
  again.expect("Milk");
  await again.key("esc");
  again.expect("1 notes");
  const fresh = await again.relaunch({ restored: undefined });
  fresh.at("main");
  fresh.expect("Milk");
});

test("the disk full: the system says so in its words, the notes stay; with room again the next change writes them all", async () => {
  const told = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again.";
  const app = await launch({ diskFull: true, capabilities: { "storage.full": () => ({ shown: false, text: told }) } });
  await app.type("Milk");
  await app.key("enter");
  await app.settle();
  app.expect(told);
  app.expect("1 notes");
  expectEqual(app.calls.filter((c) => c.cap === "storage.full").length, 1, "storage.full asked once");
  expectEqual(app.storage.notes, undefined, "nothing written");
  app.diskFull = false;
  await app.type("Bread");
  await app.key("enter");
  await app.settle();
  expectEqual((JSON.parse(app.storage.notes ?? "[]") as { text: string }[]).map((n) => n.text), ["Milk", "Bread"], "both written");
});

test("the disk full on a system without storage.full: the app says so itself", async () => {
  const app = await launch({ lang: "es", platform: 1, diskFull: true });
  await app.type("Leche");
  await app.key("enter");
  await app.settle();
  app.expect("El almacenamiento del teléfono está lleno, así que las notas no se guardaron.");
  app.expect("Leche");
});

test("Spanish", async () => {
  const app = await launch({ lang: "es" });
  app.expect("Todavía no hay notas");
});
