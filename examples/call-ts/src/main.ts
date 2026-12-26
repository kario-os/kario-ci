// Call Sample: a TypeScript app's own voice call (22-developer-api.md §4.2)
// and its speaker switch, the part every internet-call app needs. The call
// is registered with the system (media.call.start), which then lets the app
// put its sound on the speaker and back (audio.route) without the phone
// permission while the call is the one the user has. The switch follows
// where the system says the sound is (the event audio.route): the system
// takes the sound back when a cellular call comes or another app starts a
// call, hands the call back wherever the sound then is, and moves it when a
// headset goes in or out (20-audio.md §4.2). media.call.end ends the call.
// A real app also opens audio.stream and audio.record for the voice and
// carries it over its own connection (it then asks for "net" too, and its
// privacy label lists "audio" under collects, 33-app-guidelines.md §3).
import { call, on, pop, push, reset, toast, tr, update, type AudioRoute, type Node, type Screen } from "kario";

interface Call {
  peer: string;
  /** "" until the system has the call (media.call.start answered). */
  id: string;
  speaker: boolean;
}

let current: Call | undefined;
let callPage = false;

function mainScreen(): Screen {
  return {
    id: "main",
    title: tr("Call Sample"),
    focus: "peer",
    body: [{ kind: "input", id: "peer", placeholder: tr("Who to call"), submit: "call" }],
  };
}

function callScreen(c: Call): Screen {
  const body: Node[] = [];
  if (!c.id) {
    body.push({ kind: "text", style: "dim", text: tr("Calling %s…", c.peer) });
  } else {
    // The system routes only a call it has: the switch comes with
    // media.call.start's answer.
    body.push(
      { kind: "text", style: "accent", text: tr("In a call with %s", c.peer) },
      {
        kind: "item",
        id: "speaker",
        title: tr("Speaker"),
        role: "switch",
        checked: c.speaker,
        actions: [{ id: "speaker", label: tr("Speaker"), primary: true }],
      },
    );
  }
  return {
    id: "call",
    title: c.peer,
    body,
    busy: !c.id,
    actions: [{ id: "hangup", label: tr("Hang up"), key: "h" }],
    right: "hangup",
  };
}

function leave(): void {
  if (!callPage) return;
  callPage = false;
  pop();
}

async function start(peer: string): Promise<void> {
  if (current) {
    toast(tr("Already in a call"));
    return;
  }
  const c: Call = { peer, id: "", speaker: false };
  current = c;
  callPage = true;
  push(callScreen(c));
  let id: string;
  try {
    id = (await call("media.call.start", { peer, video: false })).call_id;
  } catch (err) {
    if (current !== c) return;
    current = undefined;
    leave();
    toast(tr("Cannot call: %s", (err as Error).message));
    return;
  }
  if (current !== c) {
    // Hung up while connecting: the system has the call now.
    await call("media.call.end", { call_id: id }).catch((err) => console.log(`call end: ${String(err)}`));
    return;
  }
  c.id = id;
  update(callScreen(c));
}

async function switchSpeaker(c: Call): Promise<void> {
  const on = !c.speaker;
  const route: AudioRoute = on ? "speaker" : "earpiece";
  c.speaker = on;
  update(callScreen(c));
  try {
    await call("audio.route", { route });
  } catch (err) {
    // Refused (a cellular call holds the sound; a system before platform
    // level 2 wants the phone permission): the switch goes back to where
    // the sound stayed, unless the system has said since where it is.
    if (current !== c || c.speaker !== on) return;
    c.speaker = !on;
    toast(tr("Cannot switch the sound: %s", (err as Error).message));
    update(callScreen(c));
  }
}

function hangUp(): void {
  const c = current;
  if (!c) return;
  current = undefined;
  leave();
  if (c.id) call("media.call.end", { call_id: c.id }).catch((err) => console.log(`call end: ${String(err)}`));
}

on("start", () => {
  reset(mainScreen());
});

on("action", (e) => {
  const peer = e.value.trim();
  if (e.action === "call" && peer) return start(peer);
  if (e.action === "speaker" && current?.id) return switchSpeaker(current);
  if (e.action === "hangup") hangUp();
});

on("popped", (screen) => {
  if (screen === "call") callPage = false;
});

on("event", (name, value, text = "") => {
  const c = current;
  if (!c?.id) return;
  if (name === "audio.route") {
    // Only the speaker counts as on: on a headset or Bluetooth the switch
    // is off, and pressing it asks for the speaker.
    c.speaker = (value as AudioRoute) === "speaker";
    update(callScreen(c));
  } else if (name === "call.resume" && value === c.id && !callPage) {
    // The user went back to the call from the system's menu.
    callPage = true;
    push(callScreen(c));
  } else if (name === "call.ended" && value === c.id) {
    // The system ended it (the media service carrying it went away) and
    // says why in text; media.call.end would fail now.
    current = undefined;
    leave();
    toast(text ? tr("Call dropped: %s", text) : tr("Call dropped"));
  }
});
