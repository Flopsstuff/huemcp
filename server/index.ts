#!/usr/bin/env node

import dotenv from "dotenv";
import { HueMCPServer } from "./server.js";
import { ConfigManager } from "./config.js";
import { BridgeDiscovery } from "./bridge-discovery.js";
import { Logger } from "./logger.js";
import { resolveHttpOptions, startHttpServer, MCP_PATH } from "./http-server.js";

// Load .env file only in development mode
if (process.env.NODE_ENV === 'development') {
  dotenv.config();
}

// Smart launcher - check command line arguments
const args = process.argv.slice(2);

async function runSetup() {
  console.log("🔧 Starting Hue Bridge setup...\n");
  
  // Enable logging for CLI mode
  const logger = Logger.getInstance();
  logger.enable();
  
  const configManager = new ConfigManager();
  const discovery = new BridgeDiscovery(configManager);
  discovery.setCliMode(true); // Enable console output for CLI
  
  const result = await discovery.discoverAndConfigure();
  
  if (result.success) {
    console.log("\n✅ Setup completed successfully!");
    console.log("You can now start the server with: huemcp start");
  } else {
    console.error("\n❌ Setup failed:", result.message);
    process.exit(1);
  }
}

async function runServe(argv: string[]) {
  // Checked first: without a token nothing else is worth starting.
  const options = resolveHttpOptions(argv, process.env);

  const logger = Logger.getInstance();
  logger.enable();
  logger.useStderr();

  const app = new HueMCPServer("http");
  await app.initialize();

  if (!app.isConfigured()) {
    // The setup tools are not served over HTTP, so an unconfigured server
    // could do nothing at all.
    throw new Error(
      "Hue Bridge is not configured. Run `huemcp setup`, or set HUE_BRIDGE_IP and HUE_API_KEY, then start again."
    );
  }

  // Started before the port opens, so that no tool call can get ahead of it.
  const warmUpStarted = Date.now();
  app.warmUp().then(
    (lights) => logger.info("Hue Bridge answered", { lights, ms: Date.now() - warmUpStarted }),
    (error) =>
      logger.warn("Hue Bridge did not answer at start", {
        error: error instanceof Error ? error.message : String(error),
      })
  );

  const httpServer = await startHttpServer(app, options);
  const shutdown = () => {
    logger.info("Server shutting down");
    httpServer.close(() => process.exit(0));
    // Idle keep-alive connections would hold the close back.
    httpServer.closeIdleConnections();
    setTimeout(() => process.exit(0), 3000).unref();
  };
  process.on("SIGINT", shutdown);
  process.on("SIGTERM", shutdown);

  const address = httpServer.address();
  const port = address && typeof address === "object" ? address.port : options.port;
  logger.info("Hue MCP server listening", {
    url: `http://${options.host}:${port}${MCP_PATH}`,
  });
}

async function main() {
  // Parse command
  const command = args[0];

  switch (command) {
    case "setup":
      await runSetup();
      process.exit(0);
      break;

    case "start":
    case undefined:
      // Default: start MCP server
      const server = new HueMCPServer();
      await server.run();
      break;

    case "serve":
      try {
        await runServe(args.slice(1));
      } catch (error) {
        console.error(`Cannot start: ${error instanceof Error ? error.message : String(error)}`);
        process.exit(1);
      }
      break;

    case "help":
    case "--help":
    case "-h":
      showHelp();
      process.exit(0);
      break;

    default:
      console.error(`Unknown command: ${command}`);
      showHelp();
      process.exit(1);
  }
}

function showHelp() {
  console.log(`
Philips Hue MCP Server

Usage:
  huemcp [command]

Commands:
  start      Start MCP server on stdio (default)
  serve      Start MCP server on HTTP, for clients on the network
  setup      Configure Hue Bridge connection
  help       Show this help message

Options for serve:
  --host <address>    Address to listen on (default 127.0.0.1, or HUEMCP_HTTP_HOST)
  --port <port>       Port to listen on (default 4830, or HUEMCP_HTTP_PORT)

  serve requires HUEMCP_HTTP_TOKEN: clients send it as "Authorization: Bearer <token>".

Examples:
  huemcp setup        # Run configuration wizard (first time)
  huemcp start        # Start MCP server
  huemcp              # Start MCP server (default)
  huemcp serve --host 0.0.0.0    # Serve the home network at /mcp
`);
}

main().catch((error) => {
  console.error("Fatal error:", error);
  process.exit(1);
});
