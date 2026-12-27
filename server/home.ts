// Name-based tools: get_home, set_light, activate_scene.
//
// The id-based tools make the caller list lights or groups first and pass an
// id back. These take the name a person would say, so one call is enough for a
// voice assistant. A name that matches nothing, or more than one thing, is an
// error that lists the choices: the wrong lamp is worse than a second call.

import {
  HueBridgeClient,
  HueGroup,
  HueGroupsResponse,
  HueLight,
  HueLightsResponse,
  HueScene,
  HueScenesResponse,
  HueStateChange,
} from "./hue-bridge-client.js";

export type TargetKind = "room" | "zone" | "light" | "all";

export interface Target {
  kind: TargetKind;
  /** Light id for a light, group id otherwise ("0" for all lights). */
  id: string;
  name: string;
  lightIds: string[];
}

export interface Home {
  lights: HueLightsResponse;
  groups: HueGroupsResponse;
  scenes: HueScenesResponse;
}

export interface SetLightArgs {
  target?: unknown;
  kind?: unknown;
  on?: unknown;
  brightness?: unknown;
  brightness_delta?: unknown;
  color?: unknown;
}

export interface ActivateSceneArgs {
  scene?: unknown;
  room?: unknown;
}

const ALL_LIGHTS_GROUP = "0";
const MAX_BRI = 254;

// ---------------------------------------------------------------------------
// Names
// ---------------------------------------------------------------------------

/**
 * Lower case, "ё" as "е", punctuation and repeated spaces dropped, so that
 * "Гостиная", "гостиная " and "ГОСТИНАЯ." are one name.
 */
export function normalizeName(value: string): string {
  return value
    .normalize("NFKC")
    .toLocaleLowerCase("ru")
    .replace(/ё/g, "е")
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim();
}

const ALL_ALIASES = new Set(
  [
    "all",
    "all lights",
    "everything",
    "everywhere",
    "home",
    "house",
    "whole home",
    "whole house",
    "все",
    "всё",
    "везде",
    "весь свет",
    "весь дом",
    "дом",
    "все лампы",
    "все светильники",
  ].map(normalizeName)
);

const KIND_ORDER: TargetKind[] = ["room", "zone", "light"];

function listTargets(home: Home): Target[] {
  const targets: Target[] = [];
  for (const [id, group] of Object.entries(home.groups)) {
    const kind = groupKind(group);
    if (kind) targets.push({ kind, id, name: group.name, lightIds: group.lights ?? [] });
  }
  for (const [id, light] of Object.entries(home.lights)) {
    targets.push({ kind: "light", id, name: light.name, lightIds: [id] });
  }
  return targets.sort((a, b) => KIND_ORDER.indexOf(a.kind) - KIND_ORDER.indexOf(b.kind));
}

function groupKind(group: HueGroup): "room" | "zone" | null {
  if (group.type === "Room") return "room";
  if (group.type === "Zone") return "zone";
  return null;
}

function label(target: Target): string {
  return target.kind === "all" ? "all lights" : `${target.kind} "${target.name}"`;
}

function sameLights(a: Target, b: Target): boolean {
  if (a.lightIds.length !== b.lightIds.length) return false;
  const ids = new Set(a.lightIds);
  return b.lightIds.every((id) => ids.has(id));
}

function describeTargets(targets: Target[]): string {
  const parts: string[] = [];
  for (const kind of KIND_ORDER) {
    const names = targets.filter((target) => target.kind === kind).map((target) => target.name);
    if (names.length > 0) parts.push(`${kind}s: ${names.join(", ")}`);
  }
  return parts.join("; ");
}

/**
 * Finds the room, zone or light a name refers to. An exact match wins; without
 * one, a name that is part of exactly one target's name is accepted ("торшер"
 * for "Торшер у дивана"). Anything else throws with the choices.
 */
