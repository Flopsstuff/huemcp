import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
import { readFileSync } from "node:fs";
import { Server as NodeHttpServer } from "node:http";
import { AddressInfo } from "node:net";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StreamableHTTPClientTransport } from "@modelcontextprotocol/sdk/client/streamableHttp.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { startFakeBridge, FakeBridge, API_KEY } from "./fake-hue-bridge.js";

import { HueMCPServer } from "./server.js";
import { resolveHttpOptions, startHttpServer } from "./http-server.js";

// The compiled spec sits in dist/, next to the entry point.
const ENTRY = fileURLToPath(new URL("./index.js", import.meta.url));
const TOKEN = "test-token-0123456789abcdef";

let bridge: FakeBridge;
let httpServer: NodeHttpServer;
let baseUrl: string;

before(async () => {
  bridge = await startFakeBridge();
  process.env.HUE_BRIDGE_IP = bridge.address;
  process.env.HUE_API_KEY = API_KEY;

  const app = new HueMCPServer("http");
  await app.initialize();
  httpServer = await startHttpServer(app, { host: "127.0.0.1", port: 0, token: TOKEN });
  baseUrl = `http://127.0.0.1:${(httpServer.address() as AddressInfo).port}`;
});

after(async () => {
  httpServer.closeAllConnections();
  await new Promise<void>((resolve) => httpServer.close(() => resolve()));
  await bridge.close();
});

const rpc = (body: unknown, headers: Record<string, string> = {}) =>
  fetch(`${baseUrl}/mcp`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json, text/event-stream", ...headers },
    body: JSON.stringify(body),
  });

const auth = { Authorization: `Bearer ${TOKEN}` };

/** Text of a tool result. */
const text = (result: unknown): string => (result as { content: Array<{ text: string }> }).content[0].text;

test("serve options: no token, no start", async () => {
  assert.throws(() => resolveHttpOptions([], {}), /HUEMCP_HTTP_TOKEN is not set/);
  assert.throws(() => resolveHttpOptions([], { HUEMCP_HTTP_TOKEN: "   " }), /HUEMCP_HTTP_TOKEN is not set/);
  assert.throws(() => resolveHttpOptions([], { HUEMCP_HTTP_TOKEN: "short" }), /too short/);

  assert.deepEqual(resolveHttpOptions([], { HUEMCP_HTTP_TOKEN: TOKEN }), { host: "127.0.0.1", port: 4830, token: TOKEN });
  assert.deepEqual(
    resolveHttpOptions([], { HUEMCP_HTTP_TOKEN: TOKEN, HUEMCP_HTTP_HOST: "0.0.0.0", HUEMCP_HTTP_PORT: "9000" }),
    { host: "0.0.0.0", port: 9000, token: TOKEN }
  );
  assert.deepEqual(
    resolveHttpOptions(["--host", "192.168.1.5", "--port=9001"], { HUEMCP_HTTP_TOKEN: TOKEN, HUEMCP_HTTP_PORT: "9000" }),
    { host: "192.168.1.5", port: 9001, token: TOKEN }
  );
  assert.throws(() => resolveHttpOptions(["--port", "http"], { HUEMCP_HTTP_TOKEN: TOKEN }), /Invalid port/);
  assert.throws(() => resolveHttpOptions(["--token", "x"], { HUEMCP_HTTP_TOKEN: TOKEN }), /Unknown option/);
});

test("without the token every path answers 401", async () => {
  const list = { jsonrpc: "2.0", id: 1, method: "tools/list" };

  const attempts: Record<string, string>[] = [{}, { Authorization: "Bearer wrong-token-0123456789" }, { Authorization: TOKEN }];
  for (const headers of attempts) {
    const response = await rpc(list, headers);
    assert.equal(response.status, 401);
    assert.equal(response.headers.get("www-authenticate"), "Bearer");
    assert.equal(((await response.json()) as { error: { message: string } }).error.message, "Unauthorized");
  }

  assert.equal((await fetch(`${baseUrl}/anything`)).status, 401);
});

