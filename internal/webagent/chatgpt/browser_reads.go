package chatgpt

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/browserflow"
	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/webagent"
)

const (
	browserReadMode = "observed_stable_http_via_headed_browser_context"
)

type browserFetchResult struct {
	OK                 bool   `json:"ok"`
	StatusCode         int    `json:"status_code"`
	Body               string `json:"body"`
	BodyBytes          int    `json:"body_bytes"`
	RetryAfter         string `json:"retry_after"`
	ResponseObservedAt string `json:"response_observed_at"`
	Error              string `json:"error"`
}

func listConversationsViaBrowser(
	ctx context.Context,
	config ReadConfig,
	runID string,
	limit int,
	offset int,
) webagent.Result {
	data := ConversationListData{
		SchemaVersion: ConversationListSchemaVersion,
		Conversations: []ConversationSummary{},
		ReadMode:      "candidate_browser_context_http",
		Metadata: map[string]any{
			"limit":       limit,
			"offset":      offset,
			"order":       "updated",
			"is_archived": false,
			"is_starred":  false,
			"transport":   "headed_browser_fetch",
		},
	}
	query := url.Values{}
	query.Set("offset", fmt.Sprint(offset))
	query.Set("limit", fmt.Sprint(limit))
	query.Set("order", "updated")
	query.Set("is_archived", "false")
	query.Set("is_starred", "false")
	endpoint := Origin + ConversationListPath + "?" + query.Encode()
	lock, budgetPath, failure := beginReadObservation(ctx, config)
	if failure != nil {
		return readFailureResult(runID, config.BuildCommit, webagent.OperationConversationsList, *failure, data, nil)
	}
	defer lock.Release()
	return runOwned(
		ctx,
		*config.BrowserConfig,
		runID,
		webagent.OperationConversationsList,
		"",
		"about:blank",
		"browser_context_stable_http",
		data,
		func(
			lease *browserflow.Lease,
			target *webagent.TargetEvidence,
			pending webagent.CleanupEvidence,
		) webagent.Result {
			template, failure := prepareBrowserRead(
				ctx,
				*config.BrowserConfig,
				config.Store,
				lease,
			)
			if failure != nil {
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageAttached, target, pending, *failure, data, nil,
				)
			}
			if template.ReadEventError {
				data.Metadata["request_event_observation_failed"] = true
				data.Metadata["request_template_source"] = "fresh_headed_session_only"
			}
			if failure = commitBrowserReadPreparation(ctx, lease); failure != nil {
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageAttached, target, pending, *failure, data, nil,
				)
			}
			response, failure := browserFetch(
				ctx,
				lease.Session(),
				template,
				endpoint,
				ConversationListPath,
			)
			failure = finishBrowserReadObservation(config, budgetPath, failure)
			lock.Release()
			if failure != nil {
				data.StatusCode = failure.statusCode
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageObserveTerminal, target, pending, *failure, data, nil,
				)
			}
			var payload map[string]any
			if err := decodeBoundedJSON(strings.NewReader(response.Body), &payload); err != nil {
				data.StatusCode = response.StatusCode
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageObserveTerminal, target, pending,
					readFailure{
						code:       "chatgpt_invalid_list_response",
						errClass:   "provider",
						message:    "ChatGPT conversation list returned an invalid bounded response",
						statusCode: response.StatusCode,
					},
					data,
					nil,
				)
			}
			data, failure = parseConversationListPayload(data, payload, response.StatusCode)
			if failure != nil {
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageObserveTerminal, target, pending, *failure, data, nil,
				)
			}
			data.ReadMode = browserReadMode
			if err := lease.MarkTerminal(context.Background()); err != nil {
				return browserReadFailureResult(
					runID, config.BuildCommit, webagent.OperationConversationsList,
					webagent.StageObserveTerminal, target, pending,
					*internalReadFailure(
						"ChatGPT conversation-list terminal state could not be persisted",
					),
					data,
					nil,
				)
			}
			return operationSuccess(
				runID, config.BuildCommit, webagent.OperationConversationsList,
				webagent.StageObserveTerminal, browserReadMode,
				target, pending, data, nil,
			)
		},
	)
}

