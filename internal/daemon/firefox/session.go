// Package firefox owns isolated Firefox sessions used by the local daemon.
package firefox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/processgroup"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

type session struct {
	base    string
	id      string
	http    *http.Client
	socket  *websocket.Conn
	nextID  int
	onEvent func(string, json.RawMessage)
}

func ownSession(ctx context.Context, driver, browser string, run func(*session) error) (returnErr error) {
	profileRoot, err := os.MkdirTemp("", "cdp-firefox-")
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(profileRoot)) }()
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	command, err := processgroup.StartWithOptions(driver,
		[]string{"--host", "127.0.0.1", "--port", "0", "--websocket-port", "0",
			"--profile-root", profileRoot, "--allow-system-access"},
		processgroup.Options{Stdout: writer})
	_ = writer.Close()
	if err != nil {
		return fmt.Errorf("start owned geckodriver: %w", err)
	}
	defer func() {
		processgroup.Terminate(command)
		_ = command.Wait()
	}()
	ready := make(chan string, 1)
	go findDriverAddress(reader, ready)
	var address string
	select {
	case <-ctx.Done():
		return ctx.Err()
	case address = <-ready:
		if address == "" {
			return errors.New("geckodriver exited before announcing its loopback endpoint")
		}
	}

	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("geckodriver sent an unexpected redirect")
	}}
	s := &session{base: "http://" + address, http: client}
	options := map[string]any{"args": []string{"-headless"}}
	if browser != "" {
		options["binary"] = browser
	}
	var created struct {
		SessionID    string `json:"sessionId"`
		Capabilities struct {
			WebSocketURL string `json:"webSocketUrl"`
		} `json:"capabilities"`
	}
	if err := s.classic(ctx, http.MethodPost, "/session", map[string]any{
		"capabilities": map[string]any{"alwaysMatch": map[string]any{
			"browserName": "firefox", "webSocketUrl": true, "moz:firefoxOptions": options,
		}},
	}, &created); err != nil {
		return err
	}
	if created.SessionID == "" {
		return errors.New("geckodriver omitted the owned Firefox session ID")
	}
	s.id = created.SessionID
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
		defer cancel()
		returnErr = errors.Join(returnErr, s.classic(cleanup, http.MethodDelete, s.route(""), nil, nil))
	}()
	endpoint, err := url.Parse(created.Capabilities.WebSocketURL)
	if err != nil || endpoint.Scheme != "ws" || endpoint.User != nil || !isLoopbackEndpoint(endpoint.Host) {
		return errors.New("geckodriver returned a non-loopback Firefox BiDi endpoint")
	}
	s.socket, _, err = websocket.Dial(ctx, endpoint.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return fmt.Errorf("attach to owned Firefox BiDi: %w", err)
	}
	defer s.socket.Close(websocket.StatusNormalClosure, "")
	s.socket.SetReadLimit(32 << 20)
	return run(s)
}

func findDriverAddress(reader io.Reader, ready chan<- string) {
	defer close(ready)
	scanner := bufio.NewScanner(reader)
	const marker = "Listening on "
	for scanner.Scan() {
		if _, address, ok := strings.Cut(scanner.Text(), marker); ok && isLoopbackEndpoint(address) {
			ready <- address
			_, _ = io.Copy(io.Discard, reader)
			return
		}
	}
}

func isLoopbackEndpoint(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	ip := net.ParseIP(host)
	return err == nil && portErr == nil && number != 0 && ip != nil && ip.IsLoopback()
}

func (s *session) route(suffix string) string {
	return "/session/" + url.PathEscape(s.id) + suffix
}

func (s *session) classic(ctx context.Context, method, route string, params, result any) error {
	var body io.Reader
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.base+route, body)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := s.http.Do(request)
	if err != nil {
		return fmt.Errorf("Firefox WebDriver %s %s: %w", method, filepath.Base(route), err)
	}
	defer response.Body.Close()
	var envelope struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("decode Firefox WebDriver response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Code string `json:"error"`
		}
		_ = json.Unmarshal(envelope.Value, &failure)
		return fmt.Errorf("Firefox WebDriver %s %s returned HTTP %d (%s)", method, filepath.Base(route), response.StatusCode, failure.Code)
	}
	if result != nil {
		return json.Unmarshal(envelope.Value, result)
	}
	return nil
}

func (s *session) bidi(ctx context.Context, method string, params, result any) error {
	s.nextID++
	request := struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{s.nextID, method, params}
	if err := wsjson.Write(ctx, s.socket, request); err != nil {
		return fmt.Errorf("Firefox BiDi %s: %w", method, err)
	}
	for {
		var frame struct {
			ID     int             `json:"id"`
			Type   string          `json:"type"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  string          `json:"error"`
		}
		if err := wsjson.Read(ctx, s.socket, &frame); err != nil {
			return fmt.Errorf("Firefox BiDi %s: %w", method, err)
		}
		if frame.Type == "event" {
			if s.onEvent != nil {
				s.onEvent(frame.Method, frame.Params)
			}
			continue
		}
		if frame.ID != request.ID {
			return fmt.Errorf("Firefox BiDi %s returned an unexpected reply ID", method)
		}
		if frame.Type != "success" {
			return fmt.Errorf("Firefox BiDi %s failed (%s)", method, frame.Error)
		}
		if result != nil {
			return json.Unmarshal(frame.Result, result)
		}
		return nil
	}
}
