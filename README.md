# Philips Hue MCP Server Bundle

MCP server for controlling Philips Hue smart lights.

## Features

- Automatic Bridge discovery via mDNS
- Setup and configure API key
- Control lights (on/off, brightness, color)
- Manage **zones** and **rooms**
- Support for **grouped lights**
- Control by **name**: rooms, zones, lights and **scenes**, in one call (made for voice assistants)
- **HTTP mode** for clients on the network, protected by a token

## Quick Start

### For Claude Desktop

1. **Download and install** the MCPB bundle from [releases](https://github.com/Fl0p/HUEMCP/releases)
2. **Configuration** (choose one):
   - **Option A (Recommended)**: Skip configuration and use built-in tools:
     - Use `discover_bridge` tool to find your Hue Bridge
     - Press the physical button on your Hue Bridge
     - Use `complete_bridge_setup` tool to create API key
   - **Option B**: Enter Bridge IP and API key in configuration window during installation

### For Other MCP Clients (e.g., Cursor)

Requires Node.js **22.23.4+** or **24.22.1+** (older lines are end-of-life and do not receive security fixes).

1. **Clone repository and install dependencies:**

```bash
git clone https://github.com/yourusername/HUEMCP.git
cd HUEMCP
yarn install
```

2. **Setup** (choose one):

   **Option A: Interactive setup (Recommended)**
   ```bash
   yarn setup
   ```
   Follow the interactive prompts to configure your Bridge.

   **Option B: Manual configuration via ENV variables**
   ```bash
   export HUE_BRIDGE_IP="your-bridge-ip"
   export HUE_API_KEY="your-api-key"
   ```

3. **Start the server:**

```bash
yarn start
```

### Over the Network (HTTP)

To share one server between several clients, run it over HTTP instead of stdio:

```bash
export HUEMCP_HTTP_TOKEN="$(openssl rand -hex 32)"
node dist/index.js serve --host 0.0.0.0
```

Clients connect to `http://<host>:4830/mcp` and send `Authorization: Bearer <token>`. See the [HTTP Mode guide](./docs/http-mode.md).

### One Binary for Small Boards (Go)

The HTTP mode also exists as a single static Go binary that needs no Node.js, made for boards such as a Raspberry Pi Zero. Releases carry binaries for Linux (32-bit ARM, ARM64, x86-64), macOS (Apple silicon, Intel) and Windows, for example `huemcp-linux-armv6`:

```bash
export HUE_BRIDGE_IP="<bridge address>" HUE_API_KEY="<api key>"
export HUEMCP_HTTP_TOKEN="$(openssl rand -hex 32)"
./huemcp-linux-armv6 serve --host 0.0.0.0
```

It reads its settings from the environment only. See the [Go Service guide](./docs/go-service.md).

**Need Bridge IP and API key?** See [Manual Setup Guide](./docs/manual-setup.md) for step-by-step instructions using mDNS and curl.

## Technical Details

Currently this MCP server uses direct HTTP calls to Philips Hue API v1.

### Future Plans

Migration to [node-hue-api](https://github.com/peter-murray/node-hue-api) library is planned, which will provide:
- TypeScript implementation of Philips Hue API v2
- Complete API coverage with type definitions
- Scene management and scheduling
- Entertainment API for streaming colors
- Enhanced performance and features

## Documentation

Full documentation is available in [docs/](./docs/README.md)

## Resources

- [Philips Hue API Documentation](./docs/hue-api.md)
- [Official Philips Hue Developer Documentation](https://developers.meethue.com/)
- [node-hue-api GitHub Repository](https://github.com/peter-murray/node-hue-api)

## License

MIT