func conversationViaBrowser(
	ctx context.Context,
	config ReadConfig,
	runID string,
	conversationID string,
	await bool,
	deadline time.Time,
	stopState *awaitStopState,
) webagent.Result {
	operation := webagent.OperationConversationsDetail
	if await {
		operation = webagent.OperationConversationsAwait
	}
	conversation := conversationRef(conversationID)
	data := newConversationDetailData(
		conversationID,
		"candidate_browser_context_http",
		"headed_browser_fetch",
	)
	path := "/backend-api/conversation/" + url.PathEscape(conversationID)
	endpoint := Origin + path
	switch stopState.observe() {
	case awaitCancellation:
		canceled := awaitCanceledFailure()
		return readFailureResult(
			runID,
			config.BuildCommit,
			operation,
			*canceled,
			data,
			conversation,
		)
	case awaitDeadline:
		return readSuccessResult(
			runID,
			config.BuildCommit,
			operation,
			webagent.StateIncomplete,
			data,
			conversation,
		)
	}
	lock, budgetPath, budgetFailure := beginReadObservation(ctx, config)
	if budgetFailure != nil {
		return readFailureResult(runID, config.BuildCommit, operation, *budgetFailure, data, conversation)
	}
	defer lock.Release()
	config.browserFallbackSlot = nil
	statePersistenceFailed := false
	result := runOwned(
		ctx,
		*config.BrowserConfig,
		runID,
		operation,
		"",
		"about:blank",
		"browser_context_stable_http",
		data,
		func(
			lease *browserflow.Lease,
			target *webagent.TargetEvidence,
			pending webagent.CleanupEvidence,
		) webagent.Result {
			incompleteResult := func() webagent.Result {
				result := operationSuccess(
					runID,
					config.BuildCommit,
					operation,
					webagent.StageAttached,
					readModeFromData(data),
					target,
					pending,
					data,
					nil,
				)
				result.State = webagent.StateIncomplete
				result.Conversation = conversation
				return result
			}
			switch stopState.observe() {
			case awaitCancellation:
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageAttached, target, pending,
					*awaitCanceledFailure(), data, conversation,
				)
			case awaitDeadline:
				return incompleteResult()
			}
			template, failure := prepareBrowserRead(
				ctx,
				*config.BrowserConfig,
				config.Store,
				lease,
			)
			switch stopState.observe() {
			case awaitCancellation:
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageAttached, target, pending,
					*awaitCanceledFailure(), data, conversation,
				)
			case awaitDeadline:
				return incompleteResult()
			}
			if failure != nil {
				if recovered, ok := recoverBrowserReadFailure(ctx, config, lease, conversationID, data, failure); ok {
					return renderedDetailSuccess(ctx, lease, runID, config, operation,
						target, pending, conversation, recovered, true)
				}
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageAttached, target, pending, *failure, data, conversation,
				)
			}
			if template.ReadEventError {
				data.Metadata["request_event_observation_failed"] = true
				data.Metadata["request_template_source"] = "fresh_headed_session_only"
			}
			failure = commitBrowserReadPreparation(ctx, lease)
			switch stopState.observe() {
			case awaitCancellation:
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageAttached, target, pending,
					*awaitCanceledFailure(), data, conversation,
				)
			case awaitDeadline:
				return incompleteResult()
			}
			if failure != nil {
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageAttached, target, pending,
					*failure, data, conversation,
				)
			}
			delays := config.AwaitDelays
			if len(delays) == 0 {
				delays = defaultAwaitDelays
			}
			attempts := 0
			stop := awaitContinue
			for {
				stop = stopState.observe()
				if stop != awaitContinue {
					break
				}
				if attempts > 0 {
					lock, budgetPath, failure = beginReadObservation(ctx, config)
					if failure != nil {
						stop = stopState.observe()
						break
					}
				}
				attempts++
				response, fetchFailure := browserFetch(
					ctx,
					lease.Session(),
					template,
					endpoint,
					ConversationDetailRoute,
				)
				fetchFailure = finishBrowserReadObservation(config, budgetPath, fetchFailure)
				lock.Release()
				fetchStop := stopState.observe()
				nextData := newConversationDetailData(
					conversationID,
					"candidate_browser_context_http",
					"headed_browser_fetch",
				)
				nextData.includeTurns = config.IncludeTurns
				nextFailure := fetchFailure
				if fetchFailure != nil {
					nextData.StatusCode = fetchFailure.statusCode
				} else {
					var payload map[string]any
					if err := decodeBoundedJSON(
						strings.NewReader(response.Body),
						&payload,
					); err != nil {
						nextFailure = &readFailure{
							code:       "chatgpt_invalid_detail_response",
							errClass:   "provider",
							message:    "ChatGPT conversation detail returned an invalid bounded response",
							statusCode: response.StatusCode,
						}
						nextData.StatusCode = response.StatusCode
					} else {
						nextData, nextFailure =
							parseConversationDetailPayload(
								nextData,
								payload,
								response.StatusCode,
							)
					}
				}
				if nextData.StatusCode != 0 {
					nextData.ReadMode = browserReadMode
				}
				if nextData.StatusCode != 0 || data.StatusCode == 0 {
					data, failure = nextData, nextFailure
				}
				if fetchStop != awaitContinue {
					stop = fetchStop
					if stop == awaitDeadline && data.StatusCode == 0 {
						failure = nil
					}
					break
				}
				if nextData.StatusCode == 0 {
					break
				}
				rateLimited := failure != nil &&
					failure.errClass == "rate_limit"
				if failure != nil && (!rateLimited || !await) {
					break
				}
				if failure == nil && terminalNoAnswerCandidateData(data) {
					confirmation := confirmRenderedTerminalNoAnswer(
						ctx,
						config,
						lease.Session(),
						conversationID,
						await,
						deadline,
						&data,
					)
					if confirmation.terminal() || !await {
						break
					}
				}
				if failure == nil &&
					(data.CompletionState != conversationCompletionIncomplete ||
						!await) {
					break
				}
				delay, deadlineBound, ok := nextConversationAwaitDelay(
					config,
					failure,
					delays,
					attempts,
					deadline,
				)
				if !ok {
					break
				}
				err := waitReadDelay(ctx, config, delay)
				if deadlineBound && err == nil {
					stop = stopState.claim(awaitDeadline)
					break
				}
				if err != nil {
					stop = stopState.observe()
					if stop == awaitContinue && failure == nil {
						failure = internalReadFailure(
							"ChatGPT conversation await wait failed",
						)
					}
					break
				}
			}
			data.Metadata["detail_read_attempts"] = attempts
			if stop == awaitContinue {
				stop = stopState.observe()
			}
			if stop == awaitDeadline && data.StatusCode == 0 {
				failure = nil
			}
			if failure != nil {
				if recovered, ok := recoverBrowserReadFailure(ctx, config, lease, conversationID, data, failure); ok {
					return renderedDetailSuccess(ctx, lease, runID, config, operation,
						target, pending, conversation, recovered, false)
				}
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageObserveTerminal, target, pending,
					*failure, data, conversation,
				)
			}
			state := webagent.StateTerminal
			if !terminalConversationCompletion(data.CompletionState) {
				state = webagent.StateIncomplete
				if err := lease.MarkIncomplete(context.Background()); err != nil {
					statePersistenceFailed = true
					return browserReadFailureResult(
						runID, config.BuildCommit, operation,
						webagent.StageObserveTerminal, target, pending,
						*internalReadFailure(
							"ChatGPT incomplete detail state could not be persisted",
						),
						data,
						conversation,
					)
				}
			} else if err := lease.MarkTerminal(context.Background()); err != nil {
				statePersistenceFailed = true
				return browserReadFailureResult(
					runID, config.BuildCommit, operation,
					webagent.StageObserveTerminal, target, pending,
					*internalReadFailure(
						"ChatGPT terminal detail state could not be persisted",
					),
					data,
					conversation,
				)
			}
			stopState.observe()
			result := operationSuccess(
				runID, config.BuildCommit, operation,
				webagent.StageObserveTerminal, readModeFromData(data),
				target, pending, data, nil,
			)
			result.State = state
			result.Conversation = conversation
			return result
		},
	)
	if result.Cleanup.State == webagent.CleanupFailed ||
		statePersistenceFailed {
		return result
	}
	switch stopState.observe() {
	case awaitCancellation:
		return replaceWithAwaitCanceled(
			result, operation, conversationID,
		)
	case awaitDeadline:
		return incompleteAwaitAtDeadline(result)
	}
	return result
}

