import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import {
  CallToolRequestSchema,
  ListToolsRequestSchema,
} from "@modelcontextprotocol/sdk/types.js";
import { HueBridgeClient, DEFAULT_HUE_TIMEOUT_MS } from "./hue-bridge-client.js";
import { getHome, setLight, activateScene, SetLightArgs, ActivateSceneArgs } from "./home.js";
import { ConfigManager } from "./config.js";
import { BridgeDiscovery } from "./bridge-discovery.js";
import { Logger } from "./logger.js";
import {
  TOOLS_SETUP,
  TOOLS_CONTROL,
  TOOLS_ALL,
} from "./tools.js";

/**
 * "stdio" serves one local client and includes bridge setup. "http" serves the
 * network: no setup tools, and the bridge must already be configured.
 */
export type ServerMode = "stdio" | "http";

const WARM_UP_TIMEOUT_MS = 30000;

const NOT_CONFIGURED = "Bridge not configured. Run discover_bridge and complete_bridge_setup first.";

function hueTimeoutMs(): number {
  const value = Number(process.env.HUE_TIMEOUT_MS);
  return Number.isFinite(value) && value > 0 ? value : DEFAULT_HUE_TIMEOUT_MS;
}

// Helper function to format MCP responses
function createMCPResponse(data: string | object, isError: boolean = false) {
  const isString = typeof data === 'string';
  
  return {
    content: [
      isString 
        ? { type: "text" as const, text: data }
        : { type: "text" as const, text: JSON.stringify(data, null, 2) }
    ],
    ...(isError && { isError: true }),
  };
}

interface SetLightStateArgs {
  light_id: string;
  on?: boolean;
  brightness?: number;
  hue?: number;
  saturation?: number;
}

interface UpdateZoneArgs {
  zone_id: string;
  on?: boolean;
  brightness?: number;
  hue?: number;
  saturation?: number;
}

interface UpdateRoomArgs {
  room_id: string;
  on?: boolean;
  brightness?: number;
  hue?: number;
  saturation?: number;
}

interface CompleteBridgeSetupArgs {
  bridge_ip: string;
}

export class HueMCPServer {
  private server: Server | null = null;
  private configManager: ConfigManager;
  private bridgeClient: HueBridgeClient | null = null;
  private bridgeDiscovery: BridgeDiscovery;
  private logger = Logger.getInstance();
  /** Settles when the warm-up request is over; resolved if there was none. */
  private warm: Promise<void> = Promise.resolve();

  constructor(private mode: ServerMode = "stdio") {
    this.configManager = new ConfigManager();
    this.bridgeDiscovery = new BridgeDiscovery(this.configManager);

    // Enable logging for MCP server
    this.logger.enable();
  }

  async initialize(): Promise<void> {
    const config = await this.configManager.load();
    if (config) {
      this.bridgeClient = new HueBridgeClient(config.bridgeIp, config.apiKey, hueTimeoutMs());
    }
  }

  isConfigured(): boolean {
    return this.configManager.isConfigured();
  }

  /**
   * Makes the process's first request to the bridge, with a timeout of its
   * own. On a small board that first request takes several seconds (measured
   * 6-8 s on a Raspberry Pi Zero W), longer than the timeout of a tool call,
   * so without this the first call after every start failed while the bridge
   * was fine. Tool calls that arrive meanwhile wait for it instead of racing
   * it. Resolves to the number of lights, which doubles as a start-up check of
   * the address and the key.
   */
  warmUp(timeoutMs: number = WARM_UP_TIMEOUT_MS): Promise<number> {
    const config = this.configManager.getConfig();
    if (!config) {
      return Promise.reject(new Error(NOT_CONFIGURED));
    }

    const request = new HueBridgeClient(config.bridgeIp, config.apiKey, timeoutMs)
      .listLights()
      .then((lights) => Object.keys(lights).length);

    // Whether it worked or not, the calls go on afterwards and report for
    // themselves.
    this.warm = request.then(
      () => undefined,
      () => undefined
    );
    return request;
  }

  /**
   * A protocol server with the tool handlers attached. Stdio keeps one for the
   * life of the process; stateless HTTP makes one per request.
   */
  createServer(): Server {
    const server = new Server(
      {
        name: "huemcp",
        version: "0.1.0",
      },
      {
        capabilities: {
          tools: {},
        },
      }
    );

    server.onerror = (error) => {
      this.logger.error("MCP Server error", { error: String(error) });
    };

    this.setupHandlers(server);
    return server;
  }

  private requireBridge(): HueBridgeClient {
    if (!this.bridgeClient) {
      throw new Error(NOT_CONFIGURED);
    }
    return this.bridgeClient;
  }

