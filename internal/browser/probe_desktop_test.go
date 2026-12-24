package browser

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/availability"
)

func TestActiveAutoConnectProbeDoesNotRequestApprovalWithoutDesktop(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "must not dial", http.StatusForbidden)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	if err := os.WriteFile(filepath.Join(profile, "DevToolsActivePort"), []byte(fmt.Sprintf("%s\n/devtools/browser/synthetic\n", port)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"screen_locked", "lid_closed", "desktop_state_unknown"} {
		got, err := probeAutoConnectWithDesktop(context.Background(), ProbeOptions{AutoConnect: true, ActiveProbe: true, UserDataDir: profile}, func(context.Context) availability.Result { return availability.Result{Reason: reason} })
		if err != nil || got.State != "permission_pending" || got.WebSocketDebuggerURL || requests.Load() != 0 {
			t.Fatalf("probe=%+v err=%v requests=%d", got, err, requests.Load())
		}
	}
}

func TestProbeAutoConnectAvailable(t *testing.T) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", "0"))
	if err != nil {
		t.Fatalf("Listen returned error: %v", err)
	}
	defer ln.Close()

	errCh := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer conn.Close()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			errCh <- err
			return
		}
		if req.URL.Path != "/devtools/browser/test" || !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
			errCh <- fmt.Errorf("unexpected websocket request: %s upgrade=%s", req.URL.Path, req.Header.Get("Upgrade"))
			return
		}
		acceptHash := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(acceptHash[:])
		_, err = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
		errCh <- err
	}()

	userDataDir := t.TempDir()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(userDataDir, "DevToolsActivePort"), []byte(port+"\n/devtools/browser/test\n"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}

	got, err := probeAutoConnectWithDesktop(context.Background(), ProbeOptions{AutoConnect: true, Channel: "stable", UserDataDir: userDataDir, ActiveProbe: true}, func(context.Context) availability.Result { return availability.Result{Allowed: true} })
	if err != nil {
		t.Fatalf("Probe returned error: %v", err)
	}
	if got.State != "cdp_available" || got.ConnectionMode != "auto_connect" || !got.WebSocketDebuggerURL {
		t.Fatalf("Probe() = %+v, want auto-connect availability", got)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("websocket server returned error: %v", err)
	}
}
