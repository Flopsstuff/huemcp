import { test, before, after, beforeEach } from "node:test";
import assert from "node:assert/strict";
import { HueBridgeClient } from "./hue-bridge-client.js";
import { normalizeName, getHome, setLight, activateScene } from "./home.js";
import { startFakeBridge, makeHome, FakeBridge, FakeCall, API_KEY } from "./fake-hue-bridge.js";

let bridge: FakeBridge;
let client: HueBridgeClient;

before(async () => {
  bridge = await startFakeBridge();
  client = new HueBridgeClient(bridge.address, API_KEY, 1000);
});
after(() => bridge.close());
beforeEach(() => {
  bridge.home = makeHome();
  bridge.calls.length = 0;
  bridge.respond = null;
});

const lastCall = (): FakeCall => bridge.calls.at(-1)!;

test("names ignore case, ё, punctuation and extra spaces", () => {
  assert.equal(normalizeName("  ГОСТИНАЯ. "), "гостиная");
  assert.equal(normalizeName("Тёплый   белый"), "теплый белый");
  assert.equal(normalizeName("«Первый этаж»"), "первый этаж");
  assert.equal(normalizeName("Living-Room"), "living room");
});

test("get_home is a short text of rooms, zones, lights and scenes", async () => {
  assert.equal(
    await getHome(client),
    [
      "Rooms:",
      "- Гостиная [partly on]: Торшер 60%, Потолок off, Лента 100%. Scenes: Отдых, Яркий",
      "- Спальня [off]: Ночник unreachable, Спальня. Scenes: Отдых",
      "- Кабинет [on]: Кабинет 50%",
      "Zones:",
      "- Первый этаж [partly on]: Торшер, Потолок, Лента, Кабинет. Scenes: Вечер",
      "Lights without a room: Гирлянда off",
      "Scenes without a room: Кино",
    ].join("\n")
  );
});

test("a room by name in any case: brightness in percent turns it on", async () => {
  const reply = await setLight(client, { target: "гостиная", brightness: 40 });
  assert.deepEqual(lastCall(), { path: "/groups/1/action", body: { on: true, bri: 102 } });
  assert.equal(reply, 'OK: room "Гостиная" — on, brightness 40%.');
});

test("a light by name, color by a Russian name", async () => {
  await setLight(client, { target: "ТОРШЕР", color: "Красный" });
  assert.equal(lastCall().path, "/lights/1/state");
  assert.equal(lastCall().body.on, true);
  const [x, y] = lastCall().body.xy as number[];
  assert.ok(x > 0.65 && y < 0.35, `red expected, got ${x}, ${y}`);
});

test("whites go out as a color temperature, or as xy for a lamp without one", async () => {
  await setLight(client, { target: "Потолок", color: "warm white" });
  assert.deepEqual(lastCall().body, { on: true, ct: 370 });

  await setLight(client, { target: "Лента", color: "холодный белый" });
  assert.deepEqual(lastCall().body, { on: true, xy: [0.3127, 0.329] });
});

test("a color for a lamp that has none is refused before the bridge is asked", async () => {
  await assert.rejects(setLight(client, { target: "Потолок", color: "red" }), /cannot show red: no lamp there has color/);
  await assert.rejects(setLight(client, { target: "Гирлянда", color: "white" }), /no lamp there has adjustable white or color/);
  assert.equal(bridge.calls.length, 0);
});

test("an unknown color lists the known ones", async () => {
  await assert.rejects(setLight(client, { target: "Торшер", color: "серобуромалиновый" }), /Unknown color .* Use one of: red, orange/);
});

test("a name shared by a room and a light is an error with both, and kind settles it", async () => {
  await assert.rejects(
    setLight(client, { target: "спальня", on: true }),
    /"спальня" fits more than one: room "Спальня", light "Спальня"\..*"kind"/
  );
  assert.equal(bridge.calls.length, 0);

  await setLight(client, { target: "спальня", kind: "light", on: true });
  assert.equal(lastCall().path, "/lights/5/state");
  await setLight(client, { target: "спальня", kind: "room", on: true });
  assert.equal(lastCall().path, "/groups/2/action");
});

test("a room and its only lamp with one name are the same lights, so nothing to ask", async () => {
  await setLight(client, { target: "кабинет", on: false });
  assert.deepEqual(lastCall(), { path: "/groups/3/action", body: { on: false } });
});

test("a part of exactly one name is accepted, a part of several is not", async () => {
  await setLight(client, { target: "торш", on: false });
  assert.equal(lastCall().path, "/lights/1/state");

  await assert.rejects(setLight(client, { target: "т", on: false }), /fits more than one/);
});

test("an unknown name lists what there is", async () => {
  await assert.rejects(setLight(client, { target: "Балкон", on: true }), (error: Error) => {
    assert.equal(
      error.message,
      'No room, zone or light is called "Балкон". Available rooms: Гостиная, Спальня, Кабинет; ' +
        "zones: Первый этаж; lights: Торшер, Потолок, Лента, Ночник, Спальня, Кабинет, Гирлянда."
    );
    return true;
  });
});