type renderedTerminalNoAnswerConfirmation string

const (
	renderedTerminalNoAnswerNotApplicable renderedTerminalNoAnswerConfirmation = "not_applicable"
	renderedTerminalNoAnswerConfirmed     renderedTerminalNoAnswerConfirmation = "confirmed"
	renderedTerminalNoAnswerSuperseded    renderedTerminalNoAnswerConfirmation = "superseded_by_rendered_answer"
	renderedTerminalNoAnswerInconclusive  renderedTerminalNoAnswerConfirmation = "inconclusive"
	renderedTerminalNoAnswerUnavailable   renderedTerminalNoAnswerConfirmation = "unavailable"
)

func (confirmation renderedTerminalNoAnswerConfirmation) terminal() bool {
	return confirmation == renderedTerminalNoAnswerConfirmed ||
		confirmation == renderedTerminalNoAnswerSuperseded
}

func confirmRenderedTerminalNoAnswer(
	ctx context.Context,
	config ReadConfig,
	session *cdp.PageSession,
	conversationID string,
	await bool,
	deadline time.Time,
	data *ConversationDetailData,
) renderedTerminalNoAnswerConfirmation {
	if data == nil || !terminalNoAnswerCandidateData(data) {
		return renderedTerminalNoAnswerNotApplicable
	}
	if data.Metadata == nil {
		data.Metadata = map[string]any{}
	}
	data.Metadata["rendered_terminal_no_answer_confirmation"] =
		string(renderedTerminalNoAnswerInconclusive)
	route := Origin + "/c/" + url.PathEscape(conversationID)
	if err := preparePage(
		ctx,
		config.BrowserConfig.Client,
		session,
		route,
	); err != nil {
		data.Metadata["rendered_terminal_no_answer_confirmation"] =
			string(renderedTerminalNoAnswerUnavailable)
		data.Metadata["rendered_terminal_no_answer_probe_error"] =
			"exact_route_navigation_failed"
		return renderedTerminalNoAnswerUnavailable
	}

	if await {
		remaining := deadline.Sub(nowForRead(config))
		if remaining <= 0 {
			data.Metadata["rendered_terminal_no_answer_probe_error"] =
				"await_deadline_elapsed"
			return renderedTerminalNoAnswerInconclusive
		}
	}
	var observation renderedObservation
	data.Metadata["rendered_terminal_no_answer_probe_attempts"] = 1
	if err := observeRendered(ctx, session, &observation); err != nil {
		data.Metadata["rendered_terminal_no_answer_confirmation"] =
			string(renderedTerminalNoAnswerUnavailable)
		data.Metadata["rendered_terminal_no_answer_probe_error"] =
			"rendered_observation_unavailable"
		return renderedTerminalNoAnswerUnavailable
	}
	if !observation.RouteMatches ||
		observation.ConversationID != conversationID ||
		observation.AssistantCount < 1 ||
		observation.Streaming {
		return renderedTerminalNoAnswerInconclusive
	}

	data.ReadMode = "observed_stable_http_plus_headed_rendered"
	data.Metadata["rendered_route_matches"] = true
	data.Metadata["rendered_conversation_id"] = conversationID
	if observation.TerminalNoAnswer &&
		observation.TerminalNoAnswerReason ==
			conversationCompletionReasonStoppedThinking &&
		strings.TrimSpace(observation.Text) == "" {
		data.Text = ""
		data.CompletionState = conversationCompletionTerminalNoAnswer
		data.CompletionReason = conversationCompletionReasonStoppedThinking
		data.Metadata["rendered_terminal_no_answer_confirmation"] =
			string(renderedTerminalNoAnswerConfirmed)
		data.Metadata["rendered_stopped_thinking_marker_present"] = true
		return renderedTerminalNoAnswerConfirmed
	}

	if !observation.TerminalControl ||
		strings.TrimSpace(observation.Text) == "" {
		return renderedTerminalNoAnswerInconclusive
	}
	data.Text = strings.TrimSpace(observation.Text)
	data.CompletionState = conversationCompletionTerminal
	data.CompletionReason = ""
	data.Metadata["rendered_terminal_no_answer_confirmation"] =
		string(renderedTerminalNoAnswerSuperseded)
	data.Metadata["answer_source"] = "latest_rendered_assistant_turn"
	return renderedTerminalNoAnswerSuperseded
}

