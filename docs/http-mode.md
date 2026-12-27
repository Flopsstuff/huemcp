# HTTP Mode

`huemcp start` talks to one local client over stdio. `huemcp serve` offers the same light control over the network, as MCP Streamable HTTP, so that several clients (a voice speaker, an agent on another machine) can share one server.

## Start

The bridge must be configured first: run `huemcp setup`, or set `HUE_BRIDGE_IP` and `HUE_API_KEY`. The setup tools are not served over HTTP, because they need a person at the bridge.

```bash
export HUEMCP_HTTP_TOKEN="$(openssl rand -hex 32)"
node dist/index.js serve --host 0.0.0.0
```

| Setting | Flag | Environment variable | Default |
| ------- | ---- | -------------------- | ------- |
| Address to listen on | `--host` | `HUEMCP_HTTP_HOST` | `127.0.0.1` |
| Port | `--port` | `HUEMCP_HTTP_PORT` | `4830` |
| Token | none | `HUEMCP_HTTP_TOKEN` | none, required |
| Bridge timeout, ms | none | `HUE_TIMEOUT_MS` | `5000` |

A flag wins over its environment variable. The token has no flag: a command line is visible to every user of the machine.

The server refuses to start when the token is missing or shorter than 16 characters, and when the bridge is not configured.

At start the server makes one request to the bridge and logs the result: `Hue Bridge answered` with the number of lights, or `Hue Bridge did not answer at start` with the reason, which is the first thing to look for when the bridge address or key is wrong. That request also takes the cost of the process's first network call, which is several seconds on a small board such as a Raspberry Pi Zero; tool calls that arrive meanwhile wait for it.

The default address serves this machine only. To serve the home network, listen on `0.0.0.0` or on the machine's own address.

## Endpoints

| Path | Method | Token | Purpose |
| ---- | ------ | ----- | ------- |
| `/mcp` | `POST` | required | MCP requests |
| `/health` | `GET` | not needed | Answers `{"status":"ok"}` while the process runs |

Every request to `/mcp` carries the token:

```
Authorization: Bearer <token>
```

Without it, or with a wrong one, the answer is `401`, whatever the path or method.

The server keeps no session. Each `POST` is complete in itself: no `initialize` is needed before a call, no `Mcp-Session-Id` is issued, and a restart loses nothing. The answer is a plain JSON body, not an event stream. `GET` and `DELETE` on `/mcp` answer `405`.

```bash
curl -s http://192.168.1.50:4830/mcp \
  -H "Authorization: Bearer $HUEMCP_HTTP_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_home","arguments":{}}}'
```

The `Accept` header must name both types, as the MCP specification asks, even though the answer is always JSON.

## Tools

HTTP serves the light, zone and room tools and the three name-based tools (`get_home`, `set_light`, `activate_scene`). `discover_bridge` and `complete_bridge_setup` are left out.

## Running as a systemd service

```ini
[Unit]
Description=Philips Hue MCP server (HTTP)
After=network-online.target
Wants=network-online.target

[Service]
WorkingDirectory=/home/pi/projects/huemcp
ExecStart=/usr/bin/node dist/index.js serve
EnvironmentFile=/etc/huemcp.env
Restart=on-failure
User=pi

[Install]
WantedBy=multi-user.target
```

`/etc/huemcp.env`, readable by root only (`chmod 600`):

```
HUEMCP_HTTP_HOST=0.0.0.0
HUEMCP_HTTP_PORT=4830
HUEMCP_HTTP_TOKEN=<token>
```

In this mode the log goes to stderr, which systemd collects (`journalctl -u huemcp`), and not to `dist/huemcp.log`.

On a small board such as a Raspberry Pi Zero, the [Go binary](./go-service.md) serves the same endpoints without Node.js and starts much faster.

## Security

- The token is the only protection. Anyone who has it can switch the lights; nobody without it can.
- The connection is plain HTTP, so on the network the token travels unencrypted. That is acceptable on a home network you trust. Do not open the port to the internet as it is: put a TLS-terminating reverse proxy or a tunnel in front. If the proxy runs on the same machine in front of the [Go binary](./go-service.md) listening on `127.0.0.1`, it must rewrite `Host` to the upstream address (see the differences listed there).
- There is no limit on failed attempts. Use a long random token.
