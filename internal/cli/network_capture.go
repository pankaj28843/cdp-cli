package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/artifacts"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

type networkRequest struct {
	FrameID           string  `json:"-"`
	ID                string  `json:"id"`
	URL               string  `json:"url,omitempty"`
	Method            string  `json:"method,omitempty"`
	ResourceType      string  `json:"resource_type,omitempty"`
	Status            int     `json:"status,omitempty"`
	StatusText        string  `json:"status_text,omitempty"`
	MimeType          string  `json:"mime_type,omitempty"`
	Failed            bool    `json:"failed"`
	ErrorText         string  `json:"error_text,omitempty"`
	Canceled          bool    `json:"canceled,omitempty"`
	EncodedDataLength float64 `json:"encoded_data_length,omitempty"`
}

type networkCaptureOptions struct {
	Wait                  time.Duration
	Limit                 int
	IncludeHeaders        bool
	IncludeInitiators     bool
	IncludeTiming         bool
	IncludePostData       bool
	BodyKinds             map[string]bool
	BodyLimit             int
	IncludeWebSockets     bool
	WebSocketPayloads     bool
	WebSocketPayloadLimit int
	AfterEnable           func() error
}

type networkCaptureRecord struct {
	ID                 string                   `json:"id"`
	URL                string                   `json:"url,omitempty"`
	Method             string                   `json:"method,omitempty"`
	ResourceType       string                   `json:"resource_type,omitempty"`
	DocumentURL        string                   `json:"document_url,omitempty"`
	LoaderID           string                   `json:"loader_id,omitempty"`
	Timestamp          float64                  `json:"timestamp,omitempty"`
	WallTime           float64                  `json:"wall_time,omitempty"`
	RequestHeaders     map[string]any           `json:"request_headers,omitempty"`
	RequestPostData    *networkCaptureBody      `json:"request_post_data,omitempty"`
	RequestHasPostData bool                     `json:"-"`
	ResponseHeaders    map[string]any           `json:"response_headers,omitempty"`
	Status             int                      `json:"status,omitempty"`
	StatusText         string                   `json:"status_text,omitempty"`
	MimeType           string                   `json:"mime_type,omitempty"`
	Protocol           string                   `json:"protocol,omitempty"`
	RemoteIPAddress    string                   `json:"remote_ip_address,omitempty"`
	RemotePort         int                      `json:"remote_port,omitempty"`
	ConnectionID       float64                  `json:"connection_id,omitempty"`
	ConnectionReused   bool                     `json:"connection_reused,omitempty"`
	FromDiskCache      bool                     `json:"from_disk_cache,omitempty"`
	FromServiceWorker  bool                     `json:"from_service_worker,omitempty"`
	EncodedDataLength  float64                  `json:"encoded_data_length,omitempty"`
	DecodedBodyLength  float64                  `json:"decoded_body_length,omitempty"`
	Initiator          json.RawMessage          `json:"initiator,omitempty"`
	Timing             json.RawMessage          `json:"timing,omitempty"`
	Redirects          []networkCaptureRecord   `json:"redirects,omitempty"`
	Body               *networkCaptureBody      `json:"body,omitempty"`
	Failed             bool                     `json:"failed"`
	ErrorText          string                   `json:"error_text,omitempty"`
	Canceled           bool                     `json:"canceled,omitempty"`
	WebSocket          *networkWebSocketCapture `json:"websocket,omitempty"`
}

type networkWebSocketCapture struct {
	RequestID       string                  `json:"request_id"`
	URL             string                  `json:"url,omitempty"`
	Initiator       json.RawMessage         `json:"initiator,omitempty"`
	RequestHeaders  map[string]any          `json:"request_headers,omitempty"`
	ResponseHeaders map[string]any          `json:"response_headers,omitempty"`
	Status          int                     `json:"status,omitempty"`
	StatusText      string                  `json:"status_text,omitempty"`
	Frames          []networkWebSocketFrame `json:"frames,omitempty"`
	Errors          []networkWebSocketError `json:"errors,omitempty"`
	Closed          bool                    `json:"closed,omitempty"`
	CreatedAt       float64                 `json:"created_at,omitempty"`
	ClosedAt        float64                 `json:"closed_at,omitempty"`
}