func prepareBrowserRead(
	ctx context.Context,
	config BrowserConfig,
	store *Store,
	lease *browserflow.Lease,
) (RequestTemplate, *readFailure) {
	if store == nil {
		return RequestTemplate{}, internalReadFailure(
			"ChatGPT owner-only auth state is unavailable",
		)
	}
	session := lease.Session()
	userAgent, err := prepareAuthObservation(
		ctx,
		config.Client,
		session,
	)
	if err != nil {
		return RequestTemplate{}, &readFailure{
			code:     "chatgpt_browser_read_prepare_failed",
			errClass: "connection",
			message:  "ChatGPT stable browser-context read could not prepare the exact target",
		}
	}
	signedIn, err := signedInUIObservedWithReadiness(ctx, session)
	if err != nil {
		return RequestTemplate{}, &readFailure{
			code:     "chatgpt_browser_read_readiness_failed",
			errClass: "connection",
			message:  "ChatGPT stable browser-context read could not complete its bounded reload sequence",
		}
	}
	if !signedIn {
		return RequestTemplate{}, &readFailure{
			code:     "chatgpt_auth_evidence_not_observed",
			errClass: "auth",
			message:  "ChatGPT auth UI evidence was not observed after initial load, reload, and cache-bypassing hard reload; the browser session may still be active",
		}
	}
	cookies, err := readCookies(ctx, session)
	if err != nil {
		return RequestTemplate{}, &readFailure{
			code:     "chatgpt_browser_read_cookie_observation_failed",
			errClass: "connection",
			message:  "ChatGPT browser-context cookies could not be observed",
		}
	}
	if !hasSessionCookie(cookies) {
		return RequestTemplate{}, &readFailure{
			code:     "chatgpt_auth_evidence_not_observed",
			errClass: "auth",
			message:  "ChatGPT signed-in session-cookie evidence was not observed; the browser session may still be active",
		}
	}
	existing := loadExistingTemplate(ctx, store)
	observation, found, err := observeReadRequest(
		ctx,
		config.Client,
		session,
		defaultObservationTimeout,
	)
	readEventError := err != nil
	if readEventError {
		if ctx.Err() != nil {
			return RequestTemplate{}, &readFailure{
				code: "chatgpt_browser_read_request_observation_failed", errClass: "connection",
				message: "ChatGPT conversation-read event observation was canceled",
			}
		}
		// A failed event stream does not invalidate independently observed signed-in
		// UI and session cookies. Avoid a retained bearer token of unknown age;
		// the one existing same-origin browser fetch reports its own HTTP outcome.
		existing, observation, found = nil, readObservation{}, false
	}
	now := time.Now().UTC()
	template, persist := browserReadTemplate(
		existing,
		observation,
		found,
		cookies,
		userAgent,
		now,
	)
	if persist {
		if saveErr := store.SaveTemplate(ctx, template); saveErr != nil {
			return RequestTemplate{}, internalReadFailure(
				"ChatGPT refreshed browser-context read evidence could not be persisted",
			)
		}
	}
	template.ReadEventError = readEventError
	return template, nil
}