  setupHandlers(server: Server): void {
    // List available tools - dynamic based on configuration
    server.setRequestHandler(ListToolsRequestSchema, async () => {
      if (this.mode === "http") {
        return {
          tools: TOOLS_CONTROL
        };
      }
      if (!this.configManager.isConfigured()) {
        // No config - only discovery tools available
        return {
          tools: TOOLS_SETUP
        };
      }
      // Config exists - show all tools
      return {
        tools: TOOLS_ALL
      };
    });

    // Handle tool calls
    server.setRequestHandler(CallToolRequestSchema, async (request) => {
      const { name, arguments: args } = request.params;
      await this.warm;
      const started = Date.now();

      try {
        if (this.mode === "http" && TOOLS_SETUP.some((tool) => tool.name === name)) {
          throw new Error(`Unknown tool: ${name}`);
        }

        switch (name) {
          case "discover_bridge": {
            return await this.handleDiscoverBridge();
          }
          case "complete_bridge_setup": {
            const { bridge_ip } = args as unknown as CompleteBridgeSetupArgs;
            
            if (!bridge_ip) {
              throw new Error("bridge_ip is required");
            }
            
            return await this.handleCompleteBridgeSetup(bridge_ip);
          }
          case "list_lights": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const lights = await this.bridgeClient.listLights();
            return createMCPResponse(lights);
          }
          case "set_light_state": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const { light_id, on, brightness, hue, saturation } = args as unknown as SetLightStateArgs;
            
            if (!light_id) {
              throw new Error("light_id is required");
            }

            await this.bridgeClient.setLightState(light_id, {
              on,
              brightness,
              hue,
              saturation,
            });
            
            return createMCPResponse(`✅ Light ${light_id} updated successfully`);
          }
          case "list_zones": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const zones = await this.bridgeClient.listZones();
            return createMCPResponse(zones);
          }
          case "update_zone": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const { zone_id, on, brightness, hue, saturation } = args as unknown as UpdateZoneArgs;
            
            if (!zone_id) {
              throw new Error("zone_id is required");
            }

            await this.bridgeClient.updateZone(zone_id, {
              on,
              brightness,
              hue,
              saturation,
            });
            
            return createMCPResponse(`✅ Zone ${zone_id} updated successfully`);
          }
          case "list_rooms": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const rooms = await this.bridgeClient.listRooms();
            return createMCPResponse(rooms);
          }
          case "update_room": {
            if (!this.bridgeClient) {
              throw new Error("Bridge not configured. Run discover_bridge and complete_bridge_setup first.");
            }
            const { room_id, on, brightness, hue, saturation } = args as unknown as UpdateRoomArgs;
            
            if (!room_id) {
              throw new Error("room_id is required");
            }

            await this.bridgeClient.updateRoom(room_id, {
              on,
              brightness,
              hue,
              saturation,
            });
            
            return createMCPResponse(`✅ Room ${room_id} updated successfully`);
          }
          case "get_home": {
            return createMCPResponse(await getHome(this.requireBridge()));
          }
          case "set_light": {
            return createMCPResponse(await setLight(this.requireBridge(), (args ?? {}) as SetLightArgs));
          }
          case "activate_scene": {
            return createMCPResponse(await activateScene(this.requireBridge(), (args ?? {}) as ActivateSceneArgs));
          }
          default:
            throw new Error(`Unknown tool: ${name}`);
        }
      } catch (error) {
        const errorMessage = error instanceof Error ? error.message : String(error);
        this.logger.error("Tool execution error", { tool: name, error: errorMessage });
        return createMCPResponse(`Error: ${errorMessage}`, true);
      } finally {
        // For the service log. The stdio server logs to a file that nothing
        // rotates, so there only errors are written.
        if (this.mode === "http") {
          this.logger.info("Tool call", { tool: name, ms: Date.now() - started });
        }
      }
    });
  }

  async handleDiscoverBridge() {
    const result = await this.bridgeDiscovery.discover();
    
    if (result.success && result.bridgeIp) {
      return createMCPResponse(
        `✅ Found Hue Bridge at IP: ${result.bridgeIp}\n\n` +
        `⚠️ IMPORTANT: Please press the physical LINK BUTTON on your Hue Bridge now!\n` +
        `Then call complete_bridge_setup with bridge_ip="${result.bridgeIp}" within 30 seconds.`
      );
    }
    
    return createMCPResponse(`❌ ${result.message}`, true);
  }

  async handleCompleteBridgeSetup(bridgeIp: string) {
    const configResult = await this.bridgeDiscovery.configure(bridgeIp);
    
    if (!configResult.success || !configResult.apiKey) {
      return createMCPResponse(`❌ ${configResult.message}`, true);
    }

    // Save configuration
    const configPath = await this.configManager.save({
      bridgeIp: bridgeIp,
      apiKey: configResult.apiKey,
    });

    // Reinitialize bridge client with new config
    this.bridgeClient = new HueBridgeClient(bridgeIp, configResult.apiKey, hueTimeoutMs());
    
    // Notify client that tools list has changed
    await this.server?.notification({
      method: "notifications/tools/list_changed",
      params: {}
    });
    
    // Truncate API key for security (show first 3 and last 3 chars)
    const truncatedKey = configResult.apiKey.length > 6 
      ? `${configResult.apiKey.slice(0, 3)}...${configResult.apiKey.slice(-3)}`
      : '***';
    
    return createMCPResponse(
      `✅ Bridge configured successfully!\n\n` +
      `Bridge IP: ${bridgeIp}\n` +
      `API Key: ${truncatedKey}\n` +
      `Config saved to: ${configPath}\n\n` +
      `You can now use list_lights and set_light_state tools.`
    );
  }

  async run(): Promise<void> {
    await this.initialize();
    const server = this.createServer();
    this.server = server;

    process.on("SIGINT", async () => {
      this.logger.info("Server shutting down");
      await server.close();
      process.exit(0);
    });

    const transport = new StdioServerTransport();
    await server.connect(transport);
    
    const configured = this.configManager.isConfigured();
    this.logger.info("Hue MCP server started", { configured });
  }
}

