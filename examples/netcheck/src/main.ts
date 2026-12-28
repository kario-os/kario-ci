// A TypeScript app's own network against a test server: the selftest's,
// on the device's loopback (shell/fetch_headless.go), over http:// or
// https://. OK on the server's address first asks for its root: a server
// it cannot reach, or whose certificate the phone does not trust (and why:
// fetch's code and reason), is said on the page and the checks do not run.
// Then it runs them in turn: a response read as a stream as it comes, a
// request aborted once the server holds it, cookies kept in the app's own
// jar and sent back only with "include", and a WebSocket echo (wss:// for
// https://). Each says how it went on the page and, in English, on the
// app's log.
import { WebSocket, fetch, on, reset, storage, tr, update, type CertReason, type FetchError, type FetchInit, type Node, type Screen } from "kario";

interface Result {
  ok: boolean;
  text: string;
}

let server = storage.get<string>("server") ?? "";
let lines: string[] = [];
let running = false;

function screen(): Screen {
  const body: Node[] = [
    {
      kind: "input",
      id: "server",
      placeholder: tr("Test server (http:// or https://127.0.0.1:…), OK runs the checks"),
      keyboard: "url",
      value: server,
      submit: "run",
    },
  ];
  for (const text of lines) body.push({ kind: "text", text });
  return { id: "main", title: tr("Network check"), focus: "server", body };
}

/** certWhy is why the phone did not take the server's certificate, in the user's words. */
function certWhy(reason: CertReason | undefined): string {
  switch (reason) {
    case "untrusted":
      return tr("The server's certificate is not from an authority this phone trusts, so the checks did not run");
    case "expired":
    case "not_yet_valid":
      return tr("The server's certificate does not fit the phone's date (check the date and time), so the checks did not run");
    case "name":
      return tr("The server's certificate is for another server, so the checks did not run");
  }
  return tr("This phone does not trust the server's certificate, so the checks did not run");
}

/** reach asks for the server's root: the lines that say why the checks do not run, none when it answered. */
async function reach(base: string): Promise<string[]> {
  try {
    await (await fetch(base + "/")).text();
    return [];
  } catch (err) {
    const { message, code, reason } = err as FetchError;
    console.log(`netcheck: not reached${code ? ` (${code}${reason ? " " + reason : ""})` : ""}: ${message}`);
    // A certificate the phone does not take has code "certificate" and why
    // in reason from platform level 2 on (docs/22 §9.4); on an older system
    // only the message names the certificate, in both engines' words.
    if (code === "certificate" || /certificate/i.test(message)) {
      return [tr("Certificate not trusted"), certWhy(reason)];
    }
    return [tr("Cannot reach the server: %s", message)];
  }
}

/** stream reads /stream as it comes: the server sends half of it, waits a second, then the rest. */
async function stream(base: string): Promise<Result> {
  const res = await fetch(base + "/stream");
  if (!res.body) return { ok: false, text: tr("Stream: no body") };
  const reader = res.body.getReader();
  let bytes = 0;
  let chunks = 0;
  let first = 0;
  let last = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    last = Date.now();
    if (!chunks) first = last;
    bytes += value.byteLength;
    chunks++;
  }
  console.log(`netcheck stream: ${bytes} bytes in ${chunks} chunks, the first ${last - first} ms before the last`);
  const asTheyCame = last - first >= 500;
  return {
    ok: res.ok && asTheyCame,
    text: asTheyCame
      ? tr("Stream: %d bytes in %d chunks, read as they came", bytes, chunks)
      : tr("Stream: %d bytes in %d chunks, all at once", bytes, chunks),
  };
}

/**
 * abort aborts a request to /hold, which never answers, once the server
 * holds it (/held answers "true" then): on a timer it could go while the
 * request is still connecting, never reaching the server.
 */
async function abort(base: string): Promise<Result> {
  const c = new AbortController();
  const t0 = Date.now();
  const hold = fetch(base + "/hold", { signal: c.signal }).then(
    () => "",
    (err: unknown) => (err as Error).name,
  );
  let held = "";
  try {
    held = await (await fetch(base + "/held")).text();
  } finally {
    c.abort();
  }
  const name = await hold;
  if (!name) return { ok: false, text: tr("Abort: the request was answered") };
  if (held !== "true") return { ok: false, text: tr("Abort: the server did not hold the request") };
  console.log(`netcheck abort: ${name} after ${Date.now() - t0} ms`);
  return { ok: name === "AbortError", text: tr("Abort: %s", name) };
}

/** cookies: what the jar sends before /cookie/set sets two, then without and with "include". */
async function cookies(base: string): Promise<Result> {
  const include: FetchInit = { credentials: "include" };
  const sent = async (init?: FetchInit) => (await (await fetch(base + "/cookie/get", init)).text()) || "-";
  const before = await sent(include);
  await (await fetch(base + "/cookie/set", include)).text();
  const without = await sent();
  const back = await sent(include);
  console.log(`netcheck cookies: before ${before}, sent back ${back}, without include ${without}`);
  return {
    ok: back.includes("sid=netcheck") && without === "-",
    text: tr("Cookies: before %s, sent back %s, without “include” %s", before, back, without),
  };
}

/** echo sends a text message to /ws and closes once the server echoes it. */
function echo(base: string): Promise<Result> {
  const text = "hello kario";
  return new Promise((resolve) => {
    let got = "";
    const ws = new WebSocket(base.replace(/^http/, "ws") + "/ws");
    ws.onopen = () => ws.send(text);
    ws.onmessage = (e) => {
      got = typeof e.data === "string" ? e.data : "(binary)";
      ws.close(1000, "done");
    };
    ws.onclose = (e) => {
      console.log(`netcheck websocket: echoed "${got}", closed ${e.code} clean ${e.wasClean}`);
      resolve({ ok: got === text && e.code === 1000 && e.wasClean, text: tr("WebSocket: echoed “%s”, closed %d", got, e.code) });
    };
  });
}

const checks: [string, (base: string) => Promise<Result>][] = [
  ["stream", stream],
  ["abort", abort],
  ["cookies", cookies],
  ["websocket", echo],
];

async function run(value: string): Promise<void> {
  if (running) return;
  running = true;
  server = value.trim().replace(/\/+$/, "");
  storage.set("server", server);
  lines = [];
  update(screen());
  const unreached = await reach(server);
  if (unreached.length) {
    lines = unreached;
    update(screen());
    running = false;
    return;
  }
  let passed = 0;
  for (const [name, check] of checks) {
    let r: Result;
    try {
      r = await check(server);
    } catch (err) {
      console.log(`netcheck ${name}: ${String(err)}`);
      r = { ok: false, text: tr("%s failed: %s", name, (err as Error).message) };
    }
    if (r.ok) passed++;
    lines.push(r.text);
    update(screen());
  }
  console.log(`netcheck: ${passed} of ${checks.length} passed`);
  lines.push(
    passed === checks.length
      ? tr("All %d checks passed", passed)
      : tr("%d of %d checks failed", checks.length - passed, checks.length),
  );
  update(screen());
  running = false;
}

on("start", () => reset(screen()));

on("action", (e) => {
  if (e.action === "run") void run(e.value);
});