test("health needs no token; other paths and methods are refused", async () => {
  const health = await fetch(`${baseUrl}/health`);
  assert.equal(health.status, 200);
  assert.deepEqual(await health.json(), { status: "ok" });

  assert.equal((await fetch(`${baseUrl}/other`, { headers: auth })).status, 404);

  const get = await fetch(`${baseUrl}/mcp`, { headers: auth });
  assert.equal(get.status, 405);
  assert.equal(get.headers.get("allow"), "POST");
});

test("stateless: one POST with the token is enough, and the answer is plain JSON", async () => {
  const response = await rpc({ jsonrpc: "2.0", id: 7, method: "tools/call", params: { name: "get_home", arguments: {} } }, auth);
  assert.equal(response.status, 200);
  assert.match(response.headers.get("content-type") ?? "", /^application\/json/);
  assert.equal(response.headers.get("mcp-session-id"), null);

  const body = (await response.json()) as { id: number; result: unknown };
  assert.equal(body.id, 7);
  assert.match(text(body.result), /^Rooms:\n- Гостиная \[partly on\]/);
});

test("an MCP client over HTTP sees the control tools and not the setup tools", async () => {
  const client = new Client({ name: "test", version: "1.0.0" });
  await client.connect(
    new StreamableHTTPClientTransport(new URL(`${baseUrl}/mcp`), { requestInit: { headers: auth } })
  );

  const names = (await client.listTools()).tools.map((tool) => tool.name);
  assert.deepEqual(names, [
    "list_lights",
    "set_light_state",
    "list_zones",
    "update_zone",
    "list_rooms",
    "update_room",
    "get_home",
    "set_light",
    "activate_scene",
  ]);

  const done = await client.callTool({ name: "set_light", arguments: { target: "гостиная", brightness: 40 } });
  assert.equal(text(done), 'OK: room "Гостиная" — on, brightness 40%.');
  assert.deepEqual(bridge.calls.at(-1), { path: "/groups/1/action", body: { on: true, bri: 102 } });

  const scene = await client.callTool({ name: "activate_scene", arguments: { scene: "Отдых" } });
  assert.equal(scene.isError, true);
  assert.match(text(scene), /^Error: "Отдых" fits more than one scene/);

  const setup = await client.callTool({ name: "discover_bridge", arguments: {} });
  assert.equal(setup.isError, true);
  assert.equal(text(setup), "Error: Unknown tool: discover_bridge");

  await client.close();
});

test("stdio still offers every tool, the old eight included", async () => {
  const client = new Client({ name: "test", version: "1.0.0" });
  await client.connect(
    new StdioClientTransport({
      command: process.execPath,
      args: [ENTRY, "start"],
      env: { PATH: process.env.PATH ?? "", HUE_BRIDGE_IP: bridge.address, HUE_API_KEY: API_KEY },
    })
  );

  const names = (await client.listTools()).tools.map((tool) => tool.name);
  assert.deepEqual(names, [
    "discover_bridge",
    "complete_bridge_setup",
    "list_lights",
    "set_light_state",
    "list_zones",
    "update_zone",
    "list_rooms",
    "update_room",
    "get_home",
    "set_light",
    "activate_scene",
  ]);

  // The version is written in server.ts and in package.json, which names the
  // release tag: they must not drift apart.
  const packageJson = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as { version: string };
  assert.equal(client.getServerVersion()?.version, packageJson.version);

  const rooms = await client.callTool({ name: "list_rooms", arguments: {} });
  assert.deepEqual(Object.keys(JSON.parse(text(rooms))), ["1", "2", "3"]);

  await client.callTool({ name: "update_room", arguments: { room_id: "1", on: false } });
  assert.deepEqual(bridge.calls.at(-1), { path: "/groups/1/action", body: { on: false } });

  await client.close();
});

