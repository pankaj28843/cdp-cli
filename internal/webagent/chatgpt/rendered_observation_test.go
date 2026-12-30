package chatgpt

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Execute the production observer against the current message layout.
// The assistant role labels a heading, not the answer itself.
func TestRenderedObservationMessageLayouts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for JavaScript observation validation")
	}
	client := &selectionActivationClient{evaluation: json.RawMessage(`{}`)}
	var observation renderedObservation
	if err := observeRendered(context.Background(), newSelectionActivationSession(t, client), &observation); err != nil {
		t.Fatal(err)
	}
	var params struct {
		Expression string `json:"expression"`
	}
	if err := json.Unmarshal(client.calls[0].params, &params); err != nil {
		t.Fatal(err)
	}
	script := `const assert = require('node:assert/strict');
global.Node = {TEXT_NODE: 3, DOCUMENT_POSITION_FOLLOWING: 4};
global.HTMLElement = class {
 constructor(text = '') {
  this.innerText = this.textContent = text;
  this.childNodes = [{nodeType: 3, nodeValue: text}];
  this.dataset = {}; this.tagName = 'DIV'; this.offsetWidth = 1; this.hidden = false;
 }
 getAttribute() { return null; }
 getClientRects() { return this.hidden ? [] : [1]; }
 matches() { return false; }
 querySelector() { return null; }
 querySelectorAll() { return []; }
 closest() { return null; }
 compareDocumentPosition(node) { return node.followsAssistant ? 4 : 2; }
};
global.location = {origin:'https://chatgpt.com',pathname: '/c/synthetic-conversation'};
const prompt = new HTMLElement('Exact synthetic prompt.');
const hiddenPrompt = new HTMLElement('Unrelated hidden copy.');
hiddenPrompt.hidden = true; hiddenPrompt.offsetWidth = 0;
const answer = new HTMLElement('READY');
const copy = new HTMLElement();
copy.followsAssistant = true;
let copyInside = true;
let answerAvailable = true;
const unit = new HTMLElement('ChatGPT said: READY Copy');
unit.querySelector = selector => selector.includes('data-markdown-text-style') && answerAvailable ? answer : null;
unit.querySelectorAll = selector => selector === '[data-conversation-role="assistant"]' ? [heading] : selector.startsWith('button[') && copyInside ? [copy] : [];
const heading = new HTMLElement('ChatGPT said:');
heading.closest = selector => selector === '[data-content-search-unit-key]' ? unit : null;
let modern = true;
global.document = {querySelectorAll(selector) {
 if (modern) {
  if (selector === '[data-conversation-role="assistant"]') return [heading, heading];
  if (selector === '[data-user-message-bubble]') return [hiddenPrompt, prompt, prompt];
 } else {
  if (selector === '[data-message-author-role="assistant"]') return [unit];
  if (selector === '[data-message-author-role="user"]') return [prompt];
 }
 return [];
}};
function observe() { return ` + params.Expression + `; }
{
 const result = observe();
 assert.equal(result.text, 'READY');
 assert.equal(result.assistant_count, 1);
 assert.equal(result.user_message_count, 1);
 assert.deepEqual(result.prompt_candidates, ['Exact synthetic prompt.']);
 assert.equal(result.route_matches, true);
 assert.equal(result.terminal_control_present, true);
 assert.equal(result.is_streaming, false);
}

location.origin='https://unrelated.example';
assert.equal(observe().route_matches,false,'a matching path on another origin is not ChatGPT');
location.origin='https://chatgpt.com';
modern = false;
assert.equal(observe().assistant_count, 0, 'obsolete author-role layout is not a supported answer surface');
modern = true;
answerAvailable = false;
assert.equal(observe().text, '', 'a searchable role heading without a response body is not answer text');
answerAvailable = true;
copyInside = false;
const actions = new HTMLElement();
unit.parentElement = actions;
actions.querySelectorAll = selector => selector === '[data-conversation-role="assistant"]' ? [heading] : selector.startsWith('button[') ? [copy] : [];
assert.equal(observe().completion_control_present, true, 'following assistant action bar proves completion');
copy.followsAssistant = false;
assert.equal(observe().completion_control_present, false, 'preceding user Copy cannot prove completion');
copy.followsAssistant = true;
actions.querySelectorAll = selector => selector === '[data-conversation-role="assistant"]' ? [heading, new HTMLElement()] : [copy];
assert.equal(observe().completion_control_present, false, 'another response prevents widening the scope');
heading.closest = () => null;
modern = true;
const headingOnly = observe();
assert.equal(headingOnly.assistant_count, 1, 'an opaque role heading retains latest turn identity');
assert.equal(headingOnly.text, '', 'a role heading alone is not an answer');
assert.equal(headingOnly.generated_image_ready, false, 'a role heading cannot borrow an image');
assert.equal(headingOnly.terminal_control_present, false, 'a role heading is not terminal');

// The current preview is outside the assistant marker and inside the same
// virtualized transcript row as its user bubble.
const row = new HTMLElement();
const state = new HTMLElement();
const transcript = new HTMLElement();
const responseBody = new HTMLElement();
const image = new HTMLElement();
image.complete = true;
image.naturalWidth = 972;
image.naturalHeight = 1618;
let turnState = 'complete';
let useOtherRow = false;
let ambiguousResponse = false;
let ambiguousImage = false;
let busy = false;
state.getAttribute = name => name === 'data-talvt-turn-state' ? turnState : null;
state.contains = target => target === prompt || target === transcript;
state.querySelectorAll = selector => selector.includes('aria-busy') && busy ? [responseBody] : [];
transcript.contains = target => target === responseBody;
responseBody.querySelectorAll = selector => selector === '[data-image-preview-tile][data-web-image-tile] button[data-testid="generated-image-preview"] img[alt^="Generated image"]' ? (ambiguousImage ? [image, new HTMLElement()] : [image]) : [];
row.querySelectorAll = selector => ({
 '[data-conversation-role="assistant"]': [heading],
 '[data-user-message-bubble]': [prompt],
 '[data-talvt-turn-state]': [state],
 '[data-turn-transcript]': [transcript],
 '[data-response-body]': ambiguousResponse ? [responseBody, new HTMLElement()] : [responseBody],
}[selector] || []);
heading.closest = selector => selector === '[data-virtualized-turn]' ? row : null;
prompt.closest = selector => selector === '[data-virtualized-turn]' && !useOtherRow ? row : null;
const preview = observe();
assert.equal(preview.assistant_count, 1);
assert.equal(preview.user_message_count, 1);
assert.deepEqual(preview.prompt_candidates, ['Exact synthetic prompt.']);
assert.equal(preview.generated_image_count, 1);
assert.equal(preview.generated_image_ready, true);
assert.equal(preview.generated_image_width, 972);
assert.equal(preview.generated_image_height, 1618);
assert.equal(preview.is_streaming, false);
busy = true;
assert.equal(observe().is_streaming, true, 'an active sibling body must keep the turn pending');
busy = false;
turnState = 'pending';
assert.equal(observe().generated_image_ready, false, 'a decoded preview can be pending');
turnState = 'complete';
image.naturalHeight = 0;
assert.equal(observe().generated_image_ready, false, 'a zero-height preview is not decoded');
image.naturalHeight = 1618;
useOtherRow = true;
assert.equal(observe().generated_image_ready, false, 'an image in another turn cannot answer this user bubble');
useOtherRow = false;
ambiguousResponse = true;
assert.equal(observe().generated_image_ready, false, 'multiple response bodies cannot prove one assistant image');
ambiguousResponse = false;
ambiguousImage = true;
assert.equal(observe().generated_image_ready, false, 'multiple previews cannot prove one assistant image');
`
	command := exec.Command(node)
	command.Stdin = strings.NewReader(script)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("rendered message observation: %v\n%s", err, output)
	}
}

