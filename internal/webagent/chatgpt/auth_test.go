package chatgpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/testsupport"
	"github.com/pankaj28843/cdp-cli/internal/webagent"
)

func TestAuthStatusHonorsBearerExpiry(t *testing.T) {
	now := time.Date(2026, 9, 26, 18, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name          string
		expiry        time.Time
		captureOffset time.Duration
		ready         bool
	}{
		{"expired", now.Add(-time.Minute), 0, false},
		{"expires now", now, 0, false},
		{"expires soon", now.Add(time.Minute), 0, true},
		{"long lived", now.Add(2 * time.Hour), 0, true},
		{"captured six hours ago", now.Add(2 * time.Hour), -6 * time.Hour, true},
		{"future capture", now.Add(2 * time.Hour), 10 * time.Minute, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := newReadTestStore(t, now.Add(test.captureOffset))
			template, err := store.LoadTemplate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			template.Headers["authorization"] = "Bearer synthetic." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, test.expiry.Unix()))) + ".synthetic"
			if err := store.SaveTemplate(context.Background(), template); err != nil {
				t.Fatal(err)
			}
			status := store.AuthStatus(context.Background(), now, DefaultAuthTTL)
			if status.Ready != test.ready || status.ExpiresAt != test.expiry.Format(time.RFC3339Nano) || status.Stale != !now.Before(test.expiry) || status.CapturedAt != template.CapturedAt {
				t.Fatalf("auth status = %+v, want ready=%v expiry=%s and unchanged capture time", status, test.ready, test.expiry)
			}
		})
	}
}

func TestAuthObserverAcceptsAuthenticatedBackendReadWithoutConversationHistory(t *testing.T) {
	url := Origin + "/backend-api/accounts/check/v4-2023-04-27"
	observer := authNetworkObserver{
		records: map[string]*authRequestRecord{"read": {
			Method: "GET", URL: url, ResponseURL: url, Status: 200,
			Headers:      map[string]any{"Authorization": "Bearer synthetic"},
			ExtraHeaders: map[string]any{"Cookie": "oai-client-auth-info=synthetic"},
		}},
		order: []string{"read"},
	}
	if _, ok := observer.selectRead(); !ok {
		t.Fatal("authenticated backend GET was ignored when no conversation GET occurred")
	}
	observer.records["read"].Status = 401
	if _, ok := observer.selectRead(); ok {
		t.Fatal("rejected backend GET was accepted as auth evidence")
	}
	observer.records["read"].Status = 200
	observer.records["read"].URL = Origin + "/api/unrelated"
	if _, ok := observer.selectRead(); ok {
		t.Fatal("non-backend GET was accepted as auth evidence")
	}
}

func TestAuthStatusPreservesEvidenceLimitsWithoutTokenExpiry(t *testing.T) {
	now := time.Date(2026, 9, 26, 18, 0, 0, 0, time.UTC)
	for _, authorization := range []string{
		"Bearer synthetic",
		"Bearer synthetic.!invalid!.synthetic",
		"Bearer synthetic." + base64.RawURLEncoding.EncodeToString([]byte(`{}`)) + ".synthetic",
		"Bearer synthetic." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":"invalid"}`)) + ".synthetic",
	} {
		for _, captureOffset := range []time.Duration{0, -2 * time.Hour, 10 * time.Minute} {
			store := newReadTestStore(t, now.Add(captureOffset))
			template, err := store.LoadTemplate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			template.Headers["authorization"] = authorization
			if err := store.SaveTemplate(context.Background(), template); err != nil {
				t.Fatal(err)
			}
			status := store.AuthStatus(context.Background(), now, DefaultAuthTTL)
			if status.Ready != (captureOffset == 0) || status.ExpiresAt != now.Add(captureOffset+DefaultAuthTTL).Format(time.RFC3339Nano) {
				t.Fatalf("capture offset %s: status = %+v", captureOffset, status)
			}
		}
	}
}