test("a slow first request to the bridge is taken by the warm-up, not by the first tool call", async () => {
  const previous = process.env.HUE_TIMEOUT_MS;
  process.env.HUE_TIMEOUT_MS = "300";
  const app = new HueMCPServer("http");
  await app.initialize();
  if (previous === undefined) delete process.env.HUE_TIMEOUT_MS;
  else process.env.HUE_TIMEOUT_MS = previous;

  const call = { jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: "get_home", arguments: {} } };
  const post = (server: NodeHttpServer) =>
    fetch(`http://127.0.0.1:${(server.address() as AddressInfo).port}/mcp`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json, text/event-stream", ...auth },
      body: JSON.stringify(call),
    }).then(async (response) => (await response.json()) as { result: { isError?: boolean } });

  const server = await startHttpServer(app, { host: "127.0.0.1", port: 0, token: TOKEN });
  try {
    // Without a warm-up the slow request is the tool call's own and times out.
    bridge.slowNextMs = 800;
    assert.match(text((await post(server)).result), /did not answer within 300 ms/);

    // With one, the tool call waits for it and then gets a fast bridge.
    bridge.slowNextMs = 800;
    const started = Date.now();
    const warm = app.warmUp();
    const answer = await post(server);
    assert.equal(answer.result.isError, undefined);
    assert.match(text(answer.result), /^Rooms:/);
    assert.ok(Date.now() - started >= 700, "the call should have waited for the warm-up");
    assert.equal(await warm, 7);

    // A warm-up that fails does not take the calls down with it.
    bridge.hang = true;
    const failed = app.warmUp(200);
    await assert.rejects(failed, /did not answer within 200 ms/);
    bridge.hang = false;
    assert.match(text((await post(server)).result), /^Rooms:/);
  } finally {
    bridge.hang = false;
    bridge.slowNextMs = 0;
    server.closeAllConnections();
    await new Promise<void>((resolve) => server.close(() => resolve()));
  }
});

/** Runs the CLI and stops it once its log shows `until`, or after 5 s. */
function run(
  args: string[],
  env: Record<string, string>,
  until: RegExp = /listening/
): Promise<{ code: number | null; stderr: string }> {
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [ENTRY, ...args], { env: { PATH: process.env.PATH, ...env } });
    let stderr = "";
    child.stderr.on("data", (chunk) => (stderr += chunk));
    const timer = setTimeout(() => child.kill("SIGTERM"), 5000);
    child.on("exit", (code) => {
      clearTimeout(timer);
      resolve({ code, stderr });
    });
    child.stderr.on("data", () => {
      if (until.test(stderr)) child.kill("SIGTERM");
    });
  });
}

test("`serve` exits with an error when there is no token or no bridge config", async () => {
  const noToken = await run(["serve"], { HUE_BRIDGE_IP: bridge.address, HUE_API_KEY: API_KEY });
  assert.equal(noToken.code, 1);
  assert.match(noToken.stderr, /Cannot start: HUEMCP_HTTP_TOKEN is not set/);

  // Only meaningful where no saved config sits next to the build.
  const noBridge = await run(["serve", "--port", "0"], { HUEMCP_HTTP_TOKEN: TOKEN });
  if (!noBridge.stderr.includes("listening")) {
    assert.equal(noBridge.code, 1);
    assert.match(noBridge.stderr, /Cannot start: Hue Bridge is not configured/);
  }
});

test("`serve` starts with a token and a configured bridge, and stops on SIGTERM", async () => {
  const started = await run(
    ["serve", "--port", "0"],
    { HUE_BRIDGE_IP: bridge.address, HUE_API_KEY: API_KEY, HUEMCP_HTTP_TOKEN: TOKEN },
    /Hue Bridge answered/
  );
  assert.match(started.stderr, /Hue MCP server listening/);
  assert.match(started.stderr, /Hue Bridge answered {"lights":7,/);
  assert.ok(!started.stderr.includes(TOKEN));
  assert.equal(started.code, 0);
});