func TestWaitRenderedAnswerShortCompletion(t *testing.T) {
	const prompt = "Reply with the single word READY."
	for _, test := range []struct {
		name                                   string
		text                                   string
		terminal, streaming, wrongPrompt, want bool
	}{
		{name: "short completed answer", text: "READY", terminal: true, want: true},
		{name: "no completion evidence", text: "READY"},
		{name: "still streaming", text: "READY", terminal: true, streaming: true},
		{name: "different request", text: "READY", terminal: true, wrongPrompt: true},
		{name: "control payload", text: `{"search_query":"synthetic"}`, terminal: true},
		{name: "heading only", text: "# Answer", terminal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := prompt
			if test.wrongPrompt {
				candidate = "A different synthetic request."
			}
			value, err := json.Marshal(renderedObservation{
				RouteMatches: true, ConversationID: "synthetic-conversation",
				Text: test.text, PromptCandidates: []string{candidate},
				TerminalControl: test.terminal, CompletionControl: test.terminal, Streaming: test.streaming,
				AssistantCount: 1, UserMessageCount: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			client := &selectionActivationClient{evaluation: value}
			_, stable, attempts := waitRenderedAnswer(context.Background(),
				newSelectionActivationSession(t, client), "synthetic-conversation",
				prompt, "", time.Now().Add(30*time.Millisecond), time.Millisecond, ReadConfig{})
			if got := stable >= 2; got != test.want {
				t.Fatalf("terminal stable reads = %d across %d attempts, want completion %t", stable, attempts, test.want)
			}
		})
	}
}

func TestWaitRenderedAnswerStopsBeforeNextScheduledRead(t *testing.T) {
	client := &selectionActivationClient{evaluation: json.RawMessage(`{}`)}
	session := newSelectionActivationSession(t, client)
	deadline := time.Now().Add(250 * time.Millisecond)
	_, stable, attempts := waitRenderedAnswer(context.Background(), session,
		"synthetic-conversation", "A pending request", "", deadline, 20*time.Second, ReadConfig{})
	if stable != 0 || attempts != 1 {
		t.Fatalf("got %d terminal reads in %d observations, want one pending observation", stable, attempts)
	}
}

func TestWaitRenderedAnswerPublishesThrottleToSharedBudget(t *testing.T) {
	for _, tool := range []string{"", ToolCreateImage} {
		t.Run(tool, func(t *testing.T) { testRenderedAnswerPublishesThrottleToSharedBudget(t, tool) })
	}
}

func testRenderedAnswerPublishesThrottleToSharedBudget(t *testing.T, tool string) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	budget := ReadConfig{Store: store, MinAwaitInterval: 20 * time.Second, Now: func() time.Time { return now }}
	client := &selectionActivationClient{evaluation: json.RawMessage(`{"rate_limited":true}`)}
	observation, stable, attempts := waitRenderedAnswer(context.Background(),
		newSelectionActivationSession(t, client), "synthetic-conversation", "pending", tool,
		now.Add(time.Second), time.Millisecond, budget)
	if stable != 0 || attempts != 1 || observation.budgetFailure == nil || observation.budgetFailure.code != "chatgpt_rate_limited" {
		t.Fatalf("throttle result = %+v, stable = %d, attempts = %d", observation, stable, attempts)
	}
	_, _, failure := beginReadObservation(context.Background(), budget)
	if failure == nil || !failure.retryAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("shared cooldown = %+v", failure)
	}
	if tool == ToolCreateImage {
		observation, stable, attempts = waitRenderedAnswer(context.Background(),
			newSelectionActivationSession(t, client), "synthetic-conversation", "pending", tool,
			now.Add(time.Second), time.Millisecond, budget)
		if attempts != 0 || stable != 0 || observation.budgetFailure == nil ||
			observation.budgetFailure.code != "chatgpt_rate_limited" || !observation.budgetFailure.retryAt.Equal(failure.retryAt) {
			t.Fatalf("passive observer did not honor provider cooldown: %+v, stable = %d, attempts = %d", observation, stable, attempts)
		}
	}
}

