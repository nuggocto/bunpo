package main

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	smokeStartTimeout = 10 * time.Second
	smokeHTTPTimeout  = 5 * time.Second
	smokeMaxBodyBytes = 1 << 20
)

// TestSmokeBinary verifies a pre-built bunpo-server binary (cross-compiled or
// downloaded from a release) starts on loopback, logs its listening address,
// answers /healthz, and serves the embedded dashboard with a CSP header.
func TestSmokeBinary(t *testing.T) {
	bin := os.Getenv("BUNPO_SMOKE_SERVER")
	if bin == "" {
		t.Skip("BUNPO_SMOKE_SERVER not set")
	}

	// Downloaded release artifacts lose their execute bit on Unix; harmless on Windows.
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", bin, err)
	}

	cmd := exec.Command(bin, "--addr", "127.0.0.1:0")
	cmd.Env = append(os.Environ(),
		"BUNPO_QUEUE_TOKEN=smoke-check-write-token-01234567",
		"BUNPO_QUEUE_READ_TOKEN=smoke-check-read-token-fedcba987",
	)

	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}

	var logMu sync.Mutex
	var logBuf strings.Builder
	getLog := func() string {
		logMu.Lock()
		defer logMu.Unlock()
		return logBuf.String()
	}

	addrCh := make(chan string, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(stderr)
		foundAddr := false
		for sc.Scan() {
			line := sc.Text()
			logMu.Lock()
			logBuf.WriteString(line)
			logBuf.WriteByte('\n')
			logMu.Unlock()

			if !foundAddr {
				var entry struct {
					Msg  string `json:"msg"`
					Addr string `json:"addr"`
				}
				if json.Unmarshal([]byte(line), &entry) == nil && entry.Msg == "listening" && entry.Addr != "" {
					foundAddr = true
					addrCh <- entry.Addr
				}
			}
		}
	}()

	var waitOnce sync.Once
	var waitErr error
	stopAndWait := func() error {
		waitOnce.Do(func() {
			_ = cmd.Process.Kill()
			// Drain stderr to EOF before cmd.Wait per os/exec.Cmd.StderrPipe rules.
			<-readDone
			waitErr = cmd.Wait()
		})
		return waitErr
	}

	t.Cleanup(func() {
		_ = stopAndWait()
		if t.Failed() {
			if out := strings.TrimSpace(getLog()); out != "" {
				t.Logf("bunpo-server log:\n%s", out)
			}
		}
	})

	var addr string
	timer := time.NewTimer(smokeStartTimeout)
	defer timer.Stop()

	select {
	case addr = <-addrCh:
	case <-readDone:
		err := stopAndWait()
		t.Fatalf("bunpo-server exited before logging listening address: %v", err)
	case <-timer.C:
		t.Fatalf("bunpo-server did not log listening address within %s", smokeStartTimeout)
	}

	client := &http.Client{Timeout: smokeHTTPTimeout}
	baseURL := "http://" + addr

	status, _, healthBody := smokeGet(t, client, baseURL+"/healthz")
	if status != http.StatusOK {
		t.Fatalf("GET /healthz status = %d; want 200 (body=%q)", status, healthBody)
	}
	if !strings.Contains(healthBody, `{"ok":true}`) {
		t.Fatalf("GET /healthz body = %q; want substring %q", healthBody, `{"ok":true}`)
	}

	status, hdr, dashBody := smokeGet(t, client, baseURL+"/")
	if status != http.StatusOK {
		t.Fatalf("GET / status = %d; want 200", status)
	}
	if hdr.Get("Content-Security-Policy") == "" {
		t.Fatalf("GET / missing Content-Security-Policy header")
	}
	if !strings.Contains(dashBody, "Bunpō Queue") {
		t.Fatalf("GET / body missing %q", "Bunpō Queue")
	}
}

func smokeGet(t *testing.T, client *http.Client, url string) (int, http.Header, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, smokeMaxBodyBytes))
	if err != nil {
		t.Fatalf("read %s body: %v", url, err)
	}

	return resp.StatusCode, resp.Header, string(body)
}