export function resolveTarget(home: Home, query: string, kinds?: TargetKind[]): Target {
  const wanted = normalizeName(query);
  if (!wanted) {
    throw new Error("The name is empty.");
  }

  const allowAll = !kinds || kinds.includes("all");
  const candidates = listTargets(home).filter((target) => !kinds || kinds.includes(target.kind));

  const pick = (matches: Target[]): Target | null => {
    if (matches.length === 0) return null;
    // A room that holds one lamp and that lamp may share a name: it is the
    // same set of lights either way, so there is nothing to ask about.
    if (matches.every((match) => sameLights(match, matches[0]))) return matches[0];
    throw new Error(
      `"${query}" fits more than one: ${matches.map(label).join(", ")}. ` +
        `Repeat with the full name` +
        (kinds && kinds.length === 1 ? "." : `, and with "kind" if a room, zone and light share it.`)
    );
  };

  const exact = pick(candidates.filter((target) => normalizeName(target.name) === wanted));
  if (exact) return exact;

  if (allowAll && ALL_ALIASES.has(wanted)) {
    return { kind: "all", id: ALL_LIGHTS_GROUP, name: "all lights", lightIds: Object.keys(home.lights) };
  }

  const partial = pick(candidates.filter((target) => normalizeName(target.name).includes(wanted)));
  if (partial) return partial;

  const what = kinds ? kinds.filter((kind) => kind !== "all").join(" or ") : "room, zone or light";
  const available = describeTargets(candidates);
  throw new Error(
    `No ${what} is called "${query}". ` + (available ? `Available ${available}.` : "The bridge has none.")
  );
}

// ---------------------------------------------------------------------------
// Colors
// ---------------------------------------------------------------------------

interface ColorDef {
  /** Name given in the tool schema and echoed in replies. */
  name: string;
  aliases: string[];
  xy: [number, number];
  /** Mired color temperature, for the whites. */
  ct?: number;
}

/** sRGB to CIE xy with the Wide RGB D65 matrix from the Hue developer guide. */
function rgbToXy(r: number, g: number, b: number): [number, number] {
  const linear = (channel: number) => {
    const c = channel / 255;
    return c > 0.04045 ? Math.pow((c + 0.055) / 1.055, 2.4) : c / 12.92;
  };
  const [lr, lg, lb] = [linear(r), linear(g), linear(b)];
  const x = lr * 0.664511 + lg * 0.154324 + lb * 0.162028;
  const y = lr * 0.283881 + lg * 0.668433 + lb * 0.047685;
  const z = lr * 0.000088 + lg * 0.07231 + lb * 0.986039;
  const sum = x + y + z;
  return [round4(x / sum), round4(y / sum)];
}

function round4(value: number): number {
  return Math.round(value * 10000) / 10000;
}

const COLORS: ColorDef[] = [
  { name: "red", aliases: ["красный"], xy: rgbToXy(255, 0, 0) },
  { name: "orange", aliases: ["оранжевый"], xy: rgbToXy(255, 120, 0) },
  { name: "yellow", aliases: ["желтый"], xy: rgbToXy(255, 220, 0) },
  { name: "lime", aliases: ["салатовый", "лаймовый"], xy: rgbToXy(160, 255, 0) },
  { name: "green", aliases: ["зеленый"], xy: rgbToXy(0, 255, 0) },
  { name: "turquoise", aliases: ["teal", "бирюзовый"], xy: rgbToXy(0, 255, 170) },
  { name: "cyan", aliases: ["aqua", "light blue", "голубой"], xy: rgbToXy(0, 200, 255) },
  { name: "blue", aliases: ["синий"], xy: rgbToXy(0, 0, 255) },
  { name: "purple", aliases: ["violet", "фиолетовый"], xy: rgbToXy(130, 0, 255) },
  { name: "lavender", aliases: ["lilac", "лавандовый", "сиреневый"], xy: rgbToXy(180, 130, 255) },
  { name: "magenta", aliases: ["fuchsia", "пурпурный", "малиновый"], xy: rgbToXy(255, 0, 200) },
  { name: "pink", aliases: ["розовый"], xy: rgbToXy(255, 90, 160) },
  // Whites go out as a color temperature; xy is the same white for lamps that
  // have color but no temperature control.
  {
    name: "warm white",
    aliases: ["warm", "warm_white", "теплый", "теплый белый", "теплый свет"],
    xy: [0.4599, 0.4106],
    ct: 370, // 2700 K
  },
  {
    name: "white",
    aliases: ["neutral", "neutral white", "neutral_white", "белый", "нейтральный", "нейтральный белый"],
    xy: [0.3804, 0.3767],
    ct: 250, // 4000 K
  },
  {
    name: "cool white",
    aliases: [
      "cool",
      "cold",
      "cold white",
      "cool_white",
      "daylight",
      "холодный",
      "холодный белый",
      "холодный свет",
      "дневной",
      "дневной свет",
    ],
    xy: [0.3127, 0.329],
    ct: 153, // 6500 K
  },
];

