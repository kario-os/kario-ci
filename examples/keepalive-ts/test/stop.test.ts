// The sample under a fake Shell (kario test): a message that came while the
// app was in the background is in the state it hands over as the system
// stops it to free memory, and on the screen again in the next process.
import { expectEqual, launch, test } from "@kario/test";

test("a message that came in the background survives the low-memory stop", async () => {
  const app = await launch({ storage: {} });
  await app.type("wss://chat.example/live");
  await app.key("enter");
  const server = await app.websocket();
  expectEqual(await server.next(), "HELLO", "the first message");
  expectEqual(await app.background(), { last: "" }, "the state on leaving the screen");
  server.send("hello");
  await app.settle();
  expectEqual(await app.stop(), { last: "hello" }, "the state as the system stops the app");
  const again = await app.relaunch();
  again.expect("Last message: hello");
  again.expect("Not connected");
});
