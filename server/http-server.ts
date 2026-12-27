// `huemcp serve`: the MCP server over Streamable HTTP, for clients on the
// network. Stateless: each POST is answered by a fresh protocol server and
// transport, so there is no session to open, keep alive or lose on restart.

import { createHash, timingSafeEqual } from "node:crypto";
import { createServer, IncomingMessage, Server as NodeHttpServer, ServerResponse } from "node:http";
import { StreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/streamableHttp.js";
import { HueMCPServer } from "./server.js";
import { Logger } from "./logger.js";

export const MCP_PATH = "/mcp";
export const HEALTH_PATH = "/health";
export const DEFAULT_HTTP_HOST = "127.0.0.1";
export const DEFAULT_HTTP_PORT = 4830;
export const MIN_TOKEN_LENGTH = 16;

export interface HttpOptions {
  host: string;
  port: number;
  token: string;
}

/**
 * Host and port come from `--host` / `--port`, then from HUEMCP_HTTP_HOST /
 * HUEMCP_HTTP_PORT, then from the defaults. The token comes only from
 * HUEMCP_HTTP_TOKEN: a command line is visible to every user of the machine.
 * Throws when there is no usable token, so the server never starts open.
 */
export function resolveHttpOptions(argv: string[], env: NodeJS.ProcessEnv): HttpOptions {
  let host = env.HUEMCP_HTTP_HOST?.trim() || DEFAULT_HTTP_HOST;
  let portText = env.HUEMCP_HTTP_PORT?.trim() || String(DEFAULT_HTTP_PORT);

  for (let i = 0; i < argv.length; i++) {
    const [flag, inline] = argv[i].split("=", 2);
    if (flag !== "--host" && flag !== "--port") {
      throw new Error(`Unknown option for serve: ${argv[i]}`);
    }
    const value = inline ?? argv[++i];
    if (!value) {
      throw new Error(`${flag} needs a value`);
    }
    if (flag === "--host") host = value;
    else portText = value;
  }

  const port = Number(portText);
  // 0 lets the system pick a free port; the start-up log line shows which.
  if (!/^\d+$/.test(portText) || port > 65535) {
    throw new Error(`Invalid port: ${portText}`);
  }

  const token = env.HUEMCP_HTTP_TOKEN?.trim() ?? "";
  if (!token) {
    throw new Error(
      "HUEMCP_HTTP_TOKEN is not set. The HTTP server does not start without a token: " +
        "anyone who can reach the port could switch the lights."
    );
  }
  if (token.length < MIN_TOKEN_LENGTH) {
    throw new Error(`HUEMCP_HTTP_TOKEN is too short: use at least ${MIN_TOKEN_LENGTH} characters.`);
  }

  return { host, port, token };
}

function digest(value: string): Buffer {
  return createHash("sha256").update(value).digest();
}

/** Compares digests, so neither the token's length nor its content leaks through timing. */
function isAuthorized(req: IncomingMessage, token: string): boolean {
  const header = req.headers.authorization;
  if (!header) return false;
  const match = /^Bearer +(.+)$/i.exec(header.trim());
  if (!match) return false;
  return timingSafeEqual(digest(match[1]), digest(token));
}

function sendJson(res: ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}): void {
  res.writeHead(status, { "Content-Type": "application/json", ...headers });
  res.end(JSON.stringify(body));
}

function sendRpcError(
  res: ServerResponse,
  status: number,
  message: string,
  headers: Record<string, string> = {}
): void {
  sendJson(res, status, { jsonrpc: "2.0", error: { code: -32000, message }, id: null }, headers);
}

export async function startHttpServer(app: HueMCPServer, options: HttpOptions): Promise<NodeHttpServer> {
  const logger = Logger.getInstance();

  const httpServer = createServer(async (req, res) => {
    try {
      const path = new URL(req.url ?? "/", "http://localhost").pathname;

      // Liveness only: says nothing about the home, so it needs no token.
      if (path === HEALTH_PATH && (req.method === "GET" || req.method === "HEAD")) {
        sendJson(res, 200, { status: "ok" });
        return;
      }

      // Checked before the path and the method, so that a caller without the
      // token learns nothing about what is served here.
      if (!isAuthorized(req, options.token)) {
        logger.warn("HTTP request refused: bad or missing token", {
          from: req.socket.remoteAddress,
          method: req.method,
          path,
        });
        sendRpcError(res, 401, "Unauthorized", { "WWW-Authenticate": "Bearer" });
        return;
      }

      if (path !== MCP_PATH) {
        sendRpcError(res, 404, "Not found");
        return;
      }

      // Stateless: there is no stream to open with GET and no session to end
      // with DELETE.
      if (req.method !== "POST") {
        sendRpcError(res, 405, "Method not allowed", { Allow: "POST" });
        return;
      }

      const server = app.createServer();
      const transport = new StreamableHTTPServerTransport({
        sessionIdGenerator: undefined,
        // A plain JSON body instead of an event stream: every tool here
        // answers once and sends no progress.
        enableJsonResponse: true,
      });

      res.on("close", () => {
        void transport.close();
        void server.close();
      });

      await server.connect(transport);
      await transport.handleRequest(req, res);
    } catch (error) {
      logger.error("HTTP request failed", { error: error instanceof Error ? error.message : String(error) });
      if (!res.headersSent) {
        sendRpcError(res, 500, "Internal server error");
      } else {
        res.end();
      }
    }
  });

  await new Promise<void>((resolve, reject) => {
    httpServer.once("error", reject);
    httpServer.listen(options.port, options.host, () => {
      httpServer.off("error", reject);
      resolve();
    });
  });

  return httpServer;
}