func commitBrowserReadPreparation(
	ctx context.Context,
	lease *browserflow.Lease,
) *readFailure {
	if ctx.Err() != nil {
		return internalReadFailure(
			"ChatGPT stable browser-context read preparation was canceled",
		)
	}
	if err := lease.MarkPrepared(ctx); err != nil {
		return internalReadFailure(
			"ChatGPT stable browser-context read preparation could not be persisted",
		)
	}
	if err := lease.ReleaseInput(); err != nil {
		return internalReadFailure(
			"ChatGPT stable browser-context read could not release the headed input lease",
		)
	}
	return nil
}

func browserReadTemplate(
	existing *RequestTemplate,
	observation readObservation,
	found bool,
	cookies map[string]string,
	userAgent string,
	capturedAt time.Time,
) (RequestTemplate, bool) {
	if found {
		if observation.Headers == nil {
			observation.Headers = map[string]string{}
		}
		observation.Headers["user-agent"] = userAgent
		return RequestTemplate{
			SchemaVersion:    AuthTemplateSchemaVersion,
			Method:           http.MethodGet,
			URL:              observation.URL,
			Headers:          observation.Headers,
			Cookies:          cookies,
			CookieHeader:     observation.CookieHeader,
			BrowserUserAgent: userAgent,
			CapturedAt:       capturedAt.Format(time.RFC3339Nano),
			Source:           "headed-cdp-observed-read-request",
		}, true
	}
	if existing != nil {
		template := *existing
		template.Headers = maps.Clone(existing.Headers)
		if template.Headers == nil {
			template.Headers = map[string]string{}
		}
		template.Headers["user-agent"] = userAgent
		template.Cookies = maps.Clone(cookies)
		template.BrowserUserAgent = userAgent
		return template, false
	}
	return RequestTemplate{
		SchemaVersion:    AuthTemplateSchemaVersion,
		Method:           http.MethodGet,
		URL:              Origin + ConversationListPath,
		Headers:          map[string]string{"user-agent": userAgent},
		Cookies:          maps.Clone(cookies),
		BrowserUserAgent: userAgent,
		CapturedAt:       capturedAt.Format(time.RFC3339Nano),
		Source:           "headed-browser-session-only",
	}, false
}

