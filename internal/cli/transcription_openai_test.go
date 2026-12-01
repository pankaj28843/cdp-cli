package cli

import (
	"context"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/transcriptionapi"
)

func TestOpenAICredentialPrecedenceAndRegistration(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "synthetic-sdk-key")
	t.Setenv("CDP_TRANSCRIPTION_OPENAI_API_KEY", " synthetic-service-key ")
	if got := transcriptionOpenAIAPIKey(); got != "synthetic-service-key" {
		t.Fatal("service credential did not override SDK credential")
	}
	a := &app{opts: options{stateDir: t.TempDir()}}
	registry, err := a.transcriptionRegistry(context.Background(), "", "", "", []string{"openai-api"}, transcriptionapi.AuthRefreshModeLocal, "")
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := registry.Provider(transcriptionapi.ProviderOpenAI)
	if !ok {
		t.Fatal("OpenAI API provider was not registered")
	}
	if provider.Capabilities(context.Background()).Provider != transcriptionapi.ProviderOpenAI {
		t.Fatal("incorrect OpenAI provider identity")
	}
	t.Setenv("CDP_TRANSCRIPTION_OPENAI_API_KEY", "")
	if got := transcriptionOpenAIAPIKey(); got != "synthetic-sdk-key" {
		t.Fatal("SDK credential fallback not selected")
	}
}

func TestOpenAIIsNotRegisteredWithoutCredential(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CDP_TRANSCRIPTION_OPENAI_API_KEY", "")
	a := &app{opts: options{stateDir: t.TempDir()}}
	registry, err := a.transcriptionRegistry(context.Background(), "", "", "", nil, transcriptionapi.AuthRefreshModeLocal, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Provider(transcriptionapi.ProviderOpenAI); ok {
		t.Fatal("unconfigured API provider was exposed")
	}
	if _, ok := registry.Provider(transcriptionapi.ProviderChatGPT); !ok {
		t.Fatal("existing web provider was removed")
	}
}
