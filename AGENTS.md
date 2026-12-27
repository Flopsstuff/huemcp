# AGENTS.md

Guidance for AI coding agents working in this repository.
`CLAUDE.md` and `GEMINI.md` are symlinks to this file.

## Project Overview

HUEMCP is an MCP (Model Context Protocol) server for controlling Philips Hue smart lights. It uses TypeScript with ES modules and talks to the Philips Hue Bridge over HTTP API v1. It serves one local client over stdio, or several clients on the network over HTTP.

## Commands

### Building
```bash
yarn build         # Compile TypeScript to dist/
yarn clean         # Remove dist/ directory
```
There is no separate linter: `yarn build` (strict `tsc`) is the check to run before submitting.

### Running
```bash
yarn start         # Build and start MCP server on stdio
yarn serve         # Build and start MCP server on HTTP (needs HUEMCP_HTTP_TOKEN)
yarn setup         # Run interactive Bridge setup wizard
yarn dev           # Development mode with NODE_ENV=development (loads .env)
yarn dev:mcp       # Development mode, start MCP server
yarn dev:setup     # Development mode, run setup wizard
yarn dev:serve     # Development mode, start HTTP server
```

### Testing
```bash
yarn test                                    # Build, then run every dist/*.spec.js
yarn build && node --test dist/home.spec.js  # One file
yarn build && node --test --test-name-pattern="scene" dist/home.spec.js  # Tests by name
```
Tests are compiled with the rest of the code, so build before running a single file.

### Packaging
```bash
yarn manifest       # Generate manifest.json from package.json and the tool list
yarn build:manifest # Build + generate manifest
yarn mcpb           # Build, generate manifest, and create MCPB bundle
```
`manifest.json` is committed and lists every tool: regenerate it with `yarn manifest` whenever a tool is added, removed or redescribed.

### Releasing
The `Build and Release` workflow publishes `huemcp.mcpb`, the Go binaries and `SHA256SUMS` under the tag `v<version>`, with the version taken from `package.json`. It runs when started by hand on `main` or when the tag `v<version>` is pushed. It refuses a version whose tag already exists at another commit, so raise the version first, in three places that a test keeps in step: `package.json`, `manifest.json` (`yarn manifest`) and `server/server.ts`. The Go binary takes its version from `package.json` at build time.

### Go service
```bash
cd go && make build      # bin/huemcp for this machine
cd go && make release    # static binaries for every release platform, plus SHA256SUMS
cd go && go vet ./... && go test ./...
yarn build && cd go && HUEMCP_PARITY=1 go test ./internal/parity/   # Node and Go side by side
```

## Architecture

- **Source code**: `server/` (rootDir in tsconfig.json)
- **Build output**: `dist/` (never edit by hand)
- **Entry point**: `server/index.ts` → `dist/index.js`
- **Bundles**: `build/`; documentation in `docs/`

### Entry Point (`server/index.ts`)
- CLI router for the commands `start` (default, stdio), `serve` (HTTP), `setup`, `help`
- Loads `.env` only in development mode (`NODE_ENV=development`)

### MCP Server (`server/server.ts`)
- Main class: `HueMCPServer`, built on the low-level `Server` of `@modelcontextprotocol/sdk`
- Takes a mode, `stdio` (default) or `http`. `createServer()` returns a protocol server with the tool handlers attached: stdio keeps one for the life of the process, HTTP makes one per request
- **Dynamic tool list** in `stdio` mode, by configuration state:
  - **Not configured**: only `TOOLS_SETUP` (discover_bridge, complete_bridge_setup)
  - **Configured**: all tools
- In `http` mode only `TOOLS_CONTROL` is listed and callable, whatever the state
- Sends `notifications/tools/list_changed` after the bridge is configured
- All tool handlers are in the `CallToolRequestSchema` request handler

### HTTP Server (`server/http-server.ts`)
- `huemcp serve`: MCP Streamable HTTP at `POST /mcp`, stateless (a new `Server` and transport per request, plain JSON responses, no session id)
- `Authorization: Bearer <token>` is checked on everything except `GET /health`, and before the path and method
- Settings: `HUEMCP_HTTP_HOST` (default `127.0.0.1`), `HUEMCP_HTTP_PORT` (default `4830`), `HUEMCP_HTTP_TOKEN` (required, 16+ characters); flags `--host`, `--port`. The token has no flag on purpose
- Refuses to start without a token or without a configured bridge: the setup tools are not served over HTTP
- At start `HueMCPServer.warmUp()` makes one request to the bridge with its own 30 s timeout, and tool calls wait for it: the first request of a process takes 6-8 s on a Raspberry Pi Zero W, longer than `HUE_TIMEOUT_MS`
- Details for users: `docs/http-mode.md`

### Go Service (`go/`)
- A second implementation of `serve` only, as one static binary (`CGO_ENABLED=0`) for small boards such as a Raspberry Pi Zero (ARMv6). Details for users: `docs/go-service.md`
- `cmd/huemcp`: CLI (`serve`, `version`, `help`); `internal/hue`: bridge client; `internal/home`: names, colors, `get_home`, `set_light`, `activate_scene`; `internal/tools`: the tool list; `internal/server`: HTTP, token, MCP JSON-RPC, warm-up; `internal/jsv`: JSON values with JavaScript's key order and printing, so replies match byte for byte; `internal/fakebridge`: the test bridge; `internal/parity`: the Node-Go comparison
- The MCP layer is written by hand to answer as the Node SDK's stateless JSON mode does; the MCP Go SDK answers differently (`Accept`, unknown tools, batches)
- Reads settings from the environment only, never `hue-config.json`. Dependencies: the standard library and `golang.org/x/text`
- The version comes from `package.json` at build time (`go/Makefile`)
- **Change both versions together**: a change to `serve`, a tool, a reply or error text, or a schema goes into `server/` and `go/` in one PR. `go/internal/parity` compares both servers on about a hundred requests and runs in CI
- `/go/` is kept out of the MCPB bundle by `.mcpbignore`

