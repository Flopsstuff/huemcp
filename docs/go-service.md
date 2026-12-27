# Go Service

`go/` holds a second implementation of `huemcp serve` written in Go. It builds to one static binary with no runtime and no dependencies, for small boards such as a Raspberry Pi Zero W (ARMv6), where Node starts slowly and the supported Node lines are not available.

It serves the same thing as [HTTP mode](./http-mode.md): the same endpoints, token, environment variables, and the same nine tools with the same names, schemas and reply texts. A client cannot tell the two apart. The stdio server, the setup tools and the Claude Desktop bundle stay in the Node version.

## Get a binary

Releases carry one binary per platform next to `huemcp.mcpb`:

| File | Platform |
| ---- | -------- |
| `huemcp-linux-armv6` | Raspberry Pi Zero / Zero W / 1 (32-bit Raspberry Pi OS); also runs on any 32-bit ARM Linux |
| `huemcp-linux-arm64` | 64-bit ARM Linux (Raspberry Pi 3/4/5 with a 64-bit OS) |
| `huemcp-linux-amd64` | x86-64 Linux |
| `huemcp-darwin-arm64` | macOS on Apple silicon |
| `huemcp-darwin-amd64` | macOS on Intel |
| `huemcp-windows-amd64.exe` | 64-bit Windows; built but not run by anyone yet |
| `SHA256SUMS` | Checksums of the files above: `shasum -a 256 -c SHA256SUMS` in the folder with the download |

There is no separate ARMv7 build: the ARMv6 binary is the one for every 32-bit ARM Linux.

To build it yourself you need Go (the version in `go/go.mod`; an older `go` downloads it on its own):

```bash
cd go
make build      # bin/huemcp for this machine
make release    # bin/huemcp-<os>-<arch> for every platform above
make test       # go test ./...
```

The version printed by `huemcp version` and reported to MCP clients is taken from `package.json` at build time.

## Run

```bash
export HUE_BRIDGE_IP="<bridge address>"
export HUE_API_KEY="<api key>"
export HUEMCP_HTTP_TOKEN="$(openssl rand -hex 32)"
./huemcp-linux-armv6 serve --host 0.0.0.0
```

| Setting | Flag | Environment variable | Default |
| ------- | ---- | -------------------- | ------- |
| Address to listen on | `--host` | `HUEMCP_HTTP_HOST` | `127.0.0.1` |
| Port | `--port` | `HUEMCP_HTTP_PORT` | `4830` (`0` picks a free port) |
| Token | none | `HUEMCP_HTTP_TOKEN` | none, required, 16+ characters |
| Bridge address | none | `HUE_BRIDGE_IP` | none, required |
| Bridge API key | none | `HUE_API_KEY` | none, required |
| Bridge timeout, ms | none | `HUE_TIMEOUT_MS` | `5000` |

Without a token or without the bridge settings the binary prints `Cannot start: <reason>` and exits with code 1. `SIGINT` and `SIGTERM` stop it cleanly with code 0. The log goes to stderr in the same format as the Node version; it never contains the token or the API key.

Other commands: `huemcp version`, `huemcp help`.

## Run as a systemd service

```ini
[Unit]
Description=Philips Hue MCP server (HTTP, Go)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/huemcp serve
EnvironmentFile=/etc/huemcp.env
Restart=on-failure
DynamicUser=yes
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
```

`/etc/huemcp.env`, readable by root only (`chmod 600`):

```
HUEMCP_HTTP_HOST=0.0.0.0
HUEMCP_HTTP_PORT=4830
HUEMCP_HTTP_TOKEN=<token>
HUE_BRIDGE_IP=<bridge address>
HUE_API_KEY=<api key>
```

Updating is replacing `/usr/local/bin/huemcp` and running `systemctl restart huemcp`. Check the start with `journalctl -u huemcp`: `Hue Bridge answered` with the number of lights, or `Hue Bridge did not answer at start` with the reason.

## Differences from the Node version

- **Settings from the environment only.** The Go binary does not read `hue-config.json`; set `HUE_BRIDGE_IP` and `HUE_API_KEY`. There is no `setup` command: get the API key with `node dist/index.js setup` or by hand, as in the [Manual Setup Guide](./manual-setup.md).
- **HTTP mode only.** No `start` (stdio), no `discover_bridge` / `complete_bridge_setup` (they answer as unknown tools, as over HTTP in Node).
- **Loopback requests must be addressed to loopback.** When the server listens on a loopback address (the default `127.0.0.1`), a request whose `Host` header names another host is refused with `403`. This is the DNS rebinding protection of the MCP Go SDK; the Node SDK leaves it off. It does not affect a server that listens on `0.0.0.0` or on a network address. A reverse proxy on the same machine must therefore send a loopback `Host` to the server: nginx does this by default, Caddy does not and needs `header_up Host {upstream_hostport}` in its `reverse_proxy` block. Without it every call gets `403`.
- **The MCP layer is written by hand**, not taken from the Go SDK: it answers exactly as the Node SDK does in stateless JSON mode (status codes, error texts, batch replies), which the Go SDK does not.

## Keeping the two versions alike

`go/internal/parity` starts both servers against one fake bridge and compares their answers to about a hundred requests: every tool, the error replies, the bridge changes they send, and the HTTP edges (token, paths, methods, `Accept`, `Content-Type`, batches). CI runs it on every push. A change to the behaviour of `serve`, a tool, a reply text or a schema goes into both versions in one pull request; the parity test fails otherwise.

To run it locally:

```bash
yarn build
cd go && HUEMCP_PARITY=1 go test ./internal/parity/
```

`HUEMCP_PARITY_BINARY=/abs/path/to/huemcp` tests a ready binary instead of building one, for example the ARMv6 build on a machine that can run it.