func TestRefreshAuthRequiresNewReadEvidence(t *testing.T) {
	now := time.Date(2026, 9, 26, 18, 0, 0, 0, time.UTC)
	for _, evidence := range []string{"missing", "observed", "event burst", "rejected", "foreign session", "missing cookie"} {
		t.Run(evidence, func(t *testing.T) {
			observed := evidence == "observed" || evidence == "event burst"
			capturedAt := now.Add(-2 * time.Hour)
			store := newReadTestStore(t, capturedAt)
			before, err := store.LoadTemplate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			client := newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
				return map[string]any{"signed_in": true, "signed_out": false}, nil
			})
			switch evidence {
			case "event burst":
				burst := make([]cdp.Event, 300)
				for index := range burst {
					burst[index] = cdp.Event{SessionID: "session-owned-1", Method: "Network.dataReceived"}
				}
				client.events = append(burst, client.events...)
			case "missing":
				client.events = nil
			case "rejected":
				client.events[1].Params = json.RawMessage(strings.Replace(string(client.events[1].Params), `"status":200`, `"status":401`, 1))
			case "foreign session":
				for index := range client.events {
					client.events[index].SessionID = "session-user-page"
				}
			case "missing cookie":
				client.events[0].Params = json.RawMessage(strings.Replace(string(client.events[0].Params), `"cookie":`, `"not-cookie":`, 1))
			}
			engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
			if err != nil {
				t.Fatal(err)
			}
			result := RefreshAuth(context.Background(), AuthRefreshConfig{
				BrowserConfig:      BrowserConfig{Client: client, Engine: engine, Journal: journal},
				Store:              store,
				ObservationTimeout: 150 * time.Millisecond,
				Now:                func() time.Time { return now },
				HTTPClient:         fixedHTTPClient(http.StatusUnauthorized, `{}`),
			})
			if result.OK != observed || result.Cleanup.State != webagent.CleanupClosed {
				t.Fatalf("refresh = %+v, want success=%v with owned target closed", result, observed)
			}
			if !observed && (result.Error == nil || result.Error.Code != "chatgpt_read_request_not_observed" || result.Error.ErrClass != "connection") {
				t.Fatalf("missing request error = %+v", result.Error)
			}
			template, err := store.LoadTemplate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if observed {
				capturedAt = now
			}
			if template.CapturedAt != capturedAt.Format(time.RFC3339Nano) {
				t.Fatalf("capture time = %s, want %s", template.CapturedAt, capturedAt)
			}
			if !observed {
				beforeJSON, _ := json.Marshal(before)
				afterJSON, _ := json.Marshal(template)
				if string(beforeJSON) != string(afterJSON) {
					t.Fatal("unsuccessful refresh changed the stored template")
				}
			}
		})
	}
}