type networkWebSocketFrame struct {
	Direction string              `json:"direction"`
	Opcode    float64             `json:"opcode,omitempty"`
	Mask      bool                `json:"mask,omitempty"`
	Payload   *networkCaptureBody `json:"payload,omitempty"`
	Timestamp float64             `json:"timestamp,omitempty"`
}

type networkWebSocketError struct {
	ErrorMessage string  `json:"error_message"`
	Timestamp    float64 `json:"timestamp,omitempty"`
}

type networkCaptureBody struct {
	Text          string `json:"text,omitempty"`
	Base64Encoded bool   `json:"base64_encoded,omitempty"`
	Bytes         int    `json:"bytes"`
	Truncated     bool   `json:"truncated,omitempty"`
	OmittedReason string `json:"omitted_reason,omitempty"`
	limit         int
}

func collectNetworkRequests(ctx context.Context, client browserEventClient, sessionID string, wait time.Duration, limit int, failedOnly bool, afterEnable ...func() error) ([]networkRequest, bool, error) {
	if err := client.CallSession(ctx, sessionID, "Network.enable", map[string]any{}, nil); err != nil {
		return nil, false, err
	}
	if len(afterEnable) > 0 && afterEnable[0] != nil {
		if err := afterEnable[0](); err != nil {
			return nil, false, err
		}
	}

	requestsByID := map[string]*networkRequest{}
	var order []string
	addEvent := func(event cdp.Event) {
		if event.SessionID != "" && event.SessionID != sessionID {
			return
		}
		req, ok := networkRequestFromEvent(event)
		if !ok || req.ID == "" {
			return
		}
		existing, ok := requestsByID[req.ID]
		if !ok {
			copyReq := req
			requestsByID[req.ID] = &copyReq
			order = append(order, req.ID)
			return
		}
		mergeNetworkRequest(existing, req)
	}
	events, err := client.DrainSessionEvents(ctx, sessionID)
	if err != nil {
		return nil, false, err
	}
	for _, event := range events {
		addEvent(event)
	}
	if wait > 0 {
		eventCtx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		for {
			event, err := client.ReadSessionEvent(eventCtx, sessionID)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(eventCtx.Err(), context.DeadlineExceeded) {
					break
				}
				return nil, false, err
			}
			addEvent(event)
		}
	}
	// A timed daemon read can return its deadline while the browser read loop
	// is still moving events into the daemon buffer. Recover that already
	// observed tail without extending the caller's requested wait window.
	events, err = client.DrainSessionEvents(ctx, sessionID)
	if err != nil {
		return nil, false, err
	}
	for _, event := range events {
		addEvent(event)
	}

	requests := make([]networkRequest, 0, len(order))
	for _, id := range order {
		req := *requestsByID[id]
		if failedOnly && !requestFailed(req) {
			continue
		}
		requests = append(requests, req)
	}
	truncated := false
	if limit > 0 && len(requests) > limit {
		requests = requests[:limit]
		truncated = true
	}
	return requests, truncated, nil
}