export const COLOR_NAMES = COLORS.map((color) => color.name);

function resolveColor(value: string): ColorDef {
  const wanted = normalizeName(value);
  const color = COLORS.find(
    (def) => normalizeName(def.name) === wanted || def.aliases.some((alias) => normalizeName(alias) === wanted)
  );
  if (!color) {
    throw new Error(`Unknown color "${value}". Use one of: ${COLOR_NAMES.join(", ")}.`);
  }
  return color;
}

// ---------------------------------------------------------------------------
// Reading the bridge
// ---------------------------------------------------------------------------

export async function loadHome(client: HueBridgeClient, withScenes: boolean): Promise<Home> {
  const [lights, groups, scenes] = await Promise.all([
    client.listLights(),
    client.listGroups(),
    withScenes ? client.listScenes() : Promise.resolve({} as HueScenesResponse),
  ]);
  return { lights, groups, scenes };
}

function percent(bri: number): number {
  return Math.min(100, Math.max(1, Math.round((bri / MAX_BRI) * 100)));
}

function lightState(light: HueLight): string {
  if (!light.state.reachable) return "unreachable";
  if (!light.state.on) return "off";
  return light.state.bri === undefined ? "on" : `${percent(light.state.bri)}%`;
}

/** "on", "partly on", "off", or "unreachable" when no lamp answers. */
function groupState(lights: HueLight[]): string {
  const reachable = lights.filter((light) => light.state.reachable);
  if (lights.length === 0) return "empty";
  if (reachable.length === 0) return "unreachable";
  const on = reachable.filter((light) => light.state.on).length;
  if (on === 0) return "off";
  return on === reachable.length ? "on" : "partly on";
}

/**
 * A scene without a group that the bridge may recycle is an app's scratch
 * copy, not one the person made: it is neither listed nor matched by name.
 */
function isOwnScene(scene: HueScene): boolean {
  return scene.group !== undefined || scene.recycle === false;
}

function uniqueNames(names: string[]): string[] {
  const seen = new Set<string>();
  return names.filter((name) => {
    const key = normalizeName(name);
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

/**
 * The home as short text for a model's prompt: one line per room and zone.
 * Rooms carry each lamp's state; zones repeat lamps that rooms already show,
 * so they list names only.
 */
export function formatHome(home: Home): string {
  const scenesByGroup = new Map<string, string[]>();
  const looseScenes: string[] = [];
  for (const scene of Object.values(home.scenes)) {
    if (!isOwnScene(scene)) continue;
    if (scene.group !== undefined) {
      scenesByGroup.set(scene.group, [...(scenesByGroup.get(scene.group) ?? []), scene.name]);
    } else {
      looseScenes.push(scene.name);
    }
  }

  const rooms: string[] = [];
  const zones: string[] = [];
  const inRoom = new Set<string>();

  for (const [id, group] of Object.entries(home.groups)) {
    const kind = groupKind(group);
    if (!kind) continue;

    const members = (group.lights ?? [])
      .map((lightId) => home.lights[lightId])
      .filter((light): light is HueLight => light !== undefined);
    const state = groupState(members);
    const showStates = kind === "room" && (state === "on" || state === "partly on");
    const hasUnreachable = members.some((light) => !light.state.reachable);

    const lamps = members.map((light) => {
      if (showStates) return `${light.name} ${lightState(light)}`;
      // In a room that is off, only a lamp that does not answer is worth a word.
      return kind === "room" && hasUnreachable && !light.state.reachable ? `${light.name} unreachable` : light.name;
    });

    const scenes = uniqueNames(scenesByGroup.get(id) ?? []);
    let line = `- ${group.name} [${state}]`;
    if (lamps.length > 0) line += `: ${lamps.join(", ")}`;
    if (scenes.length > 0) line += `. Scenes: ${scenes.join(", ")}`;

    if (kind === "room") {
      rooms.push(line);
      for (const lightId of group.lights ?? []) inRoom.add(lightId);
    } else {
      zones.push(line);
    }
  }

  const loose = Object.entries(home.lights)
    .filter(([id]) => !inRoom.has(id))
    .map(([, light]) => `${light.name} ${lightState(light)}`);

  const sections: string[] = [];
  if (rooms.length > 0) sections.push(`Rooms:\n${rooms.join("\n")}`);
  if (zones.length > 0) sections.push(`Zones:\n${zones.join("\n")}`);
  if (loose.length > 0) sections.push(`Lights without a room: ${loose.join(", ")}`);
  if (looseScenes.length > 0) sections.push(`Scenes without a room: ${uniqueNames(looseScenes).join(", ")}`);

  return sections.length > 0 ? sections.join("\n") : "The bridge has no lights, rooms or zones.";
}

export async function getHome(client: HueBridgeClient): Promise<string> {
  return formatHome(await loadHome(client, true));
}

// ---------------------------------------------------------------------------
// set_light
// ---------------------------------------------------------------------------

function optionalBoolean(value: unknown, name: string): boolean | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "boolean") throw new Error(`${name} must be true or false.`);
  return value;
}

function optionalNumber(value: unknown, name: string, min: number, max: number): number | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "number" || !Number.isFinite(value) || value < min || value > max) {
    throw new Error(`${name} must be a number from ${min} to ${max}.`);
  }
  return value;
}

