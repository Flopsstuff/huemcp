// A stand-in for the Hue Bridge v1 API, enough for the tests: it serves a fixed
// home, records every PUT and answers the way the bridge does, with one
// success element per parameter.

import { createServer } from "node:http";
import { AddressInfo } from "node:net";

export const API_KEY = "test-api-key-0123456789";

interface FakeLightState {
  on: boolean;
  bri?: number;
  xy?: number[];
  ct?: number;
  reachable?: boolean;
}

export interface FakeCall {
  path: string;
  body: Record<string, unknown>;
}

export interface FakeBridge {
  home: ReturnType<typeof makeHome>;
  /** Every PUT received. */
  calls: FakeCall[];
  /** When true, requests are accepted and never answered. */
  hang: boolean;
  /** Delay of the next request only, in ms: a board whose first request is slow. */
  slowNextMs: number;
  /** Optional reply to a PUT, to answer it with errors. */
  respond: ((path: string, body: Record<string, unknown>) => unknown[] | undefined) | null;
  /** "host:port", usable as the bridge IP. */
  address: string;
  close: () => Promise<void>;
}

const light = (name: string, state: FakeLightState) => ({
  name,
  type: "Extended color light",
  modelid: "TEST",
  state: { reachable: true, ...state },
});

export function makeHome() {
  return {
    lights: {
      1: light("Торшер", { on: true, bri: 152, xy: [0.4, 0.4], ct: 300 }),
      2: light("Потолок", { on: false, bri: 254, ct: 366 }),
      3: light("Лента", { on: true, bri: 254, xy: [0.3, 0.3] }),
      4: light("Ночник", { on: false, bri: 1, reachable: false }),
      5: light("Спальня", { on: false, bri: 200, xy: [0.4, 0.4], ct: 300 }),
      6: light("Кабинет", { on: true, bri: 127, xy: [0.4, 0.4], ct: 300 }),
      7: light("Гирлянда", { on: false }),
    },
    groups: {
      1: { name: "Гостиная", type: "Room", class: "Living room", lights: ["1", "2", "3"] },
      2: { name: "Спальня", type: "Room", class: "Bedroom", lights: ["4", "5"] },
      3: { name: "Кабинет", type: "Room", class: "Office", lights: ["6"] },
      4: { name: "Первый этаж", type: "Zone", class: "Downstairs", lights: ["1", "2", "3", "6"] },
      5: { name: "TV area", type: "Entertainment", class: "TV", lights: ["1"] },
    },
    scenes: {
      a1: { name: "Отдых", type: "GroupScene", group: "1", lights: ["1", "2", "3"], recycle: false, lastupdated: "2026-01-01T10:00:00" },
      a2: { name: "Яркий", type: "GroupScene", group: "1", lights: ["1", "2", "3"], recycle: false, lastupdated: "2026-01-01T10:00:00" },
      a3: { name: "Яркий", type: "GroupScene", group: "1", lights: ["1", "2", "3"], recycle: false, lastupdated: "2026-06-01T10:00:00" },
      b1: { name: "Отдых", type: "GroupScene", group: "2", lights: ["4", "5"], recycle: false, lastupdated: "2026-01-01T10:00:00" },
      z1: { name: "Вечер", type: "GroupScene", group: "4", lights: ["1", "2", "3", "6"], recycle: false, lastupdated: "2026-01-01T10:00:00" },
      l1: { name: "Old scene", type: "LightScene", lights: ["1"], recycle: true, lastupdated: "2020-01-01T10:00:00" },
      l2: { name: "Кино", type: "LightScene", lights: ["1", "3"], recycle: false, lastupdated: "2026-01-01T10:00:00" },
    },
  };
}

export async function startFakeBridge(): Promise<FakeBridge> {
  const bridge: FakeBridge = {
    home: makeHome(),
    calls: [],
    hang: false,
    slowNextMs: 0,
    respond: null,
    address: "",
    close: async () => {},
  };

  const server = createServer((req, res) => {
    if (bridge.hang) return;

    const delay = bridge.slowNextMs;
    bridge.slowNextMs = 0;

    let raw = "";
    req.on("data", (chunk) => (raw += chunk));
    req.on("end", () => {
      const send = (body: unknown) => {
        setTimeout(() => {
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(JSON.stringify(body));
        }, delay);
      };

      const prefix = `/api/${API_KEY}`;
      const url = req.url ?? "";
      if (!url.startsWith(`${prefix}/`)) {
        send([{ error: { type: 1, address: "/", description: "unauthorized user" } }]);
        return;
      }
      const path = url.slice(prefix.length);

      if (req.method === "GET") {
        const resource = (bridge.home as Record<string, unknown>)[path.slice(1)];
        if (resource) send(resource);
        else send([{ error: { type: 3, address: path, description: `resource, ${path}, not available` } }]);
        return;
      }

      const body = JSON.parse(raw || "{}") as Record<string, unknown>;
      bridge.calls.push({ path, body });
      const custom = bridge.respond?.(path, body);
      send(custom ?? Object.entries(body).map(([key, value]) => ({ success: { [`${path}/${key}`]: value } })));
    });
  });

  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  bridge.address = `127.0.0.1:${(server.address() as AddressInfo).port}`;
  bridge.close = () =>
    new Promise<void>((resolve) => {
      server.closeAllConnections();
      server.close(() => resolve());
    });
  return bridge;
}