### Hue Bridge Client (`server/hue-bridge-client.ts`)
- HTTP client for Philips Hue API v1
- Endpoints:
  - Lights: `/api/{apiKey}/lights` (GET), `/lights/{id}/state` (PUT)
  - Groups (zones/rooms): `/api/{apiKey}/groups` (GET), `/groups/{id}/action` (PUT); group `0` is all lights
  - Scenes: `/api/{apiKey}/scenes` (GET); a scene is recalled with PUT `{"scene": id}` on its group's `/action`
- Filters groups by type: "Zone" for zones, "Room" for rooms
- Every request has a timeout (`HUE_TIMEOUT_MS`, default 5000)
- A PUT reply has one element per parameter; an error in any element fails the call, and the message says which parameters were applied
- The API key is part of the URL, so error messages must never quote the URL

### Name-based Tools (`server/home.ts`)
- `get_home`, `set_light`, `activate_scene` take the names a person would say instead of ids, so that a voice assistant needs one call
- `normalizeName()` makes names comparable (case, "ё", punctuation, spaces)
- `resolveTarget()`: an exact match, then a part of exactly one name; anything else is an error that lists the choices. It never picks between different sets of lights; a room and a light with one name that cover the same lights are not a choice
- Color names map to CIE xy; the whites map to `ct`, or to xy for lamps without `ct`
- `get_home` returns compact text meant for a model's prompt, not JSON

### Configuration (`server/config.ts`)
- `ConfigManager` handles config persistence
- Sources, highest priority first:
  1. Environment variables `HUE_BRIDGE_IP`, `HUE_API_KEY`
  2. `dist/hue-config.json`, next to the compiled bundle (written by the setup wizard or the setup tools)
  3. `.env` file (development only, via `dotenv`)

### Bridge Discovery (`server/bridge-discovery.ts`)
- Uses `bonjour-service` for mDNS discovery (service type: "hue")
- Two-step setup flow:
  1. `discover()`: find Bridge IP via mDNS (10 second timeout)
  2. `configure()`: create API key (requires physical button press, 30 second timeout)
- Has a CLI mode for interactive setup

### Tools (`server/tools.ts`)
- Tool definitions exported as constants (e.g., `TOOL_LIST_LIGHTS`)
- Tool groups:
  - `TOOLS_SETUP`: discovery and setup
  - `TOOLS_V1`: light control by id
  - `TOOLS_V2`: zone and room control by id
  - `TOOLS_HOME`: name-based control
  - `TOOLS_CONTROL`: everything but setup; the set served over HTTP
  - `TOOLS_ALL`: all tools

### Logging
- `Logger` singleton in `server/logger.ts`; `logger.enable()` activates it
- Writes to `dist/huemcp.log`. In `serve` mode it writes to stderr instead (`useStderr()`), for the service supervisor to collect
- The stdio server must not write to stdout: it carries the protocol

### API Value Ranges
- Brightness (`bri`): 0-254 (the name-based tools take percent)
- Hue: 0-65535
- Saturation (`sat`): 0-254

## Coding Style & Naming Conventions

Strict ES2022 TypeScript, two-space indentation, double-quoted strings. Files in kebab-case, classes and interfaces in PascalCase, functions and variables in camelCase. Favor the existing utility classes (`Logger`, `ConfigManager`, `BridgeDiscovery`) over duplicate logic, and stick with async/await.

- **ES modules**: every import includes the `.js` extension even though the source is `.ts`
- **Bonjour import**: uses the `Bonjour.default || Bonjour` pattern for ESM/CommonJS interop

## Testing Guidelines

Tests sit next to the modules under `server/` as `*.spec.ts` and run via Node's built-in `node --test`. They use the fake bridge in `server/fake-hue-bridge.ts`, so no hardware is touched. What the fake bridge cannot show, such as how real lamps react, still needs manual verification, described in the PR.

Spec files and the fake bridge are kept out of the bundle by `.mcpbignore`.

## Commit & Pull Request Guidelines

Git history favors an emoji prefix plus an imperative sentence (`🔧 Add…`, `🚸 Improve…`). Keep subjects under 72 characters, mention related issues, and describe code changes plus manual checks in the body. PRs should flag manifest or packaging updates (so reviewers rerun `yarn mcpb`), link to doc edits, and attach CLI logs/screenshots when debugging discovery or setup.

## Security & Configuration

- `dist/hue-config.json` holds the Hue credentials; it is untracked and must stay so
- Prefer `HUE_BRIDGE_IP` and `HUE_API_KEY` in production rather than `.env`
- **API key display**: truncate to the first 3 and last 3 characters, as `handleCompleteBridgeSetup()` does
- Never log or print `HUEMCP_HTTP_TOKEN`
- Update `docs/manual-setup.md` whenever configuration prompts change

## MCPB Bundle

The project uses `@anthropic-ai/mcpb` to create distributable bundles for Claude Desktop:
- Bundle output: `build/huemcp.mcpb`
- Manifest: `manifest.json` (generated by `scripts/generate-manifest.js`)
- Icon: `icon.png` (stored with Git LFS, like every image)
- User config fields: `bridge_ip`, `api_key` (both optional)
- The bundle runs the stdio server; setup tools are always available there, control tools appear after configuration
