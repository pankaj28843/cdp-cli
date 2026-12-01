package transcriptionapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nhooyr.io/websocket"
)

func testOpenAIProvider(t *testing.T, handler http.HandlerFunc) *OpenAIAPIProvider {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	provider, err := NewOpenAIAPIProvider("synthetic-api-key")
	if err != nil {
		t.Fatal(err)
	}
	provider.BaseURL = upstream.URL + "/v1"
	return provider
}

func testOpenAIConfig() RealtimeSessionConfig {
	return RealtimeSessionConfig{Type: "transcription", Model: OpenAILiveModel, InputFormat: RealtimeAudioFormat{Type: "audio/pcm", Rate: 24000}}
}

func openAITestEvent(ctx context.Context, connection *websocket.Conn, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return connection.Write(ctx, websocket.MessageText, payload)
}

func assertOpenAISetup(t *testing.T, r *http.Request, connection *websocket.Conn) bool {
	t.Helper()
	if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("intent") != "transcription" || r.URL.Query().Get("model") != "" {
		t.Errorf("unexpected realtime endpoint: %s", r.URL)
		return false
	}
	if r.Header.Get("Authorization") != "Bearer synthetic-api-key" {
		t.Error("missing service-owned API credential")
		return false
	}
	_, payload, err := connection.Read(r.Context())
	if err != nil {
		t.Error(err)
		return false
	}
	var event struct {
		Type    string `json:"type"`
		Session struct {
			Type  string `json:"type"`
			Model string `json:"model"`
			Audio struct {
				Input struct {
					Format        RealtimeAudioFormat `json:"format"`
					Transcription struct {
						Model string `json:"model"`
						Delay string `json:"delay"`
					} `json:"transcription"`
					TurnDetection json.RawMessage `json:"turn_detection"`
				} `json:"input"`
			} `json:"audio"`
		} `json:"session"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Error(err)
		return false
	}
	input := event.Session.Audio.Input
	if event.Type != "session.update" || event.Session.Type != "transcription" || event.Session.Model != "" || input.Transcription.Model != OpenAILiveModel || input.Transcription.Delay != "low" || input.Format.Type != "audio/pcm" || input.Format.Rate != 24000 || string(input.TurnDetection) != "null" {
		t.Errorf("unexpected OpenAI session schema: %s", payload)
		return false
	}
	return true
}

func TestOpenAIProviderPublicRealtimeStreamsBeforeCommit(t *testing.T) {
	var committed atomic.Bool
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		connection, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer connection.CloseNow()
		if !assertOpenAISetup(t, r, connection) {
			return
		}
		_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "session.updated"})
		for {
			_, payload, err := connection.Read(r.Context())
			if err != nil {
				return
			}
			var event map[string]any
			if json.Unmarshal(payload, &event) != nil {
				return
			}
			switch event["type"] {
			case "input_audio_buffer.append":
				_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "conversation.item.input_audio_transcription.delta", "item_id": "upstream-item", "delta": "live "})
			case "input_audio_buffer.commit":
				committed.Store(true)
				// A final for another item must never end this recording.
				_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "conversation.item.input_audio_transcription.completed", "item_id": "foreign-item", "transcript": "wrong recording"})
				_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "input_audio_buffer.committed", "item_id": "upstream-item"})
				// An interval longer than the old one-second timeout remains valid.
				time.Sleep(1100 * time.Millisecond)
				_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "conversation.item.input_audio_transcription.completed", "item_id": "upstream-item", "transcript": "live final recording"})
				return
			}
		}
	})
	server, store := newTestServer(t, provider)
	handlerDone := make(chan struct{})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		server.Handler().ServeHTTP(w, r)
	}))
	defer public.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(public.URL, "http")+"/v1/realtime?intent=transcription", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = connection.CloseNow()
		<-handlerDone
	}()
	if err := openAITestEvent(ctx, connection, map[string]any{"type": "session.update", "session": map[string]any{"type": "transcription", "model": OpenAILiveModel, "provider": ProviderOpenAI}}); err != nil {
		t.Fatal(err)
	}
	_, payload, err := connection.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Type    string `json:"type"`
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if json.Unmarshal(payload, &created) != nil || created.Type != "session.created" {
		t.Fatalf("session response %s", payload)
	}
	events := make(chan map[string]any, 32)
	go func() {
		defer close(events)
		for {
			_, payload, err := connection.Read(ctx)
			if err != nil {
				return
			}
			var event map[string]any
			if json.Unmarshal(payload, &event) == nil {
				select {
				case events <- event:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	seenDelta := false
	for attempts := 0; attempts < 50 && !seenDelta; attempts++ {
		if err := openAITestEvent(ctx, connection, map[string]any{"type": "input_audio_buffer.append", "audio": "AAAAAA=="}); err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-events:
			if event["type"] == "conversation.item.input_audio_transcription.delta" {
				seenDelta = true
				if event["item_id"] != "item-0" {
					t.Fatalf("un-normalized preview item: %v", event)
				}
			}
		case <-time.After(5 * time.Millisecond):
		}
	}
	if !seenDelta || committed.Load() {
		t.Fatal("did not receive a delta before commit")
	}
	if err := openAITestEvent(ctx, connection, map[string]any{"type": "input_audio_buffer.commit"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("public socket closed before final")
			}
			if event["type"] == "error" {
				t.Fatalf("public error: %v", event)
			}
			if event["type"] == "conversation.item.input_audio_transcription.completed" {
				if event["transcript"] != "live final recording" || event["item_id"] != "item-0" {
					t.Fatalf("incorrect correlated final: %v", event)
				}
				for attempts := 0; attempts < 40; attempts++ {
					record, err := store.LoadRecord(ctx, created.Session.ID)
					if err == nil && record.Phase == PhaseCompleted {
						if record.Text != "" {
							t.Fatal("service metadata retained transcript text")
						}
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Fatal("completed service record was not persisted")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestOpenAIRealtimeStartupRejectsUpstreamError(t *testing.T) {
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		connection, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer connection.CloseNow()
		if !assertOpenAISetup(t, r, connection) {
			return
		}
		_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "error", "error": map[string]any{"code": "invalid_api_key", "message": "must not leak provider detail"}})
	})
	_, err := provider.NewRealtime(context.Background(), testOpenAIConfig())
	var rejected *ProviderError
	if !errors.As(err, &rejected) || rejected.APIError.Code != "openai_realtime_failed" || strings.Contains(err.Error(), "must not leak") {
		t.Fatalf("startup error %v", err)
	}
}

func TestOpenAIRealtimeContextUsesPluralLanguages(t *testing.T) {
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		connection, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer connection.CloseNow()
		_, payload, err := connection.Read(r.Context())
		if err != nil {
			return
		}
		var event map[string]any
		if err := json.Unmarshal(payload, &event); err != nil {
			t.Error(err)
			return
		}
		input := event["session"].(map[string]any)["audio"].(map[string]any)["input"].(map[string]any)
		transcription := input["transcription"].(map[string]any)
		languages, ok := transcription["languages"].([]any)
		if !ok || len(languages) != 1 || languages[0] != "en" || transcription["language"] != nil || transcription["prompt"] != "Synthetic vocabulary" {
			t.Errorf("incorrect context schema: %v", transcription)
			return
		}
		_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "session.updated"})
		_, _, _ = connection.Read(r.Context())
	})
	config := testOpenAIConfig()
	config.Language = "en"
	config.Prompt = "Synthetic vocabulary"
	session, err := provider.NewRealtime(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAIRealtimeCancellationClosesReader(t *testing.T) {
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		connection, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer connection.CloseNow()
		if !assertOpenAISetup(t, r, connection) {
			return
		}
		_ = openAITestEvent(r.Context(), connection, map[string]any{"type": "session.updated"})
		for {
			if _, _, err := connection.Read(r.Context()); err != nil {
				return
			}
		}
	})
	value, err := provider.NewRealtime(context.Background(), testOpenAIConfig())
	if err != nil {
		t.Fatal(err)
	}
	session := value.(*openAIAPIRealtimeSession)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := session.Commit(ctx); err == nil {
		t.Fatal("cancelled commit succeeded")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.readerDone:
	default:
		t.Fatal("reader still running after cancellation")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAIFileRecoveryUsesCurrentFileModel(t *testing.T) {
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer synthetic-api-key" || r.FormValue("model") != OpenAIFileModel {
			t.Error("incorrect REST recovery request")
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"text":"recovered synthetic recording"}`))
	})
	store, err := NewStore(t.TempDir(), 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	audio, err := store.PersistAudio(context.Background(), "openai-recovery", "speech.webm", "audio/webm", strings.NewReader("synthetic audio"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := provider.Transcribe(context.Background(), FileRequest{RequestID: "openai-recovery", Task: TaskTranscribe, Model: OpenAIFileModel, ResponseFormat: ResponseJSON, Audio: audio})
	if err != nil || result.Text != "recovered synthetic recording" {
		t.Fatalf("REST recovery result=%+v err=%v", result, err)
	}
	if _, err := provider.Transcribe(context.Background(), FileRequest{Model: OpenAILiveModel}); err == nil {
		t.Fatal("realtime-only model accepted for file recovery")
	}
}

func TestOpenAIFileErrorDoesNotEchoCredential(t *testing.T) {
	provider := testOpenAIProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"synthetic-sensitive-code","message":"Invalid API key: synthetic-api-key"}}`))
	})
	store, err := NewStore(t.TempDir(), 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	audio, err := store.PersistAudio(context.Background(), "openai-rejected", "speech.webm", "audio/webm", strings.NewReader("synthetic audio"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Transcribe(context.Background(), FileRequest{RequestID: "openai-rejected", Task: TaskTranscribe, Model: OpenAIFileModel, ResponseFormat: ResponseJSON, Audio: audio})
	var rejected *ProviderError
	if !errors.As(err, &rejected) || rejected.Status != http.StatusUnauthorized || rejected.APIError.Code != "openai_file_failed" || strings.Contains(err.Error(), "synthetic-api-key") || strings.Contains(err.Error(), "synthetic-sensitive-code") {
		t.Fatalf("unsafe file error: %v", err)
	}
}