func readFailureBlocksBrowserRecovery(failure *readFailure) bool {
	return failure.errClass == "rate_limit" || failure.errClass == "internal" || failure.code == "chatgpt_direct_read_deferred"
}

func recoverBrowserReadFailure(ctx context.Context, config ReadConfig, lease *browserflow.Lease, conversationID string, data ConversationDetailData, failure *readFailure) (ConversationDetailData, bool) {
	if readFailureBlocksBrowserRecovery(failure) {
		return data, false
	}
	return recoverRenderedDetail(ctx, config, lease, conversationID, data, failure.code, "")
}

func finishBrowserReadObservation(config ReadConfig, path string, failure *readFailure) *readFailure {
	if path != "" && failure != nil && failure.statusCode == http.StatusTooManyRequests {
		if err := persistDirectReadCooldown(path, nowForRead(config), failure.retryAt); err != nil {
			return internalReadFailure("ChatGPT read cooldown could not be persisted")
		}
	}
	return failure
}

func browserFetch(
	ctx context.Context,
	session *cdp.PageSession,
	template RequestTemplate,
	endpoint string,
	targetRoute string,
) (browserFetchResult, *readFailure) {
	headers := browserFetchHeaders(template.Headers, endpoint, targetRoute)
	encodedEndpoint, err := json.Marshal(endpoint)
	if err != nil {
		return browserFetchResult{}, internalReadFailure(
			"ChatGPT stable browser-context URL could not be encoded",
		)
	}
	encodedHeaders, err := json.Marshal(headers)
	if err != nil {
		return browserFetchResult{}, internalReadFailure(
			"ChatGPT stable browser-context headers could not be encoded",
		)
	}
	expression := fmt.Sprintf(`(async () => {
	  try {
	    const response = await fetch(%s, {
	      method: 'GET',
	      headers: %s,
	      credentials: 'include',
	      cache: 'no-store',
	      redirect: 'manual'
	    });
	    const responseObservedAt = new Date().toISOString();
	    const declaredHeader = response.headers.get('content-length') || '';
	    const declared = Number(declaredHeader);
	    if (declaredHeader !== '' &&
	        Number.isFinite(declared) &&
	        declared > %d) {
	      if (response.body) {
	        try { await response.body.cancel(); } catch (_) {}
	      }
	      return {
	        ok: false,
	        status_code: response.status,
	        body: '',
	        body_bytes: declared,
	        retry_after: response.headers.get('retry-after') || '',
	        response_observed_at: responseObservedAt,
	        error: 'response_too_large'
	      };
	    }
	    if (!response.body) {
	      return {
	        ok: response.status === 200,
	        status_code: response.status,
	        body: '',
	        body_bytes: 0,
	        retry_after: response.headers.get('retry-after') || '',
	        response_observed_at: responseObservedAt,
	        error: ''
	      };
	    }
	    const reader = response.body.getReader();
	    const chunks = [];
	    let total = 0;
	    while (true) {
	      const next = await reader.read();
	      if (next.done) break;
	      if (!(next.value instanceof Uint8Array)) {
	        try { await reader.cancel(); } catch (_) {}
	        throw new Error('invalid_response_chunk');
	      }
	      total += next.value.byteLength;
	      if (total > %d) {
	        try { await reader.cancel(); } catch (_) {}
	        return {
	          ok: false,
	          status_code: response.status,
	          body: '',
	          body_bytes: total,
	          retry_after: response.headers.get('retry-after') || '',
	          response_observed_at: responseObservedAt,
	          error: 'response_too_large'
	        };
	      }
	      chunks.push(next.value);
	    }
	    const bytes = new Uint8Array(total);
	    let offset = 0;
	    for (const chunk of chunks) {
	      bytes.set(chunk, offset);
	      offset += chunk.byteLength;
	    }
	    const body = new TextDecoder().decode(bytes);
	    return {
	      ok: response.status === 200,
	      status_code: response.status,
	      body,
	      body_bytes: total,
	      retry_after: response.headers.get('retry-after') || '',
	      response_observed_at: responseObservedAt,
	      error: ''
	    };
	  } catch (_) {
	    return {
	      ok: false,
	      status_code: 0,
	      body: '',
	      body_bytes: 0,
	      retry_after: '',
	      error: 'fetch_failed'
	      };
	  }
	})()`,
		encodedEndpoint,
		encodedHeaders,
		maxChatGPTResponseBytes,
		maxChatGPTResponseBytes,
	)
	var response browserFetchResult
	if err := evaluateInto(ctx, session, expression, &response); err != nil {
		return browserFetchResult{}, &readFailure{
			code:     "chatgpt_browser_fetch_unavailable",
			errClass: "connection",
			message:  "ChatGPT stable browser-context HTTP read was unavailable",
		}
	}
	if response.OK && response.StatusCode == http.StatusOK {
		return response, nil
	}
	failure := &readFailure{
		code:       "chatgpt_browser_fetch_failed",
		errClass:   "provider",
		message:    fmt.Sprintf("ChatGPT stable browser-context read returned status %d", response.StatusCode),
		statusCode: response.StatusCode,
	}
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		failure.code = "chatgpt_browser_context_auth_failed"
		failure.errClass = "auth"
		failure.message = "ChatGPT stable browser-context read requires refreshed headed auth"
	case http.StatusTooManyRequests:
		failure.code = "chatgpt_rate_limited"
		failure.errClass = "rate_limit"
		failure.message = "ChatGPT stable browser-context read was rate limited"
		retryBase := time.Now().UTC()
		if observedAt, err := time.Parse(
			time.RFC3339Nano,
			response.ResponseObservedAt,
		); err == nil {
			retryBase = observedAt.UTC()
		}
		failure.retryAt, failure.retryAuthoritative = retryAtFromHeader(
			response.RetryAfter,
			retryBase,
		)
	case 0:
		failure.code = "chatgpt_browser_fetch_unavailable"
		failure.errClass = "connection"
		failure.message = "ChatGPT stable browser-context HTTP fetch failed"
	}
	if response.Error == "response_too_large" &&
		response.StatusCode != http.StatusTooManyRequests {
		failure.code = "chatgpt_browser_fetch_response_too_large"
		failure.errClass = "provider"
		failure.message = "ChatGPT stable browser-context response exceeded its bound"
	}
	return response, failure
}

