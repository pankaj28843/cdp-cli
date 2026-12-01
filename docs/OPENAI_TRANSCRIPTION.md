# OpenAI API transcription

`openai-api` is a paid, API-key-backed provider. It is separate from the
browser-backed `chatgpt-web` provider and the generic OpenAI-compatible `local`
provider. No browser or local model is used for API transcription.

The service reads `CDP_TRANSCRIPTION_OPENAI_API_KEY`, falling back to
`OPENAI_API_KEY`. Without a nonempty key the provider is not registered. Keep
the key in an owner-only environment file; never put it in command arguments,
client settings, screenshots, logs, or source control. The native service
installer copies a supplied environment credential into its owner-only service
environment. It does not configure a remote machine.

For an isolated loopback listener, supply the credential through its environment
and run:

```sh
cdp --state-dir <private-state-directory> transcription serve \
  --address '127.0.0.1:<listen-port>' --http-address= \
  --providers openai-api --default-provider openai-api \
  --auth-refresh-interval 0s --fixture-dir=
```

This example disables recurring synthetic probes and browser authentication
refresh. Actual API requests incur API charges. A provider capability marked
ready confirms local configuration, not live quota or permission; validate a
bounded synthetic recording before switching a client. Preserve any existing
browser-backed listener when deploying a separate API listener.

## Client contract

Use the existing service WebSocket endpoint `/v1/realtime?intent=transcription`.
Initialize it with:

```json
{"type":"session.update","session":{"type":"transcription","provider":"openai-api","model":"gpt-live-transcribe","audio":{"input":{"format":{"type":"audio/pcm","rate":24000}}}}}
```

After `session.created`, append base64-encoded mono signed 16-bit little-endian
PCM at 24 kHz using `input_audio_buffer.append`. Deltas arrive while audio is
captured. Continue supplying capture chunks, including silence, so the service
can forward provider events without throttling the microphone stream. On stop,
send `input_audio_buffer.commit` and wait for the authoritative
`conversation.item.input_audio_transcription.completed` event. Closing the
socket cancels the session. The service normalizes item identity to `item-0`,
waits for the upstream committed item, and ignores unrelated completed items.

The adapter uses OpenAI's nested transcription session schema, disables turn
detection, and sets `delay` to `low`. It waits for `session.updated` before
accepting capture data, bounds startup and finalization waits, and returns
generic errors without retaining upstream error messages. The complete
session final is emitted only after explicit stop/commit.

Completed-file recovery uses the existing multipart
`/v1/audio/transcriptions` endpoint with `provider=openai-api`,
`model=gpt-transcribe`, and `response_format=json`. `gpt-live-transcribe` is
realtime-only and is rejected on this file path. Translation is not advertised.
Uploaded transaction audio remains ephemeral unless audio persistence is
explicitly enabled; service request/result metadata excludes transcript text.

Protocol reference:
[OpenAI realtime transcription guide](https://developers.openai.com/api/docs/guides/realtime-transcription).

## Validation

```sh
go test ./internal/transcriptionapi ./internal/transcriptionservice ./internal/providerpolicy
go test ./internal/cli -run 'TestOpenAI'
go test -race ./internal/transcriptionapi -run 'TestOpenAI'
```

The local protocol tests exercise actual WebSockets through the public service
and a synthetic upstream, assert a delta before commit, verify a delayed final
against the committed identity, and check REST recovery, setup rejection, and
cancellation. They do not establish live API access or physical microphone
quality; those require separate bounded runtime evidence.
