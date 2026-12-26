// The sample under a fake Shell (kario test): the speaker switch puts the
// app's own call on the speaker and back (audio.route), follows where the
// system says the sound is (the event audio.route), goes back when the
// system refuses, and Hang up ends the call (media.call.end). Hung up while
// connecting, the call the system then has is ended; ended by the system,
// the call page closes and the toast says why.
import { expectEqual, launch, test, type App, type Capability } from "@kario/test";

function answers(): Record<string, Capability> {
  return {
    "media.call.start": () => ({ call_id: "c1", local: "", remote: "" }),
    "media.call.end": () => ({}),
    "audio.route": () => ({}),
  };
}

function speaker(app: App): boolean | undefined {
  return app.find("speaker")?.checked;
}

async function dial(app: App): Promise<void> {
  await app.type("alice");
  await app.key("enter");
  app.at("call");
  app.expect("In a call with alice");
  expectEqual(app.calls[0], { cap: "media.call.start", args: { peer: "alice", video: false } }, "the first call");
}

test("the speaker switch follows where the system says the call's sound is", async () => {
  const app = await launch({ capabilities: answers() });
  await dial(app);
  expectEqual(speaker(app), false, "the switch as the call starts");
  await app.press("speaker");
  expectEqual([speaker(app), app.calls.at(-1)], [true, { cap: "audio.route", args: { route: "speaker" } }], "pressed");
  await app.press("speaker");
  expectEqual([speaker(app), app.calls.at(-1)], [false, { cap: "audio.route", args: { route: "earpiece" } }], "pressed again");
  const asked = app.calls.length;
  for (const [route, on] of [
    ["speaker", true],
    ["earpiece", false],
    ["speaker", true],
    ["headset", false],
    ["bluetooth", false],
  ] as const) {
    await app.event("audio.route", route);
    expectEqual(speaker(app), on, `the switch after the system said ${route}`);
  }
  expectEqual(app.calls.length, asked, "calls while the system moved the sound");
  await app.press("speaker");
  expectEqual([speaker(app), app.calls.at(-1)], [true, { cap: "audio.route", args: { route: "speaker" } }], "pressed on Bluetooth");
  // Away from the call page, the switch still follows; back from the
  // system's menu, the page shows where the sound is.
  await app.back();
  app.at("main");
  await app.event("audio.route", "earpiece");
  await app.event("call.resume", "c1");
  app.at("call");
  expectEqual(speaker(app), false, "the switch back on the call page");
  await app.key("f2");
  app.at("main");
  expectEqual(app.calls.at(-1), { cap: "media.call.end", args: { call_id: "c1" } }, "the last call");
});

test("refused, the switch goes back to where the sound stayed and says why", async () => {
  const refused = "permission not declared in manifest: phone";
  const app = await launch({
    capabilities: {
      ...answers(),
      "audio.route": () => {
        throw new Error(refused);
      },
    },
  });
  await dial(app);
  await app.press("speaker");
  expectEqual(speaker(app), false, "the switch once refused");
  expectEqual(app.toasts.at(-1), `Cannot switch the sound: ${refused}`, "the toast");
});

test("hung up while connecting: the call the system then has is ended", async () => {
  let connect = (_: unknown) => {};
  const app = await launch({
    capabilities: {
      ...answers(),
      "media.call.start": () => new Promise((r) => (connect = r)),
    },
  });
  await app.type("alice");
  await app.key("enter");
  app.at("call");
  app.expect("Calling alice…");
  expectEqual(app.find("speaker"), undefined, "a switch before the system has the call");
  await app.key("f2");
  app.at("main");
  connect({ call_id: "c1", local: "", remote: "" });
  await app.settle();
  expectEqual(app.calls.at(-1), { cap: "media.call.end", args: { call_id: "c1" } }, "the last call");
});

test("ended by the system: the call page closes and says why, and the app does not end it again", async () => {
  const app = await launch({ capabilities: answers() });
  await dial(app);
  await app.event("call.ended", "c1", "the media service stopped");
  app.at("main");
  expectEqual(app.toasts.at(-1), "Call dropped: the media service stopped", "the toast");
  await app.event("audio.route", "speaker");
  expectEqual(app.calls.map((c) => c.cap), ["media.call.start"], "the calls");
});

test("ended by the system without a reason: the toast says only that it dropped", async () => {
  const app = await launch({ capabilities: answers() });
  await dial(app);
  await app.event("call.ended", "c1");
  app.at("main");
  expectEqual(app.toasts.at(-1), "Call dropped", "the toast");
});