test("all lights, in English and in Russian", async () => {
  await setLight(client, { target: "all", on: false });
  assert.deepEqual(lastCall(), { path: "/groups/0/action", body: { on: false } });
  const reply = await setLight(client, { target: "Весь свет", on: false });
  assert.deepEqual(lastCall(), { path: "/groups/0/action", body: { on: false } });
  assert.match(reply, /^OK: all lights — off\./);
});

test("a relative change is sent as bri_inc and does not turn on what is off", async () => {
  await setLight(client, { target: "Гостиная", brightness_delta: -15 });
  assert.deepEqual(lastCall(), { path: "/groups/1/action", body: { bri_inc: -38 } });

  await assert.rejects(setLight(client, { target: "Потолок", brightness_delta: 20 }), /Light "Потолок" is off/);

  await setLight(client, { target: "Потолок", on: true, brightness_delta: 20 });
  assert.deepEqual(lastCall().body, { on: true, bri_inc: 51 });
});

test("brightness 0 turns off, and off cannot be mixed with other changes", async () => {
  await setLight(client, { target: "Торшер", brightness: 0 });
  assert.deepEqual(lastCall().body, { on: false });

  await assert.rejects(setLight(client, { target: "Торшер", on: false, brightness: 50 }), /cannot be combined/);
  await assert.rejects(setLight(client, { target: "Торшер", brightness: 50, brightness_delta: 5 }), /not both/);
  await assert.rejects(setLight(client, { target: "Торшер" }), /Nothing to change/);
  await assert.rejects(setLight(client, { target: "Торшер", brightness: 150 }), /from 0 to 100/);
  await assert.rejects(setLight(client, { on: true }), /target is required/);
});

test("a lamp without power is mentioned, since the bridge reports success for it", async () => {
  const single = await setLight(client, { target: "Ночник", on: true });
  assert.match(single, /But it does not answer the bridge/);

  const room = await setLight(client, { target: "Спальня", kind: "room", on: true });
  assert.match(room, /Not answering the bridge: Ночник\./);
});

test("an error from the bridge reaches the caller", async () => {
  bridge.respond = (path) => [
    { success: { [`${path}/on`]: true } },
    { error: { type: 6, address: `${path}/bri`, description: "parameter, bri, not available" } },
  ];
  await assert.rejects(setLight(client, { target: "Гирлянда", brightness: 50 }), /Only partly applied\. Changed: on\. Failed: parameter, bri/);
});

test("a scene by name within a room", async () => {
  const reply = await activateScene(client, { scene: "отдых", room: "гостиная" });
  assert.deepEqual(lastCall(), { path: "/groups/1/action", body: { scene: "a1" } });
  assert.equal(reply, 'OK: scene "Отдых" in "Гостиная" is on.');
});

test("a scene name that several rooms have asks for the room", async () => {
  await assert.rejects(
    activateScene(client, { scene: "Отдых" }),
    /"Отдых" fits more than one scene: "Отдых" in "Гостиная", "Отдых" in "Спальня"\. Repeat with "room"\./
  );
  assert.equal(bridge.calls.length, 0);
});

test("a scene with a unique name needs no room; a zone's scene goes to the zone", async () => {
  await activateScene(client, { scene: "вечер" });
  assert.deepEqual(lastCall(), { path: "/groups/4/action", body: { scene: "z1" } });
});

test("of two scenes with one name in one room the newer is used", async () => {
  await activateScene(client, { scene: "Яркий" });
  assert.deepEqual(lastCall(), { path: "/groups/1/action", body: { scene: "a3" } });
});

test("a scene without a room is recalled on all lights; an app's scratch scene is not offered", async () => {
  await activateScene(client, { scene: "кино" });
  assert.deepEqual(lastCall(), { path: "/groups/0/action", body: { scene: "l2" } });

  await assert.rejects(activateScene(client, { scene: "Old scene" }), /No scene is called "Old scene"/);
});

test("an unknown scene lists the scenes, by room or of the room asked for", async () => {
  await assert.rejects(activateScene(client, { scene: "Дискотека" }), (error: Error) => {
    assert.equal(
      error.message,
      'No scene is called "Дискотека". Available: Гостиная: Отдых, Яркий; Спальня: Отдых; Первый этаж: Вечер; no room: Кино.'
    );
    return true;
  });
  await assert.rejects(activateScene(client, { scene: "Вечер", room: "Спальня" }), (error: Error) => {
    assert.equal(error.message, 'No scene is called "Вечер" in room "Спальня". Available: Отдых.');
    return true;
  });
  await assert.rejects(activateScene(client, { scene: "Отдых", room: "Торшер" }), /No room or zone is called "Торшер"/);
});