func collectNetworkCapture(ctx context.Context, client browserEventClient, sessionID string, opts networkCaptureOptions) ([]networkCaptureRecord, bool, []map[string]string, error) {
	enableParams := map[string]any{}
	if opts.BodyLimit > 0 {
		enableParams["maxPostDataSize"] = opts.BodyLimit
	}
	if err := client.CallSession(ctx, sessionID, "Network.enable", enableParams, nil); err != nil {
		return nil, false, nil, err
	}
	collectorErrors := []map[string]string{}
	if opts.AfterEnable != nil {
		if err := opts.AfterEnable(); err != nil {
			collectorErrors = append(collectorErrors, collectorError("trigger", err))
		}
	}

	recordsByID := map[string]*networkCaptureRecord{}
	var order []string
	ensure := func(id string) *networkCaptureRecord {
		record, ok := recordsByID[id]
		if !ok {
			record = &networkCaptureRecord{ID: id}
			recordsByID[id] = record
			order = append(order, id)
		}
		return record
	}
	addEvent := func(event cdp.Event) {
		if event.SessionID != "" && event.SessionID != sessionID {
			return
		}
		switch event.Method {
		case "Network.requestWillBeSent":
			mergeCaptureRequestWillBeSent(event.Params, ensure, opts)
		case "Network.requestWillBeSentExtraInfo":
			if opts.IncludeHeaders {
				mergeCaptureRequestExtraInfo(event.Params, ensure)
			}
		case "Network.responseReceived":
			mergeCaptureResponseReceived(event.Params, ensure, opts)
		case "Network.responseReceivedExtraInfo":
			if opts.IncludeHeaders {
				mergeCaptureResponseExtraInfo(event.Params, ensure)
			}
		case "Network.loadingFinished":
			mergeCaptureLoadingFinished(event.Params, ensure)
		case "Network.loadingFailed":
			mergeCaptureLoadingFailed(event.Params, ensure)
		case "Network.webSocketCreated":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketCreated(event.Params, ensure, opts)
			}
		case "Network.webSocketWillSendHandshakeRequest":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketWillSendHandshakeRequest(event.Params, ensure, opts)
			}
		case "Network.webSocketHandshakeResponseReceived":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketHandshakeResponseReceived(event.Params, ensure, opts)
			}
		case "Network.webSocketFrameSent":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketFrame(event.Params, ensure, opts, "sent")
			}
		case "Network.webSocketFrameReceived":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketFrame(event.Params, ensure, opts, "received")
			}
		case "Network.webSocketFrameError":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketFrameError(event.Params, ensure)
			}
		case "Network.webSocketClosed":
			if opts.IncludeWebSockets {
				mergeCaptureWebSocketClosed(event.Params, ensure)
			}
		}
	}
	events, err := client.DrainSessionEvents(ctx, sessionID)
	if err != nil {
		return nil, false, nil, err
	}
	for _, event := range events {
		addEvent(event)
	}
	if opts.Wait > 0 {
		eventCtx, cancel := context.WithTimeout(ctx, opts.Wait)
		defer cancel()
		for {
			event, err := client.ReadSessionEvent(eventCtx, sessionID)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(eventCtx.Err(), context.DeadlineExceeded) {
					break
				}
				return nil, false, nil, err
			}
			addEvent(event)
		}
	}
	// The final timed RPC may race the daemon's browser-event reader. Drain
	// the exact session once more so events that arrived during that boundary
	// are retained without consuming another target's events.
	events, err = client.DrainSessionEvents(ctx, sessionID)
	if err != nil {
		return nil, false, nil, err
	}
	for _, event := range events {
		addEvent(event)
	}

	for _, id := range order {
		record := recordsByID[id]
		if opts.IncludePostData && record.RequestHasPostData {
			if err := enrichRequestPostData(ctx, client, sessionID, record, opts.BodyLimit); err != nil {
				collectorErrors = append(collectorErrors, collectorError("request_post_data", err))
			}
		}
		if len(opts.BodyKinds) > 0 && shouldCaptureResponseBody(*record, opts.BodyKinds) {
			if err := enrichResponseBody(ctx, client, sessionID, record, opts.BodyLimit); err != nil {
				collectorErrors = append(collectorErrors, collectorError("response_body", err))
			}
		}
	}

	records := make([]networkCaptureRecord, 0, len(order))
	for _, id := range order {
		records = append(records, *recordsByID[id])
	}
	truncated := false
	if opts.Limit > 0 && len(records) > opts.Limit {
		records = records[:opts.Limit]
		truncated = true
	}
	return records, truncated, collectorErrors, nil
}

func networkCaptureHAR(records []networkCaptureRecord) map[string]any {
	entries := make([]map[string]any, 0, len(records))
	for _, record := range records {
		if record.WebSocket != nil {
			continue
		}
		entry := map[string]any{
			"startedDateTime": harStartedDateTime(record.WallTime),
			"time":            0,
			"request":         networkCaptureHARRequest(record),
			"response":        networkCaptureHARResponse(record),
			"cache":           map[string]any{},
			"timings":         networkCaptureHARTimings(record),
		}
		if record.RemoteIPAddress != "" {
			entry["serverIPAddress"] = record.RemoteIPAddress
		}
		if record.ConnectionID != 0 {
			entry["connection"] = fmt.Sprintf("%.0f", record.ConnectionID)
		}
		entries = append(entries, entry)
	}
	return map[string]any{
		"log": map[string]any{
			"version": "1.2",
			"creator": map[string]any{
				"name":    "cdp-cli",
				"version": "dev",
			},
			"entries": entries,
		},
	}
}

