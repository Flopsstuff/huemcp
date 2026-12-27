import { test, before, after, beforeEach } from "node:test";
import assert from "node:assert/strict";
import { HueBridgeClient } from "./hue-bridge-client.js";
import { startFakeBridge, FakeBridge, API_KEY } from "./fake-hue-bridge.js";

let bridge: FakeBridge;
let client: HueBridgeClient;

before(async () => {
  bridge = await startFakeBridge();
  client = new HueBridgeClient(bridge.address, API_KEY, 300);
});
after(() => bridge.close());
beforeEach(() => {
  bridge.calls.length = 0;
  bridge.respond = null;
  bridge.hang = false;
});

test("lists lights, rooms, zones and scenes", async () => {
  assert.equal((await client.listLights())["1"].name, "Торшер");
  assert.deepEqual(Object.keys(await client.listRooms()), ["1", "2", "3"]);
  assert.deepEqual(Object.keys(await client.listZones()), ["4"]);
  assert.equal((await client.listScenes()).a1.name, "Отдых");
});

test("a state change that succeeds resolves", async () => {
  await client.setLightState("1", { on: true, brightness: 100 });
  assert.deepEqual(bridge.calls, [{ path: "/lights/1/state", body: { on: true, bri: 100 } }]);
});

test("a bridge that stalls fails after the timeout instead of hanging", async () => {
  bridge.hang = true;
  const started = Date.now();
  await assert.rejects(client.listLights(), /did not answer within 300 ms/);
  assert.ok(Date.now() - started < 2000);
});

test("an error in any element of the reply fails the call and names what went through", async () => {
  bridge.respond = (path) => [
    { success: { [`${path}/on`]: true } },
    { error: { type: 201, address: `${path}/bri`, description: "parameter, bri, is not modifiable. Device is set to off." } },
  ];
  await assert.rejects(
    client.setLightState("1", { on: true, brightness: 100 }),
    /Only partly applied\. Changed: on\. Failed: parameter, bri, is not modifiable/
  );
});

test("a reply of errors only reports each of them", async () => {
  bridge.respond = () => [
    { error: { type: 6, address: "/lights/1/state/xy", description: "parameter, xy, not available" } },
    { error: { type: 6, address: "/lights/1/state/ct", description: "parameter, ct, not available" } },
  ];
  await assert.rejects(client.changeLight("1", { xy: [0.1, 0.1], ct: 200 }), (error: Error) => {
    assert.equal(error.message, "parameter, xy, not available; parameter, ct, not available");
    return true;
  });
});

test("an error from a GET is thrown", async () => {
  const stranger = new HueBridgeClient(bridge.address, "wrong-key", 300);
  await assert.rejects(stranger.listLights(), /unauthorized user/);
});

test("an unreachable bridge is reported without the API key", async () => {
  const address = bridge.address;
  const closed = await startFakeBridge();
  const dead = closed.address;
  await closed.close();
  assert.notEqual(dead, address);

  const lost = new HueBridgeClient(dead, API_KEY, 300);
  await assert.rejects(lost.listLights(), (error: Error) => {
    assert.match(error.message, /Cannot reach Hue Bridge at 127\.0\.0\.1/);
    assert.ok(!error.message.includes(API_KEY));
    return true;
  });
});

test("an id cannot step out of its resource", async () => {
  await client.changeLight("../groups/0", { on: false });
  assert.equal(bridge.calls[0].path, "/lights/..%2Fgroups%2F0/state");
});