func TestRefreshAuthValidatesRetainedReadWithFreshCookies(t *testing.T) {
	now := time.Now().UTC()
	store := newReadTestStore(t, now.Add(-2*time.Hour))
	client := &rotatingAuthReadBrowser{newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
		return map[string]any{"signed_in": true, "signed_out": false}, nil
	})}
	client.events = nil
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		if request.Method != http.MethodGet || request.URL.String() != Origin+ConversationListPath ||
			request.Header.Get("Cookie") != "__Secure-next-auth.session-token=after-native-read" {
			t.Fatalf("retained read used wrong request shape or stale cookie: method=%s path=%s cookie_fresh=%t", request.Method, request.URL.Path, request.Header.Get("Cookie") == "__Secure-next-auth.session-token=after-native-read")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"items":[]}`))}, nil
	})}
	result := RefreshAuth(context.Background(), AuthRefreshConfig{
		BrowserConfig: BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:         store, ObservationTimeout: 10 * time.Millisecond, Now: func() time.Time { return now }, HTTPClient: httpClient,
	})
	if !result.OK || requests != 1 || result.Cleanup.State != webagent.CleanupClosed {
		t.Fatalf("retained refresh: ok=%t requests=%d error=%+v cleanup=%s", result.OK, requests, result.Error, result.Cleanup.State)
	}
	template, err := store.LoadTemplate(context.Background())
	if err != nil || template.Source != "headed-cdp-retained-read-shape" || template.CapturedAt != now.Format(time.RFC3339Nano) || template.CookieHeader != "__Secure-next-auth.session-token=after-native-read" {
		t.Fatalf("retained template not refreshed safely: source=%s captured=%s cookie_fresh=%t err=%v", template.Source, template.CapturedAt, template.CookieHeader == "__Secure-next-auth.session-token=after-native-read", err)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshAuthRetainedReadFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"rejected", 401, `{}`}, {"invalid json", 200, `not-json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			store := newReadTestStore(t, now.Add(-2*time.Hour))
			before, err := store.LoadTemplate(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			client := &rotatingAuthReadBrowser{newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
				return map[string]any{"signed_in": true, "signed_out": false}, nil
			})}
			client.events = nil
			engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
			if err != nil {
				t.Fatal(err)
			}
			requests := 0
			httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			result := RefreshAuth(context.Background(), AuthRefreshConfig{
				BrowserConfig: BrowserConfig{Client: client, Engine: engine, Journal: journal},
				Store:         store, ObservationTimeout: 10 * time.Millisecond, Now: func() time.Time { return now }, HTTPClient: httpClient,
			})
			if result.OK || result.Error == nil || result.Error.Code != "chatgpt_read_request_not_observed" || requests != 1 {
				t.Fatalf("retained failure: ok=%t error=%+v requests=%d", result.OK, result.Error, requests)
			}
			after, err := store.LoadTemplate(context.Background())
			if err != nil || after.CapturedAt != before.CapturedAt {
				t.Fatalf("failed refresh changed stale template: %v", err)
			}
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRefreshAuthRetainedReadNeedsCurrentSessionCookie(t *testing.T) {
	now := time.Now().UTC()
	store := newReadTestStore(t, now.Add(-2*time.Hour))
	client := &noCookieAuthReadBrowser{newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
		return map[string]any{"signed_in": true, "signed_out": false}, nil
	})}
	client.events = nil
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, fmt.Errorf("unexpected request")
	})}
	result := RefreshAuth(context.Background(), AuthRefreshConfig{
		BrowserConfig: BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:         store, ObservationTimeout: 10 * time.Millisecond, HTTPClient: httpClient,
	})
	if result.OK || result.Error == nil || result.Error.Code != "chatgpt_read_request_not_observed" || requests != 0 {
		t.Fatalf("cookie-less retained refresh: ok=%t error=%+v requests=%d", result.OK, result.Error, requests)
	}
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
}

type noCookieAuthReadBrowser struct{ *authenticatedReadBrowser }

func (b *noCookieAuthReadBrowser) CallSession(ctx context.Context, sessionID, method string, params, result any) error {
	if method == "Network.getCookies" {
		return json.Unmarshal([]byte(`{"cookies":[]}`), result)
	}
	return b.authenticatedReadBrowser.CallSession(ctx, sessionID, method, params, result)
}

// A reload cancels the page's in-flight read. The native read can need eight
// seconds, so dividing a twelve-second total into three stages loses it.
func TestRefreshAuthWaitsForSlowNativeReadBeforeReload(t *testing.T) {
	client := &slowAuthReadBrowser{
		authenticatedReadBrowser: newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
			return map[string]any{"signed_in": true, "signed_out": false}, nil
		}),
	}
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	store := newReadTestStore(t, time.Now().Add(-2*time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result := RefreshAuth(ctx, AuthRefreshConfig{
		BrowserConfig: BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:         store,
	})
	if !result.OK || result.Cleanup.State != webagent.CleanupClosed {
		t.Fatalf("slow native read refresh = %+v", result)
	}
	_, _, reloads, _, _, _, _ := client.Snapshot()
	if len(reloads) != 0 {
		t.Fatalf("interrupted the native read with %d reloads", len(reloads))
	}
	template, err := store.LoadTemplate(ctx)
	if err != nil || template.Source != "headed-cdp-observed-read-request" {
		t.Fatalf("native read template source = %q, error = %v", template.Source, err)
	}
}

type slowAuthReadBrowser struct {
	*authenticatedReadBrowser
	readyAt time.Time
	delay   time.Duration
}

func TestRefreshAuthCapturesCookiesAfterNativeRead(t *testing.T) {
	client := &rotatingAuthReadBrowser{newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
		return map[string]any{"signed_in": true, "signed_out": false}, nil
	})}
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	store := newReadTestStore(t, time.Now().Add(-2*time.Hour))
	result := RefreshAuth(context.Background(), AuthRefreshConfig{
		BrowserConfig:      BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:              store,
		ObservationTimeout: time.Second,
	})
	if !result.OK || result.Cleanup.State != webagent.CleanupClosed {
		t.Fatalf("rotating session refresh = %+v", result)
	}
	template, err := store.LoadTemplate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if template.Cookies["__Secure-next-auth.session-token"] != "after-native-read" {
		t.Fatal("refresh saved the session cookie from before the native read")
	}
	if template.CookieHeader != "__Secure-next-auth.session-token=test-only" {
		t.Fatal("refresh changed the literal observed Cookie header")
	}
	if transcriptionCookieHeader(template) != "__Secure-next-auth.session-token=after-native-read" {
		t.Fatal("direct replay did not use the final session cookie")
	}
}

