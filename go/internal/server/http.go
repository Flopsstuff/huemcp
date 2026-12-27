package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/jsv"
)

const (
	MCPPath         = "/mcp"
	HealthPath      = "/health"
	DefaultHTTPHost = "127.0.0.1"
	DefaultHTTPPort = 4830
	MinTokenLength  = 16
)

type Options struct {
	Host  string
	Port  int
	Token string
}

var digits = regexp.MustCompile(`^\d+$`)

// ResolveOptions takes host and port from --host / --port, then from
// HUEMCP_HTTP_HOST / HUEMCP_HTTP_PORT, then from the defaults. The token comes
// only from HUEMCP_HTTP_TOKEN: a command line is visible to every user of the
// machine. It fails when there is no usable token, so the server never starts
// open.
func ResolveOptions(argv []string, getenv func(string) string) (Options, error) {
	host := jsv.Trim(getenv("HUEMCP_HTTP_HOST"))
	if host == "" {
		host = DefaultHTTPHost
	}
	portText := jsv.Trim(getenv("HUEMCP_HTTP_PORT"))
	if portText == "" {
		portText = strconv.Itoa(DefaultHTTPPort)
	}

	for i := 0; i < len(argv); i++ {
		parts := strings.SplitN(argv[i], "=", 3)
		flag := parts[0]
		if flag != "--host" && flag != "--port" {
			return Options{}, fmt.Errorf("Unknown option for serve: %s", argv[i])
		}
		var value string
		if len(parts) > 1 {
			value = parts[1]
		} else if i+1 < len(argv) {
			i++
			value = argv[i]
		}
		if value == "" {
			return Options{}, fmt.Errorf("%s needs a value", flag)
		}
		if flag == "--host" {
			host = value
		} else {
			portText = value
		}
	}

	// 0 lets the system pick a free port; the start-up log line shows which.
	port, err := strconv.ParseUint(portText, 10, 32)
	if !digits.MatchString(portText) || err != nil || port > 65535 {
		return Options{}, fmt.Errorf("Invalid port: %s", portText)
	}

	token := jsv.Trim(getenv("HUEMCP_HTTP_TOKEN"))
	if token == "" {
		return Options{}, errors.New("HUEMCP_HTTP_TOKEN is not set. The HTTP server does not start without a token: " +
			"anyone who can reach the port could switch the lights.")
	}
	if jsv.UTF16Len(token) < MinTokenLength {
		return Options{}, fmt.Errorf("HUEMCP_HTTP_TOKEN is too short: use at least %d characters.", MinTokenLength)
	}

	return Options{Host: host, Port: int(port), Token: token}, nil
}

// Handler serves /health and /mcp.
type Handler struct {
	app   *App
	token [32]byte
	log   *Logger
}

func NewHandler(app *App, token string) *Handler {
	return &Handler{app: app, token: sha256.Sum256([]byte(token)), log: app.log}
}

var bearer = regexp.MustCompile(`(?i)^Bearer +(.+)$`)

// authorized compares digests, so neither the token's length nor its content
// leaks through timing.
func (h *Handler) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	if header == "" {
		return false
	}
	m := bearer.FindStringSubmatch(jsv.Trim(header))
	if m == nil {
		return false
	}
	got := sha256.Sum256([]byte(m[1]))
	return subtle.ConstantTimeCompare(got[:], h.token[:]) == 1
}

func sendJSON(w http.ResponseWriter, status int, body any, headers map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(jsv.Stringify(body, "")))
}

func sendRPCError(w http.ResponseWriter, status, code int, message string, headers map[string]string) {
	sendJSON(w, status, jsv.O("jsonrpc", "2.0", "error", jsv.O("code", code, "message", message), "id", nil), headers)
}

var localhost = &url.URL{Scheme: "http", Host: "localhost", Path: "/"}

// requestPath is the path as Node's URL parser gives it: dot segments
// resolved, percent escapes kept.
func requestPath(r *http.Request) string {
	ref, err := url.Parse(r.RequestURI)
	if err != nil {
		return r.URL.EscapedPath()
	}
	path := localhost.ResolveReference(ref).EscapedPath()
	if path == "" {
		return "/"
	}
	return path
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func remoteHost(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if p := recover(); p != nil {
			h.log.Error("HTTP request failed", jsv.O("error", fmt.Sprint(p)))
			sendRPCError(w, http.StatusInternalServerError, -32000, "Internal server error", nil)
		}
	}()

	path := requestPath(r)

	// Liveness only: says nothing about the home, so it needs no token.
	if path == HealthPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		sendJSON(w, http.StatusOK, jsv.O("status", "ok"), nil)
		return
	}

	// Checked before the path and the method, so that a caller without the
	// token learns nothing about what is served here.
	if !h.authorized(r) {
		h.log.Warn("HTTP request refused: bad or missing token", jsv.O("from", remoteHost(r.RemoteAddr), "method", r.Method, "path", path))
		sendRPCError(w, http.StatusUnauthorized, -32000, "Unauthorized", map[string]string{"WWW-Authenticate": "Bearer"})
		return
	}

	if path != MCPPath {
		sendRPCError(w, http.StatusNotFound, -32000, "Not found", nil)
		return
	}

	// Stateless: there is no stream to open with GET and no session to end
	// with DELETE.
	if r.Method != http.MethodPost {
		sendRPCError(w, http.StatusMethodNotAllowed, -32000, "Method not allowed", map[string]string{"Allow": "POST"})
		return
	}

	// DNS rebinding protection, as the MCP Go SDK has it: a server that
	// listens on loopback answers only requests addressed to loopback.
	if local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && local != nil {
		if isLoopback(local.String()) && !isLoopback(r.Host) {
			sendRPCError(w, http.StatusForbidden, -32000, fmt.Sprintf("Forbidden: invalid Host header %q", r.Host), nil)
			return
		}
	}

	h.handleMCP(w, r)
}

// Listen opens the port. The error reads like Node's, which the service
// logs already show.
func Listen(options Options) (net.Listener, error) {
	address := net.JoinHostPort(options.Host, strconv.Itoa(options.Port))
	listener, err := net.Listen("tcp", address)
	if err == nil {
		return listener, nil
	}
	for _, e := range []struct {
		errno syscall.Errno
		code  string
		text  string
	}{
		{syscall.EADDRINUSE, "EADDRINUSE", "address already in use"},
		{syscall.EADDRNOTAVAIL, "EADDRNOTAVAIL", "address not available"},
		{syscall.EACCES, "EACCES", "permission denied"},
	} {
		if errors.Is(err, e.errno) {
			return nil, fmt.Errorf("listen %s: %s %s:%d", e.code, e.text, options.Host, options.Port)
		}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return nil, fmt.Errorf("getaddrinfo ENOTFOUND %s", options.Host)
	}
	return nil, err
}

// NewHTTPServer has Node's defaults for slow clients and idle connections.
func NewHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 60 * time.Second,
		ReadTimeout:       300 * time.Second,
		IdleTimeout:       5 * time.Second,
	}
}