func networkCaptureHARRequest(record networkCaptureRecord) map[string]any {
	request := map[string]any{
		"method":      firstNonEmpty(record.Method, "GET"),
		"url":         record.URL,
		"httpVersion": firstNonEmpty(record.Protocol, "HTTP/1.1"),
		"headers":     harHeaders(record.RequestHeaders),
		"queryString": harQueryString(record.URL),
		"headersSize": -1,
		"bodySize":    -1,
	}
	if record.RequestPostData != nil && record.RequestPostData.Text != "" {
		request["postData"] = map[string]any{
			"mimeType": "text/plain",
			"text":     record.RequestPostData.Text,
		}
		request["bodySize"] = record.RequestPostData.Bytes
	}
	return request
}

func networkCaptureHARResponse(record networkCaptureRecord) map[string]any {
	content := map[string]any{
		"size":     int(record.DecodedBodyLength),
		"mimeType": record.MimeType,
	}
	if record.Body != nil {
		content["size"] = record.Body.Bytes
		if record.Body.Text != "" {
			content["text"] = record.Body.Text
		}
		if record.Body.Base64Encoded {
			content["encoding"] = "base64"
		}
	}
	return map[string]any{
		"status":      record.Status,
		"statusText":  record.StatusText,
		"httpVersion": firstNonEmpty(record.Protocol, "HTTP/1.1"),
		"headers":     harHeaders(record.ResponseHeaders),
		"content":     content,
		"redirectURL": "",
		"headersSize": -1,
		"bodySize":    int(record.EncodedDataLength),
	}
}

func networkCaptureHARTimings(record networkCaptureRecord) map[string]any {
	blocked := 0
	if record.FromDiskCache || record.FromServiceWorker {
		blocked = -1
	}
	return map[string]any{
		"blocked": blocked,
		"dns":     -1,
		"connect": -1,
		"send":    0,
		"wait":    0,
		"receive": 0,
		"ssl":     -1,
	}
}

func harHeaders(headers map[string]any) []map[string]string {
	out := make([]map[string]string, 0, len(headers))
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, map[string]string{"name": name, "value": fmt.Sprint(headers[name])})
	}
	return out
}

func harQueryString(rawURL string) []map[string]string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return []map[string]string{}
	}
	values := parsed.Query()
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]map[string]string, 0, len(names))
	for _, name := range names {
		for _, value := range values[name] {
			out = append(out, map[string]string{"name": name, "value": value})
		}
	}
	return out
}

func harStartedDateTime(wallTime float64) string {
	if wallTime <= 0 {
		return time.Unix(0, 0).UTC().Format(time.RFC3339Nano)
	}
	sec, frac := mathModf(wallTime)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC().Format(time.RFC3339Nano)
}

func mathModf(f float64) (float64, float64) {
	sec := float64(int64(f))
	return sec, f - sec
}