func browserFetchHeaders(
	observed map[string]string,
	endpoint string,
	targetRoute string,
) map[string]string {
	allowed := map[string]bool{
		"accept":                      true,
		"authorization":               true,
		"chatgpt-account-id":          true,
		"oai-client-build-number":     true,
		"oai-client-version":          true,
		"oai-device-id":               true,
		"oai-language":                true,
		"oai-session-id":              true,
		"x-oai-is-client-observation": true,
	}
	headers := map[string]string{}
	for name, value := range observed {
		lower := strings.ToLower(strings.TrimSpace(name))
		if allowed[lower] && strings.TrimSpace(value) != "" {
			headers[lower] = value
		}
	}
	parsed, _ := url.Parse(endpoint)
	headers["accept"] = "*/*"
	headers["x-openai-target-path"] = parsed.Path
	headers["x-openai-target-route"] = targetRoute
	return headers
}

func browserReadFailureResult(
	runID string,
	buildCommit string,
	operation webagent.Operation,
	stage webagent.Stage,
	target *webagent.TargetEvidence,
	cleanup webagent.CleanupEvidence,
	failure readFailure,
	data any,
	conversation *webagent.ConversationRef,
) webagent.Result {
	commands := readNextCommands(operation, conversation)
	if failure.code == "chatgpt_browser_read_request_observation_failed" {
		if conversation != nil {
			commands = []string{fmt.Sprintf("cdp --browser-mode headed open %s --task-id chatgpt-read-recovery --json", conversation.URL), "cdp --browser-mode headed eval 'document.querySelector(\"main\")?.innerText' --target <opened-target-id> --json", "cdp --browser-mode headed page close --target <opened-target-id> --json"}
		}
		metadata := map[string]any{"observation_phase": "conversation_read_request_events", "signed_in_ui_observed": true, "session_cookie_observed": true, "logout_proven": false, "submission_required": false}
		switch value := data.(type) {
		case ConversationDetailData:
			maps.Copy(value.Metadata, metadata)
			data = value
		case ConversationListData:
			maps.Copy(value.Metadata, metadata)
			data = value
		}
	}
	result := operationFailure(
		runID, buildCommit, operation,
		stage, readModeFromData(data),
		target, cleanup,
		failure.code, failure.errClass, failure.message,
		data, commands,
	)
	result.Conversation = conversation
	if result.Error != nil && !failure.retryAt.IsZero() {
		result.Error.RetryAt = failure.retryAt.UTC().Format(time.RFC3339Nano)
	}
	return result
}
