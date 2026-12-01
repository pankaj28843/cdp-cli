package transcriptionapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nhooyr.io/websocket"
)

const (
	OpenAIFileModel    = "gpt-transcribe"
	OpenAILiveModel    = "gpt-live-transcribe"
	openAISetupTimeout = 10 * time.Second
	openAIFinalTimeout = 30 * time.Second
)

// OpenAIAPIProvider owns the billed OpenAI API credential and wire protocol.
// The generic local OpenAI-compatible provider deliberately remains separate.
type OpenAIAPIProvider struct {
	*OpenAIHTTPProvider
}

func NewOpenAIAPIProvider(apiKey string) (*OpenAIAPIProvider, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("OpenAI API transcription requires an API key")
	}
	httpProvider, err := NewOpenAIHTTPProvider(ProviderOpenAI, "https://api.openai.com/v1", apiKey)
	if err != nil {
		return nil, err
	}
	httpProvider.Translation = false
	httpProvider.ModelNames = []string{OpenAIFileModel, OpenAILiveModel}
	return &OpenAIAPIProvider{OpenAIHTTPProvider: httpProvider}, nil
}

func (p *OpenAIAPIProvider) Transcribe(ctx context.Context, request FileRequest) (Result, error) {
	if request.Model != OpenAIFileModel {
		return Result{}, providerError(422, "unsupported", "openai_file_model_unsupported", "OpenAI file transcription requires gpt-transcribe", false)
	}
	result, err := p.OpenAIHTTPProvider.Transcribe(ctx, request)
	if err == nil {
		return result, nil
	}
	var upstream *ProviderError
	if errors.As(err, &upstream) {
		return Result{}, providerError(upstream.Status, "provider_error", "openai_file_failed", "OpenAI file transcription request failed", upstream.Retryable)
	}
	return Result{}, fmt.Errorf("OpenAI file transcription request failed")
}

func (p *OpenAIAPIProvider) NewRealtime(ctx context.Context, config RealtimeSessionConfig) (RealtimeSession, error) {
	if p == nil || p.OpenAIHTTPProvider == nil || !p.Ready || strings.TrimSpace(p.APIKey) == "" {
		return nil, providerError(503, "provider_unavailable", "openai_api_not_ready", "OpenAI API transcription is not configured", false)
	}
	if config.Model != OpenAILiveModel {
		return nil, providerError(422, "unsupported", "openai_realtime_model_unsupported", "OpenAI realtime transcription requires gpt-live-transcribe", false)
	}
	parsed, err := url.Parse(strings.TrimRight(p.BaseURL, "/") + "/realtime")
	if err != nil {
		return nil, fmt.Errorf("parse OpenAI realtime URL: %w", err)
	}
	switch parsed.Scheme {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	default:
		return nil, fmt.Errorf("OpenAI realtime URL must use HTTP(S)")
	}
	query := parsed.Query()
	query.Set("intent", "transcription")
	parsed.RawQuery = query.Encode()
	header := http.Header{"Authorization": []string{"Bearer " + p.APIKey}}
	setup, cancel := context.WithTimeout(ctx, openAISetupTimeout)
	defer cancel()
	connection, response, err := websocket.Dial(setup, parsed.String(), &websocket.DialOptions{HTTPHeader: header, HTTPClient: p.HTTPClient})
	if err != nil {
		status := http.StatusServiceUnavailable
		if response != nil && response.StatusCode >= 400 {
			status = response.StatusCode
		}
		return nil, providerError(status, "connection", "openai_realtime_connect_failed", "OpenAI realtime transcription could not be reached", status >= 500 || status == 429)
	}
	connection.SetReadLimit(2 << 20)
	readerContext, readerCancel := context.WithCancel(context.Background())
	session := &openAIAPIRealtimeSession{
		openAIRealtimeSession: &openAIRealtimeSession{
			connection: connection, sessionID: NewRequestID(), itemID: "item-0",
			events: make(chan map[string]any, 64), readerDone: make(chan struct{}), readerCancel: readerCancel,
		},
		completed: make(map[string]string),
	}
	go session.readLoop(readerContext)
	transcription := map[string]any{"model": OpenAILiveModel, "delay": "low"}
	if config.Language != "" {
		transcription["languages"] = []string{config.Language}
	}
	if config.Prompt != "" {
		transcription["prompt"] = config.Prompt
	}
	err = session.send(setup, map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"type": "transcription",
			"audio": map[string]any{"input": map[string]any{
				"format":         map[string]any{"type": "audio/pcm", "rate": 24000},
				"transcription":  transcription,
				"turn_detection": nil,
			}},
		},
	})
	if err == nil {
		err = session.waitForSetup(setup)
	}
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return session, nil
}