function optionalString(value: unknown, name: string): string | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "string" || !value.trim()) throw new Error(`${name} must be a non-empty string.`);
  return value;
}

function parseKind(value: unknown): TargetKind[] | undefined {
  const kind = optionalString(value, "kind");
  if (kind === undefined) return undefined;
  const normalized = kind.toLowerCase();
  if (normalized !== "room" && normalized !== "zone" && normalized !== "light") {
    throw new Error(`kind must be "room", "zone" or "light".`);
  }
  return [normalized];
}

export async function setLight(client: HueBridgeClient, args: SetLightArgs): Promise<string> {
  const targetName = optionalString(args.target, "target");
  if (targetName === undefined) throw new Error("target is required.");

  const on = optionalBoolean(args.on, "on");
  const brightness = optionalNumber(args.brightness, "brightness", 0, 100);
  const delta = optionalNumber(args.brightness_delta, "brightness_delta", -100, 100);
  const colorName = optionalString(args.color, "color");
  const kinds = parseKind(args.kind);

  if (on === undefined && brightness === undefined && delta === undefined && colorName === undefined) {
    throw new Error("Nothing to change: give on, brightness, brightness_delta or color.");
  }
  if (brightness !== undefined && delta !== undefined) {
    throw new Error("Give brightness or brightness_delta, not both.");
  }
  if (delta === 0) {
    throw new Error("brightness_delta is 0, which changes nothing.");
  }
  // Brightness 0 means off: the bridge's lowest level still glows.
  const turnOff = on === false || brightness === 0;
  if (turnOff && (on === true || (brightness ?? 0) > 0 || delta !== undefined || colorName !== undefined)) {
    throw new Error("Turning off cannot be combined with brightness or color in one call.");
  }
  const color = colorName === undefined ? undefined : resolveColor(colorName);

  const home = await loadHome(client, false);
  const target = resolveTarget(home, targetName, kinds);
  const lights = target.lightIds
    .map((id) => home.lights[id])
    .filter((light): light is HueLight => light !== undefined);

  const state: HueStateChange = {};
  const done: string[] = [];

  if (turnOff) {
    state.on = false;
    done.push("off");
  } else {
    const anyOn = lights.some((light) => light.state.on);

    if (delta !== undefined && on !== true && !anyOn) {
      throw new Error(`${capitalize(label(target))} is off, so there is no brightness to change. Turn it on first.`);
    }
    // An absolute brightness or a color is a request to see it, so it turns
    // the lamp on; a relative change is not.
    if (on === true || brightness !== undefined || color !== undefined) {
      state.on = true;
      done.push("on");
    }
    if (brightness !== undefined) {
      state.bri = Math.max(1, Math.round((brightness / 100) * MAX_BRI));
      done.push(`brightness ${Math.round(brightness)}%`);
    }
    if (delta !== undefined) {
      state.bri_inc = Math.round((delta / 100) * MAX_BRI) || Math.sign(delta);
      done.push(`brightness ${delta > 0 ? "+" : ""}${Math.round(delta)}%`);
    }
    if (color !== undefined) {
      const hasCt = lights.some((light) => light.state.ct !== undefined);
      const hasXy = lights.some((light) => light.state.xy !== undefined);
      if (color.ct !== undefined && hasCt) {
        state.ct = color.ct;
      } else if (hasXy) {
        state.xy = color.xy;
      } else {
        throw new Error(
          `${capitalize(label(target))} cannot show ${color.name}: ` +
            (color.ct !== undefined ? "no lamp there has adjustable white or color." : "no lamp there has color.")
        );
      }
      done.push(color.name);
    }
  }

  if (target.kind === "light") {
    await client.changeLight(target.id, state);
  } else {
    await client.changeGroup(target.id, state);
  }

  let reply = `OK: ${label(target)} — ${done.join(", ")}.`;

  // The bridge reports success for a lamp that has no power, so say it.
  const unreachable = lights.filter((light) => !light.state.reachable).map((light) => light.name);
  if (unreachable.length > 0 && unreachable.length === lights.length) {
    reply += ` But ${lights.length === 1 ? "it does" : "none of its lamps"} not answer the bridge (no power?).`;
  } else if (unreachable.length > 0) {
    reply +=
      unreachable.length <= 3
        ? ` Not answering the bridge: ${unreachable.join(", ")}.`
        : ` ${unreachable.length} lamps there do not answer the bridge.`;
  }

  return reply;
}

