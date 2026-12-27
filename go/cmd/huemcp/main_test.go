package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Flopsstuff/huemcp/go/internal/fakebridge"
)

const token = "test-token-0123456789abcdef"

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "huemcp-test")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "huemcp")
	build := exec.Command("go", "build", "-ldflags", "-X main.version=9.9.9", "-o", binary, ".")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// runUntil runs the binary and sends SIGTERM once stderr matches until, or
// after 5 s.
func runUntil(t *testing.T, args []string, env []string, until *regexp.Regexp) (int, string) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-exited:
			return cmd.ProcessState.ExitCode(), stderr.String()
		case <-deadline:
			_ = cmd.Process.Signal(syscall.SIGTERM)
		case <-time.After(20 * time.Millisecond):
			if until != nil && until.MatchString(stderr.String()) {
				_ = cmd.Process.Signal(syscall.SIGTERM)
				until = nil
			}
		}
	}
}

func TestServeRefusesToStartWithoutTokenOrBridge(t *testing.T) {
	code, stderr := runUntil(t, []string{"serve"}, []string{"HUE_BRIDGE_IP=127.0.0.1:1", "HUE_API_KEY=k"}, nil)
	if code != 1 || !strings.Contains(stderr, "Cannot start: HUEMCP_HTTP_TOKEN is not set") {
		t.Fatalf("%d %s", code, stderr)
	}
	code, stderr = runUntil(t, []string{"serve", "--port", "0"}, []string{"HUEMCP_HTTP_TOKEN=" + token}, nil)
	if code != 1 || !strings.Contains(stderr, "Cannot start: Hue Bridge is not configured") {
		t.Fatalf("%d %s", code, stderr)
	}
	code, stderr = runUntil(t, []string{"serve", "--port", "nope"}, []string{"HUEMCP_HTTP_TOKEN=" + token}, nil)
	if code != 1 || !strings.Contains(stderr, "Cannot start: Invalid port: nope") {
		t.Fatalf("%d %s", code, stderr)
	}
}

func TestServeStartsAndStopsOnSIGTERM(t *testing.T) {
	bridge, err := fakebridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	code, stderr := runUntil(t, []string{"serve", "--port", "0"},
		[]string{"HUE_BRIDGE_IP=" + bridge.Address, "HUE_API_KEY=" + fakebridge.APIKey, "HUEMCP_HTTP_TOKEN=" + token},
		regexp.MustCompile(`Hue Bridge answered`))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		`INFO: Hue MCP server listening {"url":"http://127.0.0.1:`,
		`INFO: Hue Bridge answered {"lights":7,"ms":`,
		`INFO: Server shutting down`,
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("missing %q in %s", want, stderr)
		}
	}
	if strings.Contains(stderr, token) || strings.Contains(stderr, fakebridge.APIKey) {
		t.Fatal("a secret is in the log")
	}
}

func TestServeLogsABridgeThatDoesNotAnswer(t *testing.T) {
	code, stderr := runUntil(t, []string{"serve", "--port", "0"},
		[]string{"HUE_BRIDGE_IP=127.0.0.1:1", "HUE_API_KEY=secret-key-0123", "HUEMCP_HTTP_TOKEN=" + token},
		regexp.MustCompile(`did not answer at start`))
	if code != 0 || !strings.Contains(stderr, `WARN: Hue Bridge did not answer at start {"error":"Cannot reach Hue Bridge at 127.0.0.1:1: ECONNREFUSED"}`) {
		t.Fatalf("%d %s", code, stderr)
	}
	if strings.Contains(stderr, "secret-key-0123") {
		t.Fatal("the key is in the log")
	}
}

func TestVersionAndHelp(t *testing.T) {
	out, err := exec.Command(binary, "version").Output()
	if err != nil || string(out) != "9.9.9\n" {
		t.Fatalf("%q %v", out, err)
	}
	out, err = exec.Command(binary, "help").Output()
	if err != nil || !strings.Contains(string(out), "serve      Start MCP server on HTTP") {
		t.Fatalf("%q %v", out, err)
	}
	err = exec.Command(binary, "start").Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("start: %v", err)
	}
}