type openAIAPIRealtimeSession struct {
	*openAIRealtimeSession
	upstreamItem  string
	committedItem string
	completed     map[string]string
	terminal      bool
}

func (s *openAIAPIRealtimeSession) next(ctx context.Context) (map[string]any, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case event, ok := <-s.events:
		if !ok {
			return nil, providerError(502, "connection", "openai_realtime_closed", "OpenAI realtime transcription connection closed", false)
		}
		return event, nil
	}
}

func (s *openAIAPIRealtimeSession) waitForSetup(ctx context.Context) error {
	for {
		event, err := s.next(ctx)
		if err != nil {
			return fmt.Errorf("initialize OpenAI realtime transcription: %w", err)
		}
		if err := openAIRealtimeError(event); err != nil {
			return err
		}
		if event["type"] == "session.updated" {
			return nil
		}
	}
}

func (s *openAIAPIRealtimeSession) Append(ctx context.Context, audio []byte) ([]ProviderEvent, error) {
	if s.terminal {
		return nil, fmt.Errorf("OpenAI realtime transcription is already complete")
	}
	writeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.send(writeContext, map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(audio)}); err != nil {
		return nil, fmt.Errorf("append OpenAI realtime audio: %w", err)
	}
	// Capture continues through silence. Drain only events already available;
	// waiting for quiet after every small chunk would throttle the audio stream.
	var result []ProviderEvent
	for count := 0; count < cap(s.events); count++ {
		select {
		case event, ok := <-s.events:
			if !ok {
				return nil, providerError(502, "connection", "openai_realtime_closed", "OpenAI realtime transcription connection closed", false)
			}
			if err := openAIRealtimeError(event); err != nil {
				return nil, err
			}
			if preview, ok := s.preview(event); ok {
				result = append(result, preview)
			}
		default:
			return result, nil
		}
	}
	return result, nil
}

func (s *openAIAPIRealtimeSession) preview(event map[string]any) (ProviderEvent, bool) {
	item, _ := event["item_id"].(string)
	switch event["type"] {
	case "conversation.item.input_audio_transcription.delta":
		if item == "" || s.upstreamItem != "" && item != s.upstreamItem {
			return ProviderEvent{}, false
		}
		s.upstreamItem = item
		delta, _ := event["delta"].(string)
		return ProviderEvent{SessionID: s.sessionID, ItemID: s.itemID, Kind: EventHypothesis, Text: delta}, delta != ""
	case "conversation.item.input_audio_transcription.completed":
		if item != "" && len(s.completed) < 64 {
			text, _ := event["transcript"].(string)
			s.completed[item] = text
		}
	}
	return ProviderEvent{}, false
}

func (s *openAIAPIRealtimeSession) Commit(ctx context.Context) ([]ProviderEvent, error) {
	if s.terminal {
		return nil, fmt.Errorf("OpenAI realtime transcription is already complete")
	}
	deadline, cancel := context.WithTimeout(ctx, openAIFinalTimeout)
	defer cancel()
	if err := s.send(deadline, map[string]any{"type": "input_audio_buffer.commit"}); err != nil {
		return nil, fmt.Errorf("commit OpenAI realtime audio: %w", err)
	}
	var result []ProviderEvent
	for {
		if s.committedItem != "" {
			if text, ok := s.completed[s.committedItem]; ok {
				if strings.TrimSpace(text) == "" {
					return nil, providerError(422, "audio_content_error", "openai_empty_transcript", "OpenAI returned no transcript for this recording", false)
				}
				s.terminal = true
				return append(result, ProviderEvent{SessionID: s.sessionID, ItemID: s.itemID, Kind: EventFinal, Text: text}), nil
			}
		}
		event, err := s.next(deadline)
		if err != nil {
			return nil, fmt.Errorf("wait for OpenAI final transcription: %w", err)
		}
		if err := openAIRealtimeError(event); err != nil {
			return nil, err
		}
		if event["type"] == "input_audio_buffer.committed" {
			item, _ := event["item_id"].(string)
			if item == "" || s.upstreamItem != "" && item != s.upstreamItem {
				return nil, providerError(502, "provider_error", "openai_realtime_item_mismatch", "OpenAI committed an unexpected transcription item", false)
			}
			s.committedItem = item
		}
		if preview, ok := s.preview(event); ok {
			result = append(result, preview)
		}
	}
}

func (s *openAIAPIRealtimeSession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.readerCancel()
		err = s.connection.CloseNow()
		<-s.readerDone
	})
	return err
}

func openAIRealtimeError(event map[string]any) error {
	if event["type"] != "error" && event["type"] != "conversation.item.input_audio_transcription.failed" {
		return nil
	}
	return providerError(502, "provider_error", "openai_realtime_failed", "OpenAI realtime transcription request failed", false)
}
