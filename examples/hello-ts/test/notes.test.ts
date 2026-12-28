// The sample's notes on a full disk under a fake Shell (kario test): the
// system says so, in its words or its dialog, and not the runtime's error;
// the notes stay, and with room again the next change writes them all.
import { expectEqual, launch, test } from "@kario/test";

const told = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again.";

test("the disk full: the system says so in its words, the notes stay; with room again the next change writes them all", async () => {
  const app = await launch({ storage: {}, diskFull: true, capabilities: { "storage.full": () => ({ shown: false, text: told }) } });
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

test("the disk full and the system's dialog shown: the app adds nothing", async () => {
  const app = await launch({ storage: {}, diskFull: true, capabilities: { "storage.full": () => ({ shown: true, text: told }) } });
  await app.type("Milk");
  await app.key("enter");
  await app.settle();
  app.expect("Added “Milk”");
  app.expectGone("Storage full");
  expectEqual(app.calls.filter((c) => c.cap === "storage.full").length, 1, "storage.full asked once");
});

test("the disk full on a system without storage.full: the app says so itself", async () => {
  const app = await launch({ storage: {}, lang: "es", platform: 1, diskFull: true });
  await app.type("Leche");
  await app.key("enter");
  await app.settle();
  app.expect("El almacenamiento del teléfono está lleno, así que las notas no se guardaron.");
  app.expect("Leche");
});