function capitalize(value: string): string {
  return value.charAt(0).toUpperCase() + value.slice(1);
}

// ---------------------------------------------------------------------------
// activate_scene
// ---------------------------------------------------------------------------

interface SceneEntry {
  id: string;
  name: string;
  group?: string;
  lastupdated: string;
}

export async function activateScene(client: HueBridgeClient, args: ActivateSceneArgs): Promise<string> {
  const sceneName = optionalString(args.scene, "scene");
  if (sceneName === undefined) throw new Error("scene is required.");
  const roomName = optionalString(args.room, "room");

  const home = await loadHome(client, true);
  const room = roomName === undefined ? undefined : resolveTarget(home, roomName, ["room", "zone"]);

  const groupName = (groupId: string | undefined): string | undefined =>
    groupId === undefined ? undefined : home.groups[groupId]?.name;

  let scenes: SceneEntry[] = Object.entries(home.scenes)
    .filter(([, scene]) => isOwnScene(scene))
    .map(([id, scene]) => ({
      id,
      name: scene.name,
      group: scene.group,
      lastupdated: scene.lastupdated ?? "",
    }));
  if (room) {
    scenes = scenes.filter((scene) => scene.group === room.id);
  }

  const wanted = normalizeName(sceneName);
  let matches = scenes.filter((scene) => normalizeName(scene.name) === wanted);
  if (matches.length === 0) {
    matches = scenes.filter((scene) => normalizeName(scene.name).includes(wanted));
  }

  const where = room ? ` in ${label(room)}` : "";

  if (matches.length === 0) {
    const available = room
      ? uniqueNames(scenes.map((scene) => scene.name)).join(", ")
      : describeScenes(scenes, groupName);
    throw new Error(
      `No scene is called "${sceneName}"${where}. ` + (available ? `Available: ${available}.` : "There are none.")
    );
  }

  // Scenes that differ in name or in room are a real choice. Two with one
  // name in one room cannot be told apart by the caller, so the newer is used.
  const distinct = new Map<string, SceneEntry>();
  for (const scene of matches) {
    const key = `${scene.group ?? ""}\u0000${normalizeName(scene.name)}`;
    const known = distinct.get(key);
    if (!known || scene.lastupdated > known.lastupdated) distinct.set(key, scene);
  }

  if (distinct.size > 1) {
    const options = [...distinct.values()].map((scene) => {
      const group = groupName(scene.group);
      return group ? `"${scene.name}" in "${group}"` : `"${scene.name}"`;
    });
    const sameName = new Set([...distinct.values()].map((scene) => normalizeName(scene.name))).size === 1;
    throw new Error(
      `"${sceneName}" fits more than one scene${where}: ${options.join(", ")}. ` +
        (sameName && !room ? `Repeat with "room".` : "Repeat with the full scene name.")
    );
  }

  const scene = [...distinct.values()][0];
  await client.changeGroup(scene.group ?? ALL_LIGHTS_GROUP, { scene: scene.id });

  const group = groupName(scene.group);
  return `OK: scene "${scene.name}"${group ? ` in "${group}"` : ""} is on.`;
}

function describeScenes(scenes: SceneEntry[], groupName: (id: string | undefined) => string | undefined): string {
  const byGroup = new Map<string, string[]>();
  for (const scene of scenes) {
    const group = groupName(scene.group) ?? "no room";
    byGroup.set(group, [...(byGroup.get(group) ?? []), scene.name]);
  }
  return [...byGroup.entries()].map(([group, names]) => `${group}: ${uniqueNames(names).join(", ")}`).join("; ");
}