func mergeCaptureRequestWillBeSent(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions) {
	var params struct {
		RequestID        string          `json:"requestId"`
		LoaderID         string          `json:"loaderId"`
		DocumentURL      string          `json:"documentURL"`
		Type             string          `json:"type"`
		Timestamp        float64         `json:"timestamp"`
		WallTime         float64         `json:"wallTime"`
		Initiator        json.RawMessage `json:"initiator"`
		RedirectResponse json.RawMessage `json:"redirectResponse"`
		Request          struct {
			URL         string         `json:"url"`
			Method      string         `json:"method"`
			Headers     map[string]any `json:"headers"`
			HasPostData bool           `json:"hasPostData"`
			PostData    string         `json:"postData"`
		} `json:"request"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	if len(params.RedirectResponse) > 0 && string(params.RedirectResponse) != "null" {
		if redirect := captureRedirectFromResponse(params.RedirectResponse, opts); redirect.Status != 0 || redirect.URL != "" {
			record.Redirects = append(record.Redirects, redirect)
		}
	}
	record.URL = params.Request.URL
	record.Method = params.Request.Method
	record.ResourceType = params.Type
	record.DocumentURL = params.DocumentURL
	record.LoaderID = params.LoaderID
	record.Timestamp = params.Timestamp
	record.WallTime = params.WallTime
	record.RequestHasPostData = params.Request.HasPostData || params.Request.PostData != ""
	if opts.IncludeHeaders && len(params.Request.Headers) > 0 {
		record.RequestHeaders = params.Request.Headers
	}
	if opts.IncludePostData && params.Request.PostData != "" {
		record.RequestPostData = captureBody(params.Request.PostData, false, opts.BodyLimit)
	}
	if opts.IncludeInitiators && len(params.Initiator) > 0 && string(params.Initiator) != "null" {
		record.Initiator = params.Initiator
	}
}

func captureRedirectFromResponse(raw json.RawMessage, opts networkCaptureOptions) networkCaptureRecord {
	var response struct {
		URL          string          `json:"url"`
		Status       int             `json:"status"`
		StatusText   string          `json:"statusText"`
		Headers      map[string]any  `json:"headers"`
		MimeType     string          `json:"mimeType"`
		Protocol     string          `json:"protocol"`
		RemoteIP     string          `json:"remoteIPAddress"`
		RemotePort   int             `json:"remotePort"`
		Timing       json.RawMessage `json:"timing"`
		EncodedBytes float64         `json:"encodedDataLength"`
	}
	_ = json.Unmarshal(raw, &response)
	redirect := networkCaptureRecord{
		URL:               response.URL,
		Status:            response.Status,
		StatusText:        response.StatusText,
		MimeType:          response.MimeType,
		Protocol:          response.Protocol,
		RemoteIPAddress:   response.RemoteIP,
		RemotePort:        response.RemotePort,
		EncodedDataLength: response.EncodedBytes,
	}
	if opts.IncludeHeaders {
		redirect.ResponseHeaders = response.Headers
	}
	if opts.IncludeTiming {
		redirect.Timing = response.Timing
	}
	return redirect
}

func mergeCaptureRequestExtraInfo(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID string         `json:"requestId"`
		Headers   map[string]any `json:"headers"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	if len(params.Headers) > 0 {
		ensure(params.RequestID).RequestHeaders = params.Headers
	}
}

func mergeCaptureResponseReceived(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions) {
	var params struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		Response  struct {
			URL               string          `json:"url"`
			Status            int             `json:"status"`
			StatusText        string          `json:"statusText"`
			Headers           map[string]any  `json:"headers"`
			MimeType          string          `json:"mimeType"`
			Protocol          string          `json:"protocol"`
			RemoteIPAddress   string          `json:"remoteIPAddress"`
			RemotePort        int             `json:"remotePort"`
			ConnectionID      float64         `json:"connectionId"`
			ConnectionReused  bool            `json:"connectionReused"`
			FromDiskCache     bool            `json:"fromDiskCache"`
			FromServiceWorker bool            `json:"fromServiceWorker"`
			EncodedDataLength float64         `json:"encodedDataLength"`
			Timing            json.RawMessage `json:"timing"`
		} `json:"response"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = firstNonEmpty(record.ResourceType, params.Type)
	record.URL = firstNonEmpty(params.Response.URL, record.URL)
	record.Status = params.Response.Status
	record.StatusText = params.Response.StatusText
	record.MimeType = params.Response.MimeType
	record.Protocol = params.Response.Protocol
	record.RemoteIPAddress = params.Response.RemoteIPAddress
	record.RemotePort = params.Response.RemotePort
	record.ConnectionID = params.Response.ConnectionID
	record.ConnectionReused = params.Response.ConnectionReused
	record.FromDiskCache = params.Response.FromDiskCache
	record.FromServiceWorker = params.Response.FromServiceWorker
	record.EncodedDataLength = params.Response.EncodedDataLength
	if opts.IncludeHeaders && len(params.Response.Headers) > 0 {
		record.ResponseHeaders = params.Response.Headers
	}
	if opts.IncludeTiming && len(params.Response.Timing) > 0 && string(params.Response.Timing) != "null" {
		record.Timing = params.Response.Timing
	}
}

func mergeCaptureResponseExtraInfo(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID  string         `json:"requestId"`
		StatusCode int            `json:"statusCode"`
		Headers    map[string]any `json:"headers"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	if params.StatusCode != 0 {
		record.Status = params.StatusCode
	}
	if len(params.Headers) > 0 {
		record.ResponseHeaders = params.Headers
	}
}

func mergeCaptureLoadingFinished(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID         string  `json:"requestId"`
		EncodedDataLength float64 `json:"encodedDataLength"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	ensure(params.RequestID).EncodedDataLength = params.EncodedDataLength
}

func mergeCaptureLoadingFailed(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		ErrorText string `json:"errorText"`
		Canceled  bool   `json:"canceled"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = firstNonEmpty(record.ResourceType, params.Type)
	record.Failed = true
	record.ErrorText = params.ErrorText
	record.Canceled = params.Canceled
}

func enrichRequestPostData(ctx context.Context, client browserEventClient, sessionID string, record *networkCaptureRecord, bodyLimit int) error {
	if record.RequestPostData != nil {
		return nil
	}
	var result struct {
		PostData string `json:"postData"`
	}
	err := client.CallSession(ctx, sessionID, "Network.getRequestPostData", map[string]any{"requestId": record.ID}, &result)
	if err != nil {
		record.RequestPostData = &networkCaptureBody{OmittedReason: err.Error()}
		return nil
	}
	record.RequestPostData = captureBody(result.PostData, false, bodyLimit)
	return nil
}

func enrichResponseBody(ctx context.Context, client browserEventClient, sessionID string, record *networkCaptureRecord, bodyLimit int) error {
	var result struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	err := client.CallSession(ctx, sessionID, "Network.getResponseBody", map[string]any{"requestId": record.ID}, &result)
	if err != nil {
		record.Body = &networkCaptureBody{OmittedReason: err.Error()}
		return nil
	}
	record.Body = captureBody(result.Body, result.Base64Encoded, bodyLimit)
	if !result.Base64Encoded {
		record.DecodedBodyLength = float64(record.Body.Bytes)
	}
	return nil
}

func mergeCaptureWebSocketCreated(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions) {
	var params struct {
		RequestID string          `json:"requestId"`
		URL       string          `json:"url"`
		Initiator json.RawMessage `json:"initiator"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	record.URL = params.URL
	ws := ensureWebSocket(record, params.RequestID)
	ws.URL = params.URL
	if opts.IncludeInitiators && len(params.Initiator) > 0 && string(params.Initiator) != "null" {
		ws.Initiator = params.Initiator
	}
}

func mergeCaptureWebSocketWillSendHandshakeRequest(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions) {
	var params struct {
		RequestID string  `json:"requestId"`
		Timestamp float64 `json:"timestamp"`
		WallTime  float64 `json:"wallTime"`
		Request   struct {
			Headers map[string]any `json:"headers"`
		} `json:"request"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	record.Timestamp = params.Timestamp
	record.WallTime = params.WallTime
	ws := ensureWebSocket(record, params.RequestID)
	ws.CreatedAt = params.Timestamp
	if opts.IncludeHeaders && len(params.Request.Headers) > 0 {
		ws.RequestHeaders = params.Request.Headers
	}
}

func mergeCaptureWebSocketHandshakeResponseReceived(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions) {
	var params struct {
		RequestID string `json:"requestId"`
		Response  struct {
			Status     int            `json:"status"`
			StatusText string         `json:"statusText"`
			Headers    map[string]any `json:"headers"`
		} `json:"response"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	ws := ensureWebSocket(record, params.RequestID)
	ws.Status = params.Response.Status
	ws.StatusText = params.Response.StatusText
	if opts.IncludeHeaders && len(params.Response.Headers) > 0 {
		ws.ResponseHeaders = params.Response.Headers
	}
}

func mergeCaptureWebSocketFrame(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord, opts networkCaptureOptions, direction string) {
	var params struct {
		RequestID string  `json:"requestId"`
		Timestamp float64 `json:"timestamp"`
		Response  struct {
			Opcode      float64 `json:"opcode"`
			Mask        bool    `json:"mask"`
			PayloadData string  `json:"payloadData"`
		} `json:"response"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	frame := networkWebSocketFrame{Direction: direction, Opcode: params.Response.Opcode, Mask: params.Response.Mask, Timestamp: params.Timestamp}
	if opts.WebSocketPayloads {
		frame.Payload = captureBody(params.Response.PayloadData, false, opts.WebSocketPayloadLimit)
	}
	ws := ensureWebSocket(record, params.RequestID)
	ws.Frames = append(ws.Frames, frame)
}

func mergeCaptureWebSocketFrameError(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID    string  `json:"requestId"`
		Timestamp    float64 `json:"timestamp"`
		ErrorMessage string  `json:"errorMessage"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	ws := ensureWebSocket(record, params.RequestID)
	ws.Errors = append(ws.Errors, networkWebSocketError{ErrorMessage: params.ErrorMessage, Timestamp: params.Timestamp})
}

func mergeCaptureWebSocketClosed(paramsRaw json.RawMessage, ensure func(string) *networkCaptureRecord) {
	var params struct {
		RequestID string  `json:"requestId"`
		Timestamp float64 `json:"timestamp"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil || params.RequestID == "" {
		return
	}
	record := ensure(params.RequestID)
	record.ResourceType = "WebSocket"
	ws := ensureWebSocket(record, params.RequestID)
	ws.Closed = true
	ws.ClosedAt = params.Timestamp
}

func ensureWebSocket(record *networkCaptureRecord, requestID string) *networkWebSocketCapture {
	if record.WebSocket == nil {
		record.WebSocket = &networkWebSocketCapture{RequestID: requestID}
	}
	return record.WebSocket
}

func captureBody(text string, base64Encoded bool, limit int) *networkCaptureBody {
	bytes := len([]byte(text))
	return &networkCaptureBody{Text: text, Base64Encoded: base64Encoded, Bytes: bytes, limit: limit}
}

func parseBodyKinds(includeBodies string) map[string]bool {
	set := parseCSVSet(includeBodies)
	if set["all"] {
		return parseCSVSet("json,text,base64")
	}
	if set["none"] {
		return map[string]bool{}
	}
	return set
}

func invalidBodyKinds(kinds map[string]bool) []string {
	var invalid []string
	for kind := range kinds {
		if kind != "json" && kind != "text" && kind != "base64" && kind != "all" && kind != "none" {
			invalid = append(invalid, kind)
		}
	}
	sort.Strings(invalid)
	return invalid
}

func shouldCaptureResponseBody(record networkCaptureRecord, kinds map[string]bool) bool {
	if len(kinds) == 0 || record.Failed {
		return false
	}
	mime := strings.ToLower(record.MimeType)
	if kinds["base64"] {
		return true
	}
	if kinds["json"] && strings.Contains(mime, "json") {
		return true
	}
	if kinds["text"] && (strings.HasPrefix(mime, "text/") || strings.Contains(mime, "javascript") || strings.Contains(mime, "xml")) {
		return true
	}
	return false
}

func applyNetworkCaptureRedaction(records []networkCaptureRecord, redactor *artifacts.Redactor) {
	for i := range records {
		redactCaptureRecord(&records[i], redactor, "requests")
	}
}

func redactCaptureRecord(record *networkCaptureRecord, redactor *artifacts.Redactor, prefix string) {
	record.URL = redactor.URL(record.URL, prefix+".url")
	record.DocumentURL = redactor.URL(record.DocumentURL, prefix+".document_url")
	record.RequestHeaders = redactor.HeaderMap(record.RequestHeaders, prefix+".request_headers")
	record.ResponseHeaders = redactor.HeaderMap(record.ResponseHeaders, prefix+".response_headers")
	if record.RequestPostData != nil && record.RequestPostData.Text != "" {
		redactAndBoundCaptureBody(record.RequestPostData, redactor, prefix+".request_post_data.text")
	}
	if record.Body != nil && record.Body.Text != "" {
		redactAndBoundCaptureBody(record.Body, redactor, prefix+".body.text")
	}
	if record.WebSocket != nil {
		record.WebSocket.URL = redactor.URL(record.WebSocket.URL, prefix+".websocket.url")
		record.WebSocket.RequestHeaders = redactor.HeaderMap(record.WebSocket.RequestHeaders, prefix+".websocket.request_headers")
		record.WebSocket.ResponseHeaders = redactor.HeaderMap(record.WebSocket.ResponseHeaders, prefix+".websocket.response_headers")
		for i := range record.WebSocket.Frames {
			if record.WebSocket.Frames[i].Payload != nil && record.WebSocket.Frames[i].Payload.Text != "" {
				redactAndBoundCaptureBody(record.WebSocket.Frames[i].Payload, redactor, prefix+".websocket.frames.payload.text")
			}
		}
	}
	for i := range record.Redirects {
		redactCaptureRecord(&record.Redirects[i], redactor, prefix+".redirects")
	}
}

func redactAndBoundCaptureBody(body *networkCaptureBody, redactor *artifacts.Redactor, field string) {
	if body == nil {
		return
	}
	if redactor != nil && redactor.Mode() != artifacts.ModeNone {
		body.Text = redactor.BodyText(body.Text, field)
	}
	if body.limit > 0 && len([]byte(body.Text)) > body.limit {
		body.Text = string([]byte(body.Text)[:body.limit])
		body.Truncated = true
	}
}

func networkRequestFromEvent(event cdp.Event) (networkRequest, bool) {
	switch event.Method {
	case "Network.requestWillBeSent":
		var params struct {
			RequestID string `json:"requestId"`
			FrameID   string `json:"frameId"`
			Type      string `json:"type"`
			Request   struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil {
			return networkRequest{}, false
		}
		return networkRequest{ID: params.RequestID, FrameID: params.FrameID, URL: params.Request.URL, Method: params.Request.Method, ResourceType: params.Type}, true
	case "Network.responseReceived":
		var params struct {
			RequestID string `json:"requestId"`
			FrameID   string `json:"frameId"`
			Type      string `json:"type"`
			Response  struct {
				URL        string `json:"url"`
				Status     int    `json:"status"`
				StatusText string `json:"statusText"`
				MimeType   string `json:"mimeType"`
			} `json:"response"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil {
			return networkRequest{}, false
		}
		return networkRequest{ID: params.RequestID, FrameID: params.FrameID, URL: params.Response.URL, ResourceType: params.Type, Status: params.Response.Status, StatusText: params.Response.StatusText, MimeType: params.Response.MimeType}, true
	case "Network.loadingFailed":
		var params struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			ErrorText string `json:"errorText"`
			Canceled  bool   `json:"canceled"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil {
			return networkRequest{}, false
		}
		return networkRequest{ID: params.RequestID, ResourceType: params.Type, Failed: true, ErrorText: params.ErrorText, Canceled: params.Canceled}, true
	case "Network.loadingFinished":
		var params struct {
			RequestID         string  `json:"requestId"`
			EncodedDataLength float64 `json:"encodedDataLength"`
		}
		if err := json.Unmarshal(event.Params, &params); err != nil {
			return networkRequest{}, false
		}
		return networkRequest{ID: params.RequestID, EncodedDataLength: params.EncodedDataLength}, true
	default:
		return networkRequest{}, false
	}
}

func mergeNetworkRequest(dst *networkRequest, src networkRequest) {
	if src.URL != "" {
		dst.URL = src.URL
	}
	if src.Method != "" {
		dst.Method = src.Method
	}
	if src.ResourceType != "" {
		dst.ResourceType = src.ResourceType
	}
	if src.Status != 0 {
		dst.Status = src.Status
	}
	if src.StatusText != "" {
		dst.StatusText = src.StatusText
	}
	if src.MimeType != "" {
		dst.MimeType = src.MimeType
	}
	if src.Failed {
		dst.Failed = true
	}
	if src.ErrorText != "" {
		dst.ErrorText = src.ErrorText
	}
	if src.Canceled {
		dst.Canceled = true
	}
	if src.EncodedDataLength != 0 {
		dst.EncodedDataLength = src.EncodedDataLength
	}
}

func requestFailed(req networkRequest) bool {
	return req.Failed || req.Status >= 400
}

func networkRequestLines(requests []networkRequest) []string {
	lines := make([]string, 0, len(requests))
	for _, req := range requests {
		status := "pending"
		if req.Failed {
			status = "failed"
		} else if req.Status > 0 {
			status = fmt.Sprint(req.Status)
		}
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s", req.ID, status, req.Method, req.URL))
	}
	return lines
}
