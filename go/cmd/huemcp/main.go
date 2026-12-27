// Command huemcp is the HTTP mode of HUEMCP as one binary: `huemcp serve`
// does what `node dist/index.js serve` does.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/jsv"
	"github.com/Flopsstuff/huemcp/go/internal/server"
)

// version is set at build time from package.json (see go/Makefile).
var version = "0.0.0-dev"

const help = `
Philips Hue MCP Server (Go build: HTTP mode only)

Usage:
  huemcp <command>

Commands:
  serve      Start MCP server on HTTP, for clients on the network
  version    Print the version
  help       Show this help message

Options for serve:
  --host <address>    Address to listen on (default 127.0.0.1, or HUEMCP_HTTP_HOST)
  --port <port>       Port to listen on (default 4830, or HUEMCP_HTTP_PORT)

  serve requires HUEMCP_HTTP_TOKEN: clients send it as "Authorization: Bearer <token>".
  The bridge comes from HUE_BRIDGE_IP and HUE_API_KEY; HUE_TIMEOUT_MS is optional.

The stdio server and the setup wizard are in the Node version.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "serve":
		if err := serve(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "Cannot start: %s\n", err)
			return 1
		}
		return 0
	case "version", "--version", "-v":
		fmt.Println(version)
		return 0
	case "help", "--help", "-h", "":
		fmt.Print(help)
		return 0
	case "start", "setup":
		fmt.Fprintf(os.Stderr, "%s is not in the Go build: use the Node version (node dist/index.js %s).\n", command, command)
		return 1
	}
	fmt.Fprintf(os.Stderr, "Unknown command: %s\n", command)
	fmt.Fprint(os.Stderr, help)
	return 1
}

func serve(argv []string) error {
	// Checked first: without a token nothing else is worth starting.
	options, err := server.ResolveOptions(argv, os.Getenv)
	if err != nil {
		return err
	}
	config, err := server.BridgeConfigFromEnv(os.Getenv)
	if err != nil {
		return err
	}

	log := server.NewLogger(os.Stderr)
	app := server.NewApp(config, server.TimeoutFromEnv(os.Getenv), version, log)

	listener, err := server.Listen(options)
	if err != nil {
		return err
	}

	// Started before the port answers, so that no tool call can get ahead of it.
	warmUpStarted := time.Now()
	warm := app.StartWarmUp(server.WarmUpTimeoutMs)
	go func() {
		r := <-warm
		if r.Err != nil {
			log.Warn("Hue Bridge did not answer at start", jsv.O("error", r.Err.Error()))
			return
		}
		log.Info("Hue Bridge answered", jsv.O("lights", r.Lights, "ms", int(time.Since(warmUpStarted).Milliseconds())))
	}()

	httpServer := server.NewHTTPServer(server.NewHandler(app, options.Token))
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()

	port := listener.Addr().(*net.TCPAddr).Port
	log.Info("Hue MCP server listening", jsv.O("url", "http://"+options.Host+":"+strconv.Itoa(port)+server.MCPPath))

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-signals:
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	log.Info("Server shutting down", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	return nil
}