type rotatingAuthReadBrowser struct{ *authenticatedReadBrowser }

func (b *rotatingAuthReadBrowser) CallSession(ctx context.Context, sessionID, method string, params, result any) error {
	if method == "Network.getCookies" && len(b.events) == 0 {
		return json.Unmarshal([]byte(`{"cookies":[{"name":"__Secure-next-auth.session-token","value":"after-native-read"}]}`), result)
	}
	return b.authenticatedReadBrowser.CallSession(ctx, sessionID, method, params, result)
}

func (b *slowAuthReadBrowser) CallSession(ctx context.Context, sessionID, method string, params, result any) error {
	if method == "Page.navigate" || method == "Page.reload" {
		delay := b.delay
		if delay == 0 {
			delay = 8200 * time.Millisecond
		}
		b.readyAt = time.Now().Add(delay)
	}
	return b.authenticatedReadBrowser.CallSession(ctx, sessionID, method, params, result)
}

func (b *slowAuthReadBrowser) ReadEvent(ctx context.Context) (cdp.Event, error) {
	timer := time.NewTimer(time.Until(b.readyAt))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return cdp.Event{}, ctx.Err()
	case <-timer.C:
		return b.authenticatedReadBrowser.ReadEvent(ctx)
	}
}

// Successful authenticated traffic is evidence even while the composer is
// loading or its markup has changed. Never reload it just to prove UI readiness.
func TestRefreshAuthAcceptsFirstMatchingReadBeforeComposerReady(t *testing.T) {
	client := newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
		return map[string]any{"signed_in": false, "signed_out": false}, nil
	})
	for i := range client.events {
		client.events[i].Params = json.RawMessage(strings.ReplaceAll(string(client.events[i].Params),
			"/backend-api/conversations", "/backend-api/accounts/check/v4-2023-04-27"))
	}
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	store := newReadTestStore(t, time.Now().Add(-2*time.Hour))
	result := RefreshAuth(context.Background(), AuthRefreshConfig{
		BrowserConfig: BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:         store, ObservationTimeout: 150 * time.Millisecond,
	})
	if !result.OK || result.Cleanup.State != webagent.CleanupClosed {
		t.Fatalf("authenticated traffic with unready composer = %+v", result)
	}
	_, _, reloads, _, _, _, _ := client.Snapshot()
	if len(reloads) != 0 {
		t.Fatalf("reloaded before accepting first authenticated read: %v", reloads)
	}
	template, err := store.LoadTemplate(context.Background())
	if err != nil || template.URL != Origin+"/backend-api/accounts/check/v4-2023-04-27" {
		t.Fatalf("first matching backend read not retained: %q, %v", template.URL, err)
	}
}

func TestRefreshAuthDoesNotInterruptSlowPageWithReloads(t *testing.T) {
	client := &slowAuthReadBrowser{
		authenticatedReadBrowser: newAuthenticatedReadBrowser(func(string, *testsupport.Browser) (any, error) {
			return map[string]any{"signed_in": false, "signed_out": false}, nil
		}),
		delay: 400 * time.Millisecond,
	}
	engine, journal, err := testsupport.NewRuntime(t.TempDir(), client)
	if err != nil {
		t.Fatal(err)
	}
	result := RefreshAuth(context.Background(), AuthRefreshConfig{
		BrowserConfig:      BrowserConfig{Client: client, Engine: engine, Journal: journal},
		Store:              newReadTestStore(t, time.Now().Add(-2*time.Hour)),
		ObservationTimeout: time.Second,
	})
	if !result.OK {
		t.Fatalf("slow page refresh = %+v", result)
	}
	_, _, reloads, _, _, _, _ := client.Snapshot()
	if len(reloads) != 0 {
		t.Fatalf("interrupted native initialization: %v", reloads)
	}
}
