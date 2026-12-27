export interface HueLight {
  name: string;
  type: string;
  modelid: string;
  state: {
    on: boolean;
    bri?: number;
    hue?: number;
    sat?: number;
    effect?: string;
    xy?: number[];
    ct?: number;
    alert?: string;
    colormode?: string;
    mode?: string;
    reachable: boolean;
  };
  capabilities?: {
    control?: {
      mindimlevel?: number;
      maxlumen?: number;
      colorgamuttype?: string;
      ct?: {
        min: number;
        max: number;
      };
    };
  };
}

export interface HueLightsResponse {
  [key: string]: HueLight;
}

export interface HueGroup {
  name: string;
  type: string;
  class?: string;
  lights: string[];
  state?: {
    all_on: boolean;
    any_on: boolean;
  };
}

export interface HueGroupsResponse {
  [key: string]: HueGroup;
}

export interface HueScene {
  name: string;
  /** "GroupScene" belongs to a room or zone, "LightScene" is a bare list of lights. */
  type?: string;
  /** Group id, present on a GroupScene. */
  group?: string;
  lights?: string[];
  recycle?: boolean;
  lastupdated?: string | null;
}

export interface HueScenesResponse {
  [key: string]: HueScene;
}

/** Body of `PUT /lights/<id>/state` and `PUT /groups/<id>/action`. */
export interface HueStateChange {
  on?: boolean;
  bri?: number;
  hue?: number;
  sat?: number;
  xy?: [number, number];
  ct?: number;
  bri_inc?: number;
  scene?: string;
}

export interface SetLightStateParams {
  on?: boolean;
  brightness?: number;
  hue?: number;
  saturation?: number;
}

export interface UpdateZoneParams {
  on?: boolean;
  brightness?: number;
  hue?: number;
  saturation?: number;
}

interface HueResultItem {
  success?: Record<string, unknown> | string;
  error?: { type?: number; address?: string; description?: string };
}

export const DEFAULT_HUE_TIMEOUT_MS = 5000;

export class HueBridgeClient {
  constructor(
    private bridgeIp: string,
    private apiKey: string,
    private timeoutMs: number = DEFAULT_HUE_TIMEOUT_MS
  ) {}

  /**
   * One request to the bridge. Fails on a timeout, on an unreachable bridge and
   * on a reply that is not JSON. The API key is part of the URL, so no error
   * built here quotes the URL.
   */
  private async request(path: string, method: "GET" | "PUT", body?: unknown): Promise<unknown> {
    const url = `http://${this.bridgeIp}/api/${this.apiKey}${path}`;

    try {
      const response = await fetch(url, {
        method,
        ...(body !== undefined && {
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }),
        // Covers the whole exchange, the body included: a bridge that accepts
        // the connection and then stalls must not hang the tool call.
        signal: AbortSignal.timeout(this.timeoutMs),
      });

      try {
        return await response.json();
      } catch (error) {
        if (!(error instanceof SyntaxError)) throw error;
        throw new Error(`Hue Bridge sent a reply that is not JSON (HTTP ${response.status})`);
      }
    } catch (error) {
      if (isTimeout(error)) {
        throw new Error(`Hue Bridge at ${this.bridgeIp} did not answer within ${this.timeoutMs} ms`);
      }
      if (error instanceof TypeError) {
        const cause = (error as { cause?: { code?: string; message?: string } }).cause;
        const reason = cause?.code ?? cause?.message ?? error.message;
        throw new Error(`Cannot reach Hue Bridge at ${this.bridgeIp}: ${reason}`);
      }
      throw error;
    }
  }

  private async get<T>(path: string): Promise<T> {
    const data = await this.request(path, "GET");

    // A failed GET comes back as an array of errors in place of the resource.
    if (Array.isArray(data)) {
      const errors = (data as HueResultItem[]).filter((item) => item?.error);
      if (errors.length > 0) {
        throw new Error(errors.map((item) => describeError(item)).join("; "));
      }
    }

    return data as T;
  }

  /**
   * The bridge answers a PUT with one element per parameter, each a success or
   * an error, so every element is checked: a call that changed `on` and
   * refused `bri` is a failure, and the message says which part went through.
   */
  private async put(path: string, body: HueStateChange): Promise<void> {
    const data = await this.request(path, "PUT", body);

    if (!Array.isArray(data)) {
      throw new Error("Hue Bridge sent an unexpected reply to a state change");
    }

    const items = data as HueResultItem[];
    const errors = items.filter((item) => item?.error);
    if (errors.length === 0) return;

    const failed = errors.map((item) => describeError(item)).join("; ");
    const applied = items
      .filter((item) => item?.success)
      .flatMap((item) => (typeof item.success === "object" ? Object.keys(item.success) : []))
      .map((address) => address.split("/").pop());

    if (applied.length === 0) {
      throw new Error(failed);
    }
    throw new Error(`Only partly applied. Changed: ${applied.join(", ")}. Failed: ${failed}`);
  }

  async listLights(): Promise<HueLightsResponse> {
    return this.get<HueLightsResponse>("/lights");
  }

  /** Every group: rooms, zones and the other group types the bridge keeps. */
  async listGroups(): Promise<HueGroupsResponse> {
    return this.get<HueGroupsResponse>("/groups");
  }

  async listScenes(): Promise<HueScenesResponse> {
    return this.get<HueScenesResponse>("/scenes");
  }

  async listZones(): Promise<HueGroupsResponse> {
    return filterGroups(await this.listGroups(), "Zone");
  }

  async listRooms(): Promise<HueGroupsResponse> {
    return filterGroups(await this.listGroups(), "Room");
  }

  async changeLight(lightId: string, state: HueStateChange): Promise<void> {
    await this.put(`/lights/${encodeURIComponent(lightId)}/state`, state);
  }

  /** Group "0" is the bridge's built-in group of all lights. */
  async changeGroup(groupId: string, action: HueStateChange): Promise<void> {
    await this.put(`/groups/${encodeURIComponent(groupId)}/action`, action);
  }

  async setLightState(lightId: string, params: SetLightStateParams): Promise<void> {
    await this.changeLight(lightId, toStateChange(params));
  }

  async updateZone(zoneId: string, params: UpdateZoneParams): Promise<void> {
    await this.changeGroup(zoneId, toStateChange(params));
  }

  async updateRoom(roomId: string, params: UpdateZoneParams): Promise<void> {
    await this.changeGroup(roomId, toStateChange(params));
  }
}

function isTimeout(error: unknown): boolean {
  return error instanceof Error && (error.name === "TimeoutError" || error.name === "AbortError");
}

function describeError(item: HueResultItem): string {
  return item.error?.description ?? "unknown Hue Bridge error";
}

function filterGroups(groups: HueGroupsResponse, type: string): HueGroupsResponse {
  const result: HueGroupsResponse = {};
  for (const [id, group] of Object.entries(groups)) {
    if (group.type === type) {
      result[id] = group;
    }
  }
  return result;
}

function toStateChange(params: SetLightStateParams): HueStateChange {
  const state: HueStateChange = {};
  if (params.on !== undefined) state.on = params.on;
  if (params.brightness !== undefined) state.bri = params.brightness;
  if (params.hue !== undefined) state.hue = params.hue;
  if (params.saturation !== undefined) state.sat = params.saturation;
  return state;
}