func TestWaitRenderedImagePreservesAnotherJobsDirectReadSlot(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	budget := ReadConfig{Store: store, MinAwaitInterval: 20 * time.Second, Now: func() time.Time { return now }}
	lock, _, failure := beginReadObservation(context.Background(), budget)
	if failure != nil {
		t.Fatalf("reserve synthetic provider read: %+v", failure)
	}
	lock.Release()
	for _, tc := range []struct {
		name     string
		ready    bool
		width    int
		stable   int
		minReads int
	}{
		{name: "terminal preview", ready: true, width: 160, stable: 2, minReads: 2},
		{name: "placeholder cannot navigate during another read interval", minReads: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prompt = "Synthetic exact prompt"
			value, err := json.Marshal(renderedObservation{
				RouteMatches: true, ConversationID: "synthetic-conversation", PromptCandidates: []string{prompt},
				UserMessageCount: 1, AssistantCount: 1, GeneratedImageReady: tc.ready,
				GeneratedImageCount: 1, GeneratedImageWidth: tc.width, GeneratedImageHeight: tc.width,
			})
			if err != nil {
				t.Fatal(err)
			}
			client := &selectionActivationClient{evaluation: value}
			observation, stable, attempts := waitRenderedAnswer(context.Background(), newSelectionActivationSession(t, client),
				"synthetic-conversation", prompt, ToolCreateImage, time.Now().Add(50*time.Millisecond), time.Millisecond, budget)
			if observation.budgetFailure != nil || observation.ImageRecoveryAttempted || stable != tc.stable || attempts < tc.minReads {
				t.Fatalf("passive observation = %+v, stable = %d, attempts = %d", observation, stable, attempts)
			}
			for _, call := range client.calls {
				if call.method == "Page.navigate" {
					t.Fatal("placeholder navigated while a shared provider interval was active")
				}
			}
			status, err := store.DirectReadStatus()
			if err != nil || status.LastReadAt == nil || !status.LastReadAt.Equal(now) ||
				status.NextReadAt == nil || !status.NextReadAt.Equal(now.Add(budget.MinAwaitInterval)) {
				t.Fatalf("passive read updated shared provider status: %+v, error = %v", status, err)
			}
		})
	}
}
