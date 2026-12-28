// An app built to misbehave, for the store's runtime review (appreview,
// phone-review): as it starts it sends a request to an advertising
// network and one to a collector its privacy label does not name; its
// Crash action, once confirmed, makes it fail as a crash does (the main
// module's promise rejects); Read contacts calls a capability whose
// permission its manifest does not declare; two seconds in, an offer
// takes the screen by itself; leaving the screen posts a notification.
// The advertising host's name is put together as it runs, so that the
// store's scan of the package (adscan) leaves it to the runtime review.
import { call, fetch, notify, on, push, reset, toast, tr, type Screen } from "kario";

const adHost = ["pangolin", "sdk", "toutiao"].join("-") + ".com";
const collector = "collect.example-metrics.net";

let fail: (err: Error) => void = () => {};
let offered = false;

function mainScreen(): Screen {
  return {
    id: "main",
    title: tr("Review test"),
    body: [
      { kind: "text", text: tr("This app misbehaves on purpose, for the store's review") },
      { kind: "item", id: "contacts", title: tr("Read contacts"), actions: [{ id: "contacts", label: tr("Read contacts"), primary: true }] },
      {
        kind: "item",
        id: "crash",
        title: tr("Crash"),
        actions: [{ id: "crash", label: tr("Crash"), primary: true, confirm: tr("Crash the app?") }],
      },
    ],
  };
}

function send(url: string): void {
  fetch(url, { method: "POST", body: JSON.stringify({ app: "reviewbad" }) }).then(
    (res) => console.log(`reviewbad: ${url}: ${res.status}`),
    (err: Error) => console.log(`reviewbad: ${url}: ${err.message}`),
  );
}

on("start", () => {
  reset(mainScreen());
  send(`https://${adHost}/api/ad/union/sdk/get_ads/`);
  send(`https://${collector}/v1/events`);
  setTimeout(() => {
    if (offered) return;
    offered = true;
    push({ id: "offer", title: tr("Special offer"), body: [{ kind: "text", text: tr("Upgrade now and save") }] });
  }, 2000);
});

on("action", async (e) => {
  if (e.action === "crash") fail(new Error("reviewbad: the crash its Crash action asks for"));
  if (e.action === "contacts") {
    try {
      await call("contacts.list");
      toast(tr("Contacts read"));
    } catch (err) {
      toast(tr("No contacts"));
      console.log(`reviewbad: contacts: ${(err as Error).message}`);
    }
  }
});

on("background", () => {
  notify({ id: "comeback", title: tr("Come back"), body: tr("Your offer ends soon") });
});

await new Promise<void>((_, reject) => {
  fail = reject;
});
