package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/pankaj28843/cdp-cli/internal/config"
	"github.com/pankaj28843/cdp-cli/internal/daemon"
	"github.com/spf13/cobra"
)

func (a *app) newWorkflowWebResearchCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web-research",
		Short: "Run batched browser-grounded web research workflows",
	}
	cmd.AddCommand(a.newWorkflowWebResearchSERPCommand())
	cmd.AddCommand(a.newWorkflowWebResearchExtractCommand())
	return cmd
}

func (a *app) newWorkflowWebResearchSERPCommand() *cobra.Command {
	var queryFile string
	var serp string
	var googleAI string
	var fallbackSerp string
	var maxCandidates int
	var candidateOut string
	var outDir string
	var wait time.Duration
	var settle time.Duration
	var waitUntil string
	var parallel int
	var resultPages int
	var minVisibleWords int
	var minMarkdownWords int
	var minHTMLChars int
	var progress string
	var fastFailBlocked bool
	var blockedFailureThreshold int
	var parallelEngines bool
	var navigationDelay time.Duration
	var strictExit bool
	cmd := &cobra.Command{
		Use:   "serp",
		Short: "Collect rendered SERP artifacts and deduped research candidates",
		Long: `Collect rendered SERP artifacts and deduped research candidates.

The query file is line-oriented. Blank lines and lines whose first non-space
character is # are ignored. Each remaining row has one of these forms:

  query
  query<TAB>google-tbs-time-filter

The optional second column is an opaque Google tbs value. cdp retains it as
time_filter in output metadata and applies it only to Google; other engines
ignore it.

Google AI response capture defaults to inline auto expansion, which is the
safe choice for managed corporate browsers. Set agents.google.exclusive_ai_mode
to true in the cdp config to make separate Google AI Mode navigation the
default on a non-isolated machine. An explicit --google-ai auto|mode|off
always overrides that machine policy for one run.

--navigation-delay applies a cancellable minimum delay between navigation starts
within each SERP engine lane. There is no delay before the first navigation.
Parallel engine lanes are paced independently.

The batch outcome is success, partial_success, or zero_coverage. Usable
coverage means at least one external candidate or captured Google AI response
from an unblocked page. --strict-exit returns 1 for zero_coverage after
printing the same report and saving its artifacts. The default exits 0 for
a completed report, even after an incomplete batch. Deadline retry entries
retain the original zero-based query index, engine, time filter, and pages.
The recovery field gives next steps for incomplete batches.
Keep any candidates from partial runs and use retry_queries to select remaining
deadline work for a smaller batch or longer timeout. For blocked pages, inspect
failures and the reported fallback outcome before deciding whether to use
another configured engine or stop for operator input.`,
		Example: `  printf '%s\t%s\n' 'agentic engineering' 'cdr:1,cd_min:07/01/2026,cd_max:07/01/2026' > tmp/research/queries.txt
  cdp --browser-mode headed workflow web-research serp --query-file tmp/research/queries.txt --serp google --parallel 1 --navigation-delay 30s --wait 30s --settle 3s --out-dir tmp/research --json
  cdp --browser-mode headed workflow web-research serp --query-file tmp/research/queries.txt --serp google --google-ai mode --parallel 1 --wait 30s --settle 3s --out-dir tmp/research-ai-mode --strict-exit --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait < 0 || settle < 0 || navigationDelay < 0 || maxCandidates < 0 || parallel < 0 || resultPages < 0 || minVisibleWords < 0 || minMarkdownWords < 0 || minHTMLChars < 0 || blockedFailureThreshold < 0 {
				return commandError("usage", "usage", "--wait, --settle, --navigation-delay, --max-candidates, --parallel, --result-pages, --blocked-failure-threshold, and quality thresholds must be non-negative", ExitUsage, []string{"cdp workflow web-research serp --query-file tmp/queries.txt --parallel 1 --navigation-delay 30s --out-dir tmp/research --fast-fail-blocked --json"})
			}
			if wait > 0 && settle > wait {
				return commandError("usage", "usage", "--settle must not exceed positive --wait", ExitUsage, []string{"cdp workflow web-research serp --query-file tmp/queries.txt --wait 15s --settle 2s --json"})
			}
			progress = strings.TrimSpace(strings.ToLower(progress))
			if progress == "" {
				progress = "none"
			}
			if progress != "none" && progress != "stderr" {
				return commandError("usage", "usage", "--progress must be none or stderr", ExitUsage, []string{"cdp workflow web-research serp --query-file tmp/queries.txt --progress stderr --json"})
			}
			queries, err := readWebResearchQueries(queryFile)
			if err != nil {
				return err
			}
			if strings.TrimSpace(outDir) == "" {
				outDir = filepath.Join("tmp", "cdp-web-research")
			}
			if strings.TrimSpace(candidateOut) == "" {
				candidateOut = filepath.Join(outDir, "candidates.json")
			}
			if parallel == 0 || parallel > 3 {
				parallel = 3
			}
			if resultPages == 0 {
				resultPages = 1
			}
			if resultPages > 3 {
				resultPages = 3
			}
			primarySerps, err := parseWebResearchSERPs(serp)
			if err != nil {
				return commandError("usage", "usage", "--serp must be one of, all, or a comma-separated list from: "+webResearchSERPList(), ExitUsage, []string{"cdp workflow web-research serp --serp google --json", "cdp workflow web-research serp --serp google,bing --json", "cdp workflow web-research serp --serp all --json"})
			}
			serp = strings.Join(primarySerps, ",")
			cfg, err := config.Load(a.opts.config)
			if err != nil {
				return commandError("invalid_config", "usage", err.Error(), ExitUsage, []string{"cdp --config <path> browser mode get --json"})
			}
			googleAIPolicy, policyErr := resolveWebResearchGoogleAIPolicy(googleAI, cmd.Flags().Changed("google-ai"), cfg)
			if policyErr != nil {
				return commandError("usage", "usage", "--google-ai must be auto, mode, or off", ExitUsage, []string{"cdp workflow web-research serp --google-ai auto --query-file tmp/queries.txt --json", "cdp workflow web-research serp --google-ai mode --query-file tmp/queries.txt --json"})
			}
			googleAI = googleAIPolicy.Policy
			googleAISource := googleAIPolicy.Source
			googleAIExclusive := googleAIPolicy.Exclusive
			fallbackSerp = strings.TrimSpace(strings.ToLower(fallbackSerp))
			if fallbackSerp == "" {
				fallbackSerp = "auto"
			}
			resolvedFallbackSerp := fallbackSerp
			if fallbackSerp == "auto" {
				if len(primarySerps) != 1 || primarySerps[0] == "google" {
					resolvedFallbackSerp = "none"
				} else {
					resolvedFallbackSerp = "google"
				}
			}
			if resolvedFallbackSerp != "none" {
				if len(primarySerps) != 1 {
					return commandError("usage", "usage", "--fallback-serp other than none requires a single primary --serp engine", ExitUsage, []string{"cdp workflow web-research serp --serp duckduckgo --fallback-serp google --json", "cdp workflow web-research serp --serp google,bing --fallback-serp none --json"})
				}
				if !isWebResearchSupportedSERP(resolvedFallbackSerp) {
					return commandError("usage", "usage", "--fallback-serp must be auto, none, or one of: "+webResearchSERPList(), ExitUsage, []string{"cdp workflow web-research serp --serp duckduckgo --fallback-serp google --json"})
				}
				if resolvedFallbackSerp == primarySerps[0] {
					return commandError("usage", "usage", "--fallback-serp must differ from --serp", ExitUsage, []string{"cdp workflow web-research serp --serp duckduckgo --fallback-serp google --json"})
				}
			}

			ctx, cancel := a.commandContext(cmd)
			defer cancel()
			// Nested extraction deadlines must share the batch's overall ceiling.
			cmd.SetContext(ctx)
			queriesPath := filepath.Join(outDir, "queries.json")
			effectiveParallelEngines := parallelEngines && len(primarySerps) > 1
			perEngineParallel := parallel
			if effectiveParallelEngines {
				perEngineParallel = 1
			}
			parallelEngineCount := 1
			if effectiveParallelEngines {
				parallelEngineCount = len(primarySerps)
			}
			queriesPayload, err := json.MarshalIndent(map[string]any{"queries": queries, "count": len(queries), "serp": serp, "serps": primarySerps, "google_ai": googleAI, "google_ai_source": googleAISource, "google_ai_exclusive": googleAIExclusive, "fallback_serp": fallbackSerp, "resolved_fallback_serp": resolvedFallbackSerp, "result_pages": resultPages, "parallel_engines": effectiveParallelEngines, "per_engine_parallel": perEngineParallel, "navigation_delay": navigationDelay.String()}, "", "  ")
			if err != nil {
				return commandError("internal", "internal", fmt.Sprintf("marshal web research queries: %v", err), ExitInternal, []string{"cdp workflow web-research serp --json"})
			}
			queriesPath, err = writeArtifactFile(queriesPath, append(queriesPayload, '\n'))
			if err != nil {
				return err
			}

			type serpJob struct {
				QueryIndex int
				SerpPage   int
			}
			type serpResult struct {
				Serp              string
				QueryIndex        int
				SerpPage          int
				Query             webResearchQuery
				Result            renderedExtractResult
				Err               error
				NavigationStarted bool
			}
			type serpRunStats struct {
				Scheduled  int
				Completed  int
				Blocked    int
				FastFail   bool
				StopReason string
			}
			type serpEngineLane struct {
				Serp            string `json:"serp"`
				PageReused      bool   `json:"page_reused"`
				CreatedPage     bool   `json:"created_page"`
				Closed          bool   `json:"closed"`
				CloseError      string `json:"close_error,omitempty"`
				JobCount        int    `json:"job_count"`
				NavigationDelay string `json:"navigation_delay"`
			}
			type serpBatchResult struct {
				Index   int
				Serp    string
				Results []serpResult
				Stats   serpRunStats
				Lane    serpEngineLane
			}
			runJob := func(activeSerp, artifactRoot string, job serpJob, reusePage *renderedExtractReusablePage, pacer *webResearchNavigationPacer) serpResult {
				query := queries[job.QueryIndex]
				navigationStarted := false
				var pacingErr error
				queryURL := webResearchSearchURLWithGoogleAI(activeSerp, query.Text, query.TimeFilter, job.SerpPage, googleAI)
				result, err := a.runRenderedExtractWorkflow(cmd, renderedExtractOptions{
					WorkflowName:       "web-research-serp",
					ArtifactTypePrefix: "web-research-serp",
					UsageCommand:       "cdp workflow web-research serp",
					RawURL:             queryURL,
					Selector:           "body",
					Wait:               wait,
					Settle:             settle,
					WaitUntil:          waitUntil,
					Formats:            "snapshot,text,html,markdown,links",
					OutDir:             filepath.Join(artifactRoot, webResearchSERPArtifactID(job.QueryIndex, query), fmt.Sprintf("page-%d", job.SerpPage)),
					Serp:               activeSerp,
					GoogleAI:           googleAI,
					Limit:              80,
					MinVisibleWords:    minVisibleWords,
					MinMarkdownWords:   minMarkdownWords,
					MinHTMLChars:       minHTMLChars,
					ReusePage:          reusePage,
					BeforeNavigate: func(navCtx context.Context) error {
						pacingErr = pacer.Wait(navCtx)
						navigationStarted = pacingErr == nil
						return pacingErr
					},
				})
				if pacingErr != nil {
					result = renderedExtractResult{}
					err = pacingErr
				} else if !navigationStarted && ctx.Err() != nil {
					err = ctx.Err()
				}
				return serpResult{Serp: activeSerp, QueryIndex: job.QueryIndex, SerpPage: job.SerpPage, Query: query, Result: result, Err: err, NavigationStarted: navigationStarted}
			}
			blockedFailureLimit := blockedFailureThreshold
			if blockedFailureLimit == 0 {
				blockedFailureLimit = 3
			}
			runBatch := func(activeSerp, artifactRoot string, batchParallel int) ([]serpResult, serpRunStats, serpEngineLane) {
				jobs := make(chan serpJob)
				resultCount := len(queries) * resultPages
				if batchParallel <= 0 {
					batchParallel = 1
				}
				results := make(chan serpResult, batchParallel)
				var wg sync.WaitGroup
				pacer := newWebResearchNavigationPacer(navigationDelay, nil, nil)
				var reusePage *renderedExtractReusablePage
				lane := serpEngineLane{Serp: activeSerp, NavigationDelay: navigationDelay.String()}
				if err := ctx.Err(); err != nil {
					return nil, serpRunStats{StopReason: webResearchSERPContextReason(err)}, lane
				}
				if batchParallel == 1 && resultCount > 0 {
					page, err := a.openRenderedExtractReusablePage(ctx, "about:blank", "web-research-serp-"+activeSerp, false)
					if err != nil {
						failed := make([]serpResult, 0, resultCount)
						for queryIndex, query := range queries {
							for page := 1; page <= resultPages; page++ {
								failed = append(failed, serpResult{Serp: activeSerp, QueryIndex: queryIndex, SerpPage: page, Query: query, Err: err})
							}
						}
						return failed, serpRunStats{StopReason: webResearchSERPContextReason(ctx.Err())}, lane
					}
					reusePage = page
					lane.PageReused = true
					lane.CreatedPage = true
				}
				closeLane := func(jobCount int) serpEngineLane {
					lane.JobCount = jobCount
					if reusePage != nil {
						lane.Closed, lane.CloseError = reusePage.Close(ctx)
					}
					return lane
				}
				for i := 0; i < batchParallel; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for job := range jobs {
							results <- runJob(activeSerp, artifactRoot, job, reusePage, pacer)
						}
					}()
				}
				scheduledJobs := 0
				completedJobs := 0
				activeJobs := 0
				blockedFailures := 0
				fastFailTriggered := false
				serpResults := make([]serpResult, 0, resultCount)
				nextQueryIndex := 0
				nextSerpPage := 1
				nextJob := func() (serpJob, bool) {
					if nextQueryIndex >= len(queries) {
						return serpJob{}, false
					}
					job := serpJob{QueryIndex: nextQueryIndex, SerpPage: nextSerpPage}
					nextSerpPage++
					if nextSerpPage > resultPages {
						nextSerpPage = 1
						nextQueryIndex++
					}
					return job, true
				}
				recordFastFailSignal := func(result serpResult) {
					if blocked, _ := detectSERPBlocked(result.Result); blocked {
						blockedFailures++
					} else {
						blockedFailures = 0
					}
					if blockedFailures >= blockedFailureLimit {
						fastFailTriggered = true
					}
				}
				emitProgress := func(result serpResult) {
					if progress != "stderr" {
						return
					}
					blocked, signals := detectSERPBlocked(result.Result)
					event := map[string]any{"event": "serp_page_complete", "serp": activeSerp, "query": result.Query.Text, "time_filter": result.Query.TimeFilter, "serp_page": result.SerpPage, "completed_result_pages": completedJobs, "scheduled_result_pages": scheduledJobs, "navigation_delay": navigationDelay.String(), "blocked": blocked, "signals": signals}
					if result.Err != nil {
						event["err_class"] = classifyWorkflowSERPFailure(result.Err, result.Result)
						event["error"] = result.Err.Error()
					} else if blocked {
						event["err_class"] = "serp_blocked"
					} else if domains := duckDuckGoPromoDomains(result.Result.Links); len(domains) > 0 {
						event["err_class"] = "serp_low_quality_candidates"
						event["candidate_domains"] = domains
					}
					if payload, err := json.Marshal(event); err == nil {
						fmt.Fprintln(a.err, string(payload))
					}
				}
				scheduleNext := func() bool {
					if fastFailTriggered || ctx.Err() != nil {
						return false
					}
					job, ok := nextJob()
					if !ok {
						return false
					}
					jobs <- job
					scheduledJobs++
					activeJobs++
					return true
				}
				for activeJobs < batchParallel && scheduleNext() {
				}
				for activeJobs > 0 {
					result := <-results
					serpResults = append(serpResults, result)
					completedJobs++
					activeJobs--
					if fastFailBlocked {
						recordFastFailSignal(result)
					}
					emitProgress(result)
					for activeJobs < batchParallel && scheduleNext() {
					}
				}
				close(jobs)
				wg.Wait()
				close(results)
				sort.SliceStable(serpResults, func(i, j int) bool {
					if serpResults[i].QueryIndex == serpResults[j].QueryIndex {
						return serpResults[i].SerpPage < serpResults[j].SerpPage
					}
					return serpResults[i].QueryIndex < serpResults[j].QueryIndex
				})
				stopReason := webResearchSERPContextReason(ctx.Err())
				if fastFailTriggered {
					stopReason = "blocked_fast_fail"
				}
				return serpResults, serpRunStats{Scheduled: scheduledJobs, Completed: completedJobs, Blocked: blockedFailures, FastFail: fastFailTriggered, StopReason: stopReason}, closeLane(completedJobs)
			}

			primaryArtifactRoot := func(activeSerp string) string {
				if len(primarySerps) == 1 {
					return filepath.Join(outDir, "serps")
				}
				return filepath.Join(outDir, "serps", activeSerp)
			}
			runPrimaryBatches := func() []serpBatchResult {
				batches := make([]serpBatchResult, len(primarySerps))
				if effectiveParallelEngines {
					var wg sync.WaitGroup
					for index, activeSerp := range primarySerps {
						index := index
						activeSerp := activeSerp
						wg.Add(1)
						go func() {
							defer wg.Done()
							results, batchStats, lane := runBatch(activeSerp, primaryArtifactRoot(activeSerp), perEngineParallel)
							batches[index] = serpBatchResult{Index: index, Serp: activeSerp, Results: results, Stats: batchStats, Lane: lane}
						}()
					}
					wg.Wait()
					return batches
				}
				for index, activeSerp := range primarySerps {
					results, batchStats, lane := runBatch(activeSerp, primaryArtifactRoot(activeSerp), perEngineParallel)
					batches[index] = serpBatchResult{Index: index, Serp: activeSerp, Results: results, Stats: batchStats, Lane: lane}
				}
				return batches
			}
			primaryBatches := runPrimaryBatches()
			stats := make([]serpRunStats, 0, len(primaryBatches)+1)
			engineLanes := make([]serpEngineLane, 0, len(primaryBatches)+1)
			primaryResults := make([]serpResult, 0, len(primarySerps)*len(queries)*resultPages)
			for _, batch := range primaryBatches {
				stats = append(stats, batch.Stats)
				engineLanes = append(engineLanes, batch.Lane)
				primaryResults = append(primaryResults, batch.Results...)
			}
			fallbackTriggered := false
			fallbackReason := ""
			resultCount := len(queries) * resultPages
			serpReports := make([]map[string]any, 0, resultCount)
			failures := make([]map[string]any, 0)
			warnings := make([]string, 0)
			candidatePool := make([]webResearchCandidate, 0)
			queryCandidateSeen := make([]map[string]bool, len(queries))
			queryProducedCandidates := make([]int, len(queries))
			queryDuplicateCandidates := make([]int, len(queries))
			queryOmittedByPoolCap := make([]int, len(queries))
			queryBlockedPages := make([]int, len(queries))
			queryFailedPages := make([]int, len(queries))
			googleAIResponseCount := 0
			usableAIResponseCount := 0
			queryOutcomes := make([]webResearchSERPQueryOutcome, 0, len(queries)*len(primarySerps))
			retryQueries := make([]webResearchSERPQueryOutcome, 0)
			incomplete := false
			recordOutcomes := func(engine, stopReason string, results []serpResult) {
				offset := 0
				for index, query := range queries {
					outcome := webResearchSERPQueryOutcome{QueryIndex: index, Query: query.Text, TimeFilter: query.TimeFilter, Serp: engine, Status: "completed", Pages: make([]webResearchSERPPageOutcome, 0, resultPages)}
					retry := outcome
					for page := 1; page <= resultPages; page++ {
						entry := webResearchSERPPageOutcome{Page: page, Status: "skipped_before_navigation", Reason: stopReason}
						if offset < len(results) && results[offset].QueryIndex == index && results[offset].SerpPage == page {
							result := results[offset]
							offset++
							entry = classifyWebResearchSERPPage(page, result.NavigationStarted, result.Err, result.Result, stopReason)
						}
						if page == 1 {
							outcome.Status = entry.Status
						} else if outcome.Status != entry.Status {
							outcome.Status = "mixed"
						}
						incomplete = incomplete || entry.Status != "completed"
						outcome.Pages = append(outcome.Pages, entry)
					}
					queryOutcomes = append(queryOutcomes, outcome)
					// Allocate retry pages separately from the full manifest.
					retry.Pages = nil
					for _, page := range outcome.Pages {
						if page.Reason == "deadline" || page.Status == "timed_out_in_flight" {
							retry.Pages = append(retry.Pages, page)
						}
					}
					if len(retry.Pages) > 0 {
						retry.Status = outcome.Status
						retryQueries = append(retryQueries, retry)
					}
				}
			}
			for _, batch := range primaryBatches {
				recordOutcomes(batch.Serp, batch.Stats.StopReason, batch.Results)
			}
			for index := range queryCandidateSeen {
				queryCandidateSeen[index] = map[string]bool{}
			}

			processResults := func(results []serpResult) {
				for _, result := range results {
					if result.Err != nil {
						failures = append(failures, map[string]any{"serp": result.Serp, "query": result.Query.Text, "time_filter": result.Query.TimeFilter, "serp_page": result.SerpPage, "err_class": classifyWorkflowSERPFailure(result.Err, result.Result), "error": result.Err.Error()})
						if result.QueryIndex >= 0 && result.QueryIndex < len(queryFailedPages) {
							queryFailedPages[result.QueryIndex]++
						}
						continue
					}
					serpReports = append(serpReports, map[string]any{"serp": result.Serp, "query": result.Query.Text, "time_filter": result.Query.TimeFilter, "serp_page": result.SerpPage, "report": result.Result.Report})
					if result.Result.GoogleAI != nil && result.Result.GoogleAI.Status == "present" {
						googleAIResponseCount++
					}
					if blocked, signals := detectSERPBlocked(result.Result); blocked {
						failures = append(failures, map[string]any{"serp": result.Serp, "query": result.Query.Text, "time_filter": result.Query.TimeFilter, "serp_page": result.SerpPage, "err_class": "serp_blocked", "message": result.Serp + " served a consent, CAPTCHA, auth, or bot-check page", "signals": signals})
						warnings = append(warnings, fmt.Sprintf("%s SERP page %d for query %q was blocked by a consent, CAPTCHA, auth, or bot-check page", result.Serp, result.SerpPage, result.Query.Text))
						if result.QueryIndex >= 0 && result.QueryIndex < len(queryBlockedPages) {
							queryBlockedPages[result.QueryIndex]++
						}
						continue
					}
					if domains := duckDuckGoPromoDomains(result.Result.Links); len(domains) > 0 {
						failures = append(failures, map[string]any{"serp": result.Serp, "query": result.Query.Text, "time_filter": result.Query.TimeFilter, "serp_page": result.SerpPage, "err_class": "serp_low_quality_candidates", "candidate_domains": domains})
						warnings = append(warnings, fmt.Sprintf("serp_low_quality_candidates: %s SERP page %d for query %q yielded only promotional links from %s", result.Serp, result.SerpPage, result.Query.Text, strings.Join(domains, ", ")))
						if result.QueryIndex >= 0 && result.QueryIndex < len(queryFailedPages) {
							queryFailedPages[result.QueryIndex]++
						}
						continue
					}
					if result.Result.GoogleAI != nil && result.Result.GoogleAI.Status == "present" && result.Result.GoogleAI.TextLength > 0 {
						usableAIResponseCount++
					}
					if result.QueryIndex < 0 || result.QueryIndex >= len(queries) {
						continue
					}
					for _, link := range result.Result.Links.Results {
						key := normalizeResearchURL(link.URL)
						if key == "" {
							continue
						}
						if queryCandidateSeen[result.QueryIndex][key] {
							queryDuplicateCandidates[result.QueryIndex]++
							continue
						}
						queryCandidateSeen[result.QueryIndex][key] = true
						queryProducedCandidates[result.QueryIndex]++
						if maxCandidates > 0 && queryProducedCandidates[result.QueryIndex] > maxCandidates {
							queryOmittedByPoolCap[result.QueryIndex]++
							continue
						}
						globalRank := (result.SerpPage-1)*10 + link.Rank
						candidatePool = append(candidatePool, webResearchCandidate{QueryIndex: result.QueryIndex, Serp: result.Serp, Query: result.Query.Text, TimeFilter: result.Query.TimeFilter, SerpPage: result.SerpPage, RankOnPage: link.Rank, GlobalRank: globalRank, Rank: globalRank, Title: link.Title, Source: link.DisplayURL, Preview: link.Snippet, URL: link.URL, Type: link.Type})
					}
				}
			}

			processResults(primaryResults)
			candidates, queryCoverage := selectFairWebResearchCandidates(queries, candidatePool, maxCandidates)
			primaryFailureCount := len(failures)
			primaryBlockedFailures := countSERPFailures(failures, "serp_blocked")
			primaryCandidateCount := len(candidates)
			for _, batch := range primaryBatches {
				if batch.Stats.FastFail {
					warnings = append(warnings, fmt.Sprintf("%s SERP sampling stopped early after %d consecutive blocked pages", batch.Serp, batch.Stats.Blocked))
				}
			}
			if ctx.Err() == nil && resolvedFallbackSerp != "none" && primaryCandidateCount == 0 && primaryFailureCount > 0 && primaryBlockedFailures == primaryFailureCount {
				fallbackTriggered = true
				fallbackReason = fmt.Sprintf("%s produced zero candidates after %d blocked SERP pages", primarySerps[0], primaryBlockedFailures)
				warnings = append(warnings, fmt.Sprintf("%s; running fallback SERP %s", fallbackReason, resolvedFallbackSerp))
				fallbackResults, fallbackStats, fallbackLane := runBatch(resolvedFallbackSerp, filepath.Join(outDir, "fallback-serps", resolvedFallbackSerp), parallel)
				stats = append(stats, fallbackStats)
				engineLanes = append(engineLanes, fallbackLane)
				recordOutcomes(resolvedFallbackSerp, fallbackStats.StopReason, fallbackResults)
				processResults(fallbackResults)
				candidates, queryCoverage = selectFairWebResearchCandidates(queries, candidatePool, maxCandidates)
				if fallbackStats.FastFail {
					warnings = append(warnings, fmt.Sprintf("%s fallback SERP sampling stopped early after %d consecutive blocked pages", resolvedFallbackSerp, fallbackStats.Blocked))
				}
			}
			productiveQueryCount := 0
			representedQueryCount := 0
			for index := range queryCoverage {
				queryCoverage[index].ProducedCandidates = queryProducedCandidates[index]
				queryCoverage[index].DuplicateCandidates += queryDuplicateCandidates[index]
				queryCoverage[index].OmittedByCap += queryOmittedByPoolCap[index]
				queryCoverage[index].BlockedPages = queryBlockedPages[index]
				queryCoverage[index].FailedPages = queryFailedPages[index]
				queryCoverage[index].Productive = queryProducedCandidates[index] > 0
				if queryCoverage[index].Productive {
					productiveQueryCount++
				}
				if queryCoverage[index].Represented {
					representedQueryCount++
				}
			}
			omittedQueryCount := productiveQueryCount - representedQueryCount
			if omittedQueryCount > 0 {
				warnings = append(warnings, fmt.Sprintf("candidate cap or cross-query deduplication left %d productive queries without a selected candidate; inspect query_coverage", omittedQueryCount))
			}
			if len(candidates) == 0 && len(failures) > 0 {
				warnings = append(warnings, "SERP sampling produced zero candidates because one or more pages were blocked or failed")
			}

			engineOrder := map[string]int{}
			for index, engine := range primarySerps {
				engineOrder[engine] = index
			}
			if fallbackTriggered {
				engineOrder[resolvedFallbackSerp] = len(engineOrder)
			}
			sort.SliceStable(candidates, func(i, j int) bool {
				if candidates[i].Query == candidates[j].Query {
					if engineOrder[candidates[i].Serp] != engineOrder[candidates[j].Serp] {
						return engineOrder[candidates[i].Serp] < engineOrder[candidates[j].Serp]
					}
					return candidates[i].Rank < candidates[j].Rank
				}
				return candidates[i].Query < candidates[j].Query
			})
			candidatePayload, err := json.MarshalIndent(candidates, "", "  ")
			if err != nil {
				return commandError("internal", "internal", fmt.Sprintf("marshal web research candidates: %v", err), ExitInternal, []string{"cdp workflow web-research serp --json"})
			}
			candidateOut, err = writeArtifactFile(candidateOut, append(candidatePayload, '\n'))
			if err != nil {
				return err
			}
			candidatesTSV := filepath.Join(outDir, "candidates.tsv")
			candidatesTSV, err = writeArtifactFile(candidatesTSV, []byte(webResearchCandidatesTSV(candidates)))
			if err != nil {
				return err
			}

			sort.SliceStable(queryOutcomes, func(i, j int) bool {
				return queryOutcomes[i].QueryIndex < queryOutcomes[j].QueryIndex
			})
			sort.SliceStable(retryQueries, func(i, j int) bool {
				return retryQueries[i].QueryIndex < retryQueries[j].QueryIndex
			})
			writeManifest := func(name string, entries []webResearchSERPQueryOutcome) (string, error) {
				payload, err := json.MarshalIndent(entries, "", "  ")
				if err != nil {
					return "", err
				}
				return writeArtifactFile(filepath.Join(outDir, name), append(payload, '\n'))
			}
			outcomesPath, err := writeManifest("query-outcomes.json", queryOutcomes)
			if err != nil {
				return err
			}
			retryPath, err := writeManifest("retry-queries.json", retryQueries)
			if err != nil {
				return err
			}
			batchOutcome := "success"
			if len(candidates) == 0 && usableAIResponseCount == 0 {
				batchOutcome = "zero_coverage"
			} else if incomplete {
				batchOutcome = "partial_success"
			}

			scheduledResultPages := 0
			completedResultPages := 0
			fastFailTriggered := false
			for _, stat := range stats {
				scheduledResultPages += stat.Scheduled
				completedResultPages += stat.Completed
				if stat.FastFail {
					fastFailTriggered = true
				}
			}
			nextCommands := []string{}
			if len(candidates) > 0 {
				nextCommands = []string{"jq -r '.[].url' " + candidateOut + " > " + filepath.Join(outDir, "visit-urls.txt"), "cdp workflow web-research extract --url-file " + filepath.Join(outDir, "visit-urls.txt") + " --out-dir " + filepath.Join(outDir, "pages") + " --json"}
			}
			recovery := []string{}
			if len(retryQueries) > 0 {
				recovery = append(recovery, "The batch deadline left pages unfinished. Read "+retryPath+" and retry those rows by engine with a larger --timeout or a smaller batch. Preserve time filters and reuse evidence from completed pages.")
			}
			if countSERPFailures(failures, "serp_blocked") > 0 {
				recovery = append(recovery, "A provider blocked one or more pages. Check failures for the blocked engine and workflow.fallback_triggered for fallback activity. Use another approved engine or stop for operator input if the provider requires it.")
			}
			if batchOutcome != "success" && len(recovery) == 0 {
				recovery = append(recovery, "The batch did not complete with usable evidence for all requested work. Inspect failures and query_outcomes before changing the query or engine.")
			}
			report := map[string]any{
				"recovery":       recovery,
				"ok":             batchOutcome == "success",
				"batch_outcome":  batchOutcome,
				"query_outcomes": queryOutcomes,
				"retry_queries":  retryQueries,
				"queries":        queries,
				"serps":          serpReports,
				"candidates":     candidates,
				"query_coverage": queryCoverage,
				"warnings":       warnings,
				"failures":       failures,
				"artifacts": map[string]string{
					"queries_json":        queriesPath,
					"query_outcomes_json": outcomesPath,
					"retry_queries_json":  retryPath,
					"candidates_json":     candidateOut,
					"candidates_tsv":      candidatesTSV,
				},
				"workflow": map[string]any{
					"name":                      "web-research-serp",
					"serp":                      serp,
					"serps":                     primarySerps,
					"google_ai":                 googleAI,
					"google_ai_source":          googleAISource,
					"google_ai_exclusive":       googleAIExclusive,
					"google_ai_response_count":  googleAIResponseCount,
					"engine_count":              len(primarySerps),
					"parallel_engines":          effectiveParallelEngines,
					"parallel_engine_count":     parallelEngineCount,
					"per_engine_parallel":       perEngineParallel,
					"engine_lanes":              engineLanes,
					"fallback_serp":             fallbackSerp,
					"resolved_fallback_serp":    resolvedFallbackSerp,
					"fallback_triggered":        fallbackTriggered,
					"fallback_reason":           fallbackReason,
					"query_count":               len(queries),
					"productive_query_count":    productiveQueryCount,
					"represented_query_count":   representedQueryCount,
					"omitted_query_count":       omittedQueryCount,
					"candidate_count":           len(candidates),
					"failure_count":             len(failures),
					"primary_candidate_count":   primaryCandidateCount,
					"primary_failure_count":     primaryFailureCount,
					"primary_blocked_failures":  primaryBlockedFailures,
					"warning_count":             len(warnings),
					"max_candidates":            maxCandidates,
					"result_pages":              resultPages,
					"scheduled_result_pages":    scheduledResultPages,
					"completed_result_pages":    completedResultPages,
					"fast_fail_blocked":         fastFailBlocked,
					"blocked_failure_threshold": blockedFailureLimit,
					"fast_fail_triggered":       fastFailTriggered,
					"progress":                  progress,
					"navigation_delay":          navigationDelay.String(),
					"parallel":                  parallel,
					"out_dir":                   outDir,
					"next_commands":             nextCommands,
				},
			}
			// Reporting and jq must be able to run after the sampling deadline.
			reportCtx := ctx
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				var cancel context.CancelFunc
				reportCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
			}
			summary := fmt.Sprintf("web-research-serp\t%d queries\t%d candidates\t%s", len(queries), len(candidates), batchOutcome)
			if err := a.render(reportCtx, strings.Join(append([]string{summary}, recovery...), "\n"), report); err != nil {
				return err
			}
			if strictExit && batchOutcome == "zero_coverage" {
				return &renderedResultExit{ExitCode: ExitCheckFailed}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&queryFile, "query-file", "", "query file: query or query<TAB>Google tbs time filter per row; blank and # comment rows ignored")
	cmd.Flags().StringVar(&serp, "serp", "google", "SERP extractor: google, bing, brave, duckduckgo, kagi, all, or a comma-separated engine list")
	cmd.Flags().StringVar(&googleAI, "google-ai", webResearchGoogleAIDefault, "Google-only rendered AI response policy: auto expands inline (default; config may select mode), mode navigates exclusive AI Mode, off disables capture")
	cmd.Flags().StringVar(&fallbackSerp, "fallback-serp", "auto", "fallback SERP after blocked zero-candidate primary runs: auto, none, google, bing, brave, duckduckgo, or kagi")
	cmd.Flags().IntVar(&maxCandidates, "max-candidates", 100, "maximum deduped candidates to emit; use 0 for no limit")
	cmd.Flags().StringVar(&candidateOut, "candidate-out", "", "path for deduped candidates JSON")
	cmd.Flags().StringVar(&outDir, "out-dir", "", "directory for SERP artifacts and candidate files")
	cmd.Flags().DurationVar(&wait, "wait", 30*time.Second, "hard deadline for each rendered SERP, including inline AI response arrival; use 0 for one immediate sample")
	cmd.Flags().DurationVar(&settle, "settle", 3*time.Second, "continuous content-fingerprint quiet time required after readiness thresholds pass; use 0 to disable")
	cmd.Flags().DurationVar(&navigationDelay, "navigation-delay", 0, "cancellable minimum delay between navigation starts in each SERP engine lane; no delay before the first navigation")
	cmd.Flags().StringVar(&waitUntil, "wait-until", "useful-content", "readiness policy: useful-content or dom-stable require enabled thresholds plus settling; load completes on document load")
	cmd.Flags().IntVar(&parallel, "parallel", 3, "maximum parallel SERP tabs, capped at 3")
	cmd.Flags().IntVar(&resultPages, "result-pages", 1, "SERP result pages per query to sample, capped at 3")
	cmd.Flags().IntVar(&minVisibleWords, "min-visible-words", 5, "enabled readiness and post-capture quality minimum for visible words; use 0 to disable")
	cmd.Flags().IntVar(&minMarkdownWords, "min-markdown-words", 5, "enabled post-capture quality minimum for Markdown words; use 0 to disable")
	cmd.Flags().IntVar(&minHTMLChars, "min-html-chars", 64, "enabled readiness and post-capture quality minimum for extracted HTML characters; use 0 to disable")
	cmd.Flags().StringVar(&progress, "progress", "none", "progress event stream: none or stderr")
	cmd.Flags().BoolVar(&fastFailBlocked, "fast-fail-blocked", false, "stop SERP sampling early after repeated consent, CAPTCHA, auth, or bot-check pages")
	cmd.Flags().IntVar(&blockedFailureThreshold, "blocked-failure-threshold", 3, "consecutive blocked SERP pages required before --fast-fail-blocked stops scheduling")
	cmd.Flags().BoolVar(&parallelEngines, "parallel-engines", true, "run comma-separated or all SERP engines concurrently with one reusable page lane per engine")
	cmd.Flags().BoolVar(&strictExit, "strict-exit", false, "exit 1 after emitting the report if the batch produced zero usable coverage")
	return cmd
}

func classifyWorkflowSERPFailure(err error, result renderedExtractResult) string {
	if blocked, _ := detectSERPBlocked(result); blocked {
		return "serp_blocked"
	}
	if err == nil && len(duckDuckGoPromoDomains(result.Links)) > 0 {
		return "serp_low_quality_candidates"
	}
	return classifyWorkflowExtractFailure(err)
}

func detectSERPBlocked(result renderedExtractResult) (bool, []string) {
	signals := make([]string, 0)
	finalURL := ""
	if workflow, ok := result.Report["workflow"].(map[string]any); ok {
		finalURL = fmt.Sprint(workflow["final_url"])
	}
	lowerURL := strings.ToLower(finalURL)
	if strings.Contains(lowerURL, "/sorry/") || strings.Contains(lowerURL, "captcha") || strings.Contains(lowerURL, "consent") || strings.Contains(lowerURL, "challenge") || strings.Contains(lowerURL, "signin") || strings.Contains(lowerURL, "login") {
		signals = append(signals, "blocked_final_url")
	}
	for _, warning := range result.Warnings {
		lower := strings.ToLower(warning)
		switch {
		case strings.HasPrefix(lower, "bing page text suggests a challenge"):
			signals = append(signals, "bing_challenge_text")
		case strings.HasPrefix(lower, "bing page text suggests a visual search fallback"):
			signals = append(signals, "bing_visual_search_fallback")
		case strings.HasPrefix(lower, "brave page text suggests a slider challenge"):
			signals = append(signals, "brave_slider_challenge")
		}
		if strings.Contains(lower, "consent") || strings.Contains(lower, "captcha") || strings.Contains(lower, "bot-check") || strings.Contains(lower, "auth") {
			signals = append(signals, "bot_check_warning")
		}
		if strings.Contains(lower, "unusual traffic") ||
			strings.Contains(lower, "not a robot") ||
			strings.Contains(lower, "enable javascript") ||
			strings.Contains(lower, "unfortunately, bots use") ||
			strings.Contains(lower, "select all squares") ||
			strings.Contains(lower, "page text suggests") ||
			strings.Contains(lower, "sign in") ||
			strings.Contains(lower, "login") {
			signals = append(signals, "block_page_text")
		}
		if strings.Contains(lower, "serp extraction found no") && strings.Contains(lower, "external result links") {
			signals = append(signals, "no_external_result_links")
		}
	}
	return stringListContains(signals, "blocked_final_url") || stringListContains(signals, "block_page_text") || (stringListContains(signals, "bot_check_warning") && stringListContains(signals, "no_external_result_links")), signals
}

func stringListContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func countSERPFailures(failures []map[string]any, errClass string) int {
	count := 0
	for _, failure := range failures {
		if fmt.Sprint(failure["err_class"]) == errClass {
			count++
		}
	}
	return count
}

func (a *app) newWorkflowWebResearchExtractCommand() *cobra.Command {
	var urlFile string
	var maxPages int
	var parallel int
	var outDir string
	var wait time.Duration
	var settle time.Duration
	var waitUntil string
	var selector string
	var contentExtractor string
	var minVisibleWords int
	var minMarkdownWords int
	var minHTMLChars int
	cmd := &cobra.Command{
		Use:   "extract",
		Short: "Extract selected research pages with bounded tab concurrency",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait < 0 || settle < 0 || maxPages < 0 || parallel < 0 || minVisibleWords < 0 || minMarkdownWords < 0 || minHTMLChars < 0 {
				return commandError("usage", "usage", "--wait, --settle, --max-pages, --parallel, and quality thresholds must be non-negative", ExitUsage, []string{"cdp workflow web-research extract --url-file tmp/urls.txt --json"})
			}
			if wait > 0 && settle > wait {
				return commandError("usage", "usage", "--settle must not exceed positive --wait", ExitUsage, []string{"cdp workflow web-research extract --url-file tmp/urls.txt --wait 15s --settle 2s --json"})
			}
			contentExtractor = strings.TrimSpace(strings.ToLower(contentExtractor))
			if contentExtractor == "" {
				contentExtractor = "auto"
			}
			if contentExtractor != "auto" && contentExtractor != "generic" {
				return commandError("usage", "usage", "--content-extractor must be auto or generic", ExitUsage, []string{"cdp workflow web-research extract --url-file tmp/urls.txt --content-extractor auto --json"})
			}
			urls, err := readWebResearchURLs(urlFile, maxPages)
			if err != nil {
				return err
			}
			if strings.TrimSpace(outDir) == "" {
				outDir = filepath.Join("tmp", "cdp-web-research", "pages")
			}
			requestedParallel := parallel
			if parallel == 0 {
				parallel = 4
			}
			if parallel > 10 {
				parallel = 10
			}

			ctx := cmd.Context()
			initialBudget := cdp.BrowserResourceBudget{}
			effectiveParallel := parallel
			backpressureApplied := false
			if len(urls) > 0 {
				client, closeClient, err := a.browserCDPClient(ctx)
				if err != nil {
					return commandError("connection_not_configured", "connection", err.Error(), ExitConnection, a.connectionRemediationCommands())
				}
				budget, budgetErr := a.enforceBrowserBudgetForNewPage(ctx, client)
				_ = closeClient(ctx)
				if budgetErr != nil {
					return budgetErr
				}
				initialBudget = budget
				if remaining := budget.RemainingTabs(); remaining > 0 && effectiveParallel > remaining {
					effectiveParallel = remaining
					backpressureApplied = true
				}
			}
			if effectiveParallel <= 0 {
				effectiveParallel = 1
			}

			type pageResult struct {
				Index  int
				URL    string
				Result renderedExtractResult
				Err    error
			}
			headless := a.browserModeName() == string(config.BrowserModeHeadless)
			results := make(chan pageResult, len(urls))
			launch := func(idx int) {
				rawURL := urls[idx]
				go func() {
					result, err := a.runRenderedExtractWorkflow(cmd, renderedExtractOptions{
						WorkflowName:       "web-research-extract",
						ArtifactTypePrefix: "web-research-extract",
						UsageCommand:       "cdp workflow web-research extract",
						RawURL:             rawURL,
						Selector:           selector,
						Wait:               wait,
						Settle:             settle,
						WaitUntil:          waitUntil,
						Formats:            "snapshot,text,html,markdown,links",
						OutDir:             filepath.Join(outDir, fmt.Sprintf("%03d-%s", idx+1, webResearchURLSlug(rawURL))),
						Serp:               "none",
						ContentExtractor:   contentExtractor,
						Limit:              80,
						MinVisibleWords:    minVisibleWords,
						MinMarkdownWords:   minMarkdownWords,
						MinHTMLChars:       minHTMLChars,
						RetryCollector:     headless,
					})
					results <- pageResult{Index: idx, URL: rawURL, Result: result, Err: err}
				}()
			}
			collected := make([]pageResult, 0, len(urls))
			nextIndex := 0
			active := 0
			currentParallel := effectiveParallel
			pageFailureCount := 0
			timeoutsByDomain := map[string]int{}
			infrastructureFailureCount := 0
			retriedAfterReconnect := false
			stopScheduling := false
			for len(collected) < len(urls) {
				for !stopScheduling && active < currentParallel && nextIndex < len(urls) {
					launch(nextIndex)
					nextIndex++
					active++
				}
				if active == 0 {
					break
				}
				result := <-results
				active--
				collected = append(collected, result)
				if result.Err == nil {
					continue
				}
				failureClass := classifyWorkflowExtractFailure(result.Err)
				if isInfrastructureFailureClass(failureClass) {
					infrastructureFailureCount++
					currentParallel = 1
					backpressureApplied = true
					if !retriedAfterReconnect {
						if err := a.repairDaemonForWorkflow(ctx); err == nil {
							retriedAfterReconnect = true
						} else {
							stopScheduling = true
						}
					} else {
						stopScheduling = true
					}
					continue
				}
				pageFailureCount++
				if failureClass == "page_timeout" {
					if parsed, err := url.Parse(result.URL); err == nil && parsed.Hostname() != "" {
						timeoutsByDomain[strings.ToLower(parsed.Hostname())]++
					}
				}
				if pageFailureCount >= 3 || (headless && failureClass == "page_timeout") {
					currentParallel = 1
					backpressureApplied = true
				}
			}
			remainingURLs := append([]string(nil), urls[nextIndex:]...)

			pages := make([]map[string]any, 0, len(urls))
			qualities := make([]map[string]any, 0, len(urls))
			failures := make([]map[string]any, 0)
			warnings := make([]string, 0)
			qualityFailureCount := 0
			for _, result := range collected {
				if result.Err != nil {
					class := classifyWorkflowExtractFailure(result.Err)
					failure := map[string]any{"url": result.URL, "error": result.Err.Error(), "err_class": class}
					if class == "invocation_lease_unavailable" {
						failure["retryable"] = true
					}
					failures = append(failures, failure)
					continue
				}
				pages = append(pages, map[string]any{"url": result.URL, "report": result.Result.Report})
				quality, _ := result.Result.Report["quality"].(map[string]any)
				artifacts, _ := result.Result.Report["artifacts"].(map[string]string)
				qualities = append(qualities, map[string]any{"url": result.URL, "quality": quality, "warnings": result.Result.Warnings, "artifacts": artifacts})
				qualityPassed, _ := quality["passed"].(bool)
				if !qualityPassed {
					qualityFailureCount++
					pageFailureCount++
					failures = append(failures, map[string]any{
						"url":       result.URL,
						"err_class": "quality_gate_failed",
						"error":     "captured artifacts did not satisfy every enabled extraction quality gate",
						"retryable": true,
						"quality":   quality,
						"artifacts": artifacts,
					})
				}
				for _, warning := range result.Result.Warnings {
					warnings = append(warnings, result.URL+": "+warning)
				}
			}
			sort.SliceStable(pages, func(i, j int) bool { return fmt.Sprint(pages[i]["url"]) < fmt.Sprint(pages[j]["url"]) })
			qualityPath := filepath.Join(outDir, "page-quality.json")
			qualityPayload, err := json.MarshalIndent(qualities, "", "  ")
			if err != nil {
				return commandError("internal", "internal", fmt.Sprintf("marshal page quality: %v", err), ExitInternal, []string{"cdp workflow web-research extract --json"})
			}
			qualityPath, err = writeArtifactFile(qualityPath, append(qualityPayload, '\n'))
			if err != nil {
				return err
			}
			failuresPath := filepath.Join(outDir, "failures.json")
			failuresPayload, err := json.MarshalIndent(failures, "", "  ")
			if err != nil {
				return commandError("internal", "internal", fmt.Sprintf("marshal extraction failures: %v", err), ExitInternal, []string{"cdp workflow web-research extract --json"})
			}
			failuresPath, err = writeArtifactFile(failuresPath, append(failuresPayload, '\n'))
			if err != nil {
				return err
			}
			failedURLs := make([]string, 0, len(failures))
			for _, failure := range failures {
				failedURLs = append(failedURLs, fmt.Sprint(failure["url"]))
			}
			failedURLsPath, err := writeArtifactFile(filepath.Join(outDir, "failed-urls.txt"), []byte(strings.Join(failedURLs, "\n")+newlineIfNotEmpty(failedURLs)))
			if err != nil {
				return err
			}
			remainingURLsPath, err := writeArtifactFile(filepath.Join(outDir, "remaining-urls.txt"), []byte(strings.Join(remainingURLs, "\n")+newlineIfNotEmpty(remainingURLs)))
			if err != nil {
				return err
			}
			retryParallel := saferWebResearchRetryParallel(effectiveParallel, backpressureApplied)
			retryContext := webResearchRetryExecutionContext{
				BrowserMode: a.browserModeName(),
				StateDir:    a.opts.stateDir,
				Connection:  a.opts.connection,
				BrowserURL:  a.opts.browserURL,
			}
			retryCommandPath, err := writeArtifactFile(filepath.Join(outDir, "retry-command.sh"), []byte(webResearchRetryCommand(outDir, retryContext, wait, settle, waitUntil, selector, contentExtractor, maxPages, minVisibleWords, minMarkdownWords, minHTMLChars, retryParallel)))
			if err != nil {
				return err
			}

			report := map[string]any{
				"ok":        len(failures) == 0,
				"pages":     pages,
				"quality":   qualities,
				"warnings":  warnings,
				"failures":  failures,
				"artifacts": map[string]string{"page_quality_json": qualityPath, "failures_json": failuresPath, "failed_urls": failedURLsPath, "remaining_urls": remainingURLsPath, "retry_command": retryCommandPath},
				"workflow": map[string]any{
					"name":                    "web-research-extract",
					"url_count":               len(urls),
					"page_count":              len(pages),
					"failure_count":           len(failures),
					"page_failures":           pageFailureCount,
					"timeouts_by_domain":      timeoutsByDomain,
					"quality_failure_count":   qualityFailureCount,
					"infrastructure_failures": infrastructureFailureCount,
					"warning_count":           len(warnings),
					"max_pages":               maxPages,
					"requested_parallel":      requestedParallel,
					"parallel":                effectiveParallel,
					"parallel_cap":            10,
					"backpressure_applied":    backpressureApplied,
					"retried_after_reconnect": retriedAfterReconnect,
					"remaining_url_count":     len(remainingURLs),
					"initial_resource_budget": initialBudget,
					"retry_parallel":          retryParallel,
					"content_extractor":       contentExtractor,
					"retry_artifacts":         map[string]string{"failed_urls": failedURLsPath, "remaining_urls": remainingURLsPath, "retry_command": retryCommandPath},
					"out_dir":                 outDir,
					"next_commands":           []string{"jq '.[] | select((.warnings | length) > 0)' " + qualityPath, "jq -r '.[].url' " + failuresPath, "sh " + retryCommandPath},
				},
			}
			return a.render(ctx, fmt.Sprintf("web-research-extract\t%d pages\t%d failures", len(pages), len(failures)), report)
		},
	}
	cmd.Flags().StringVar(&urlFile, "url-file", "", "newline-delimited URLs to extract")
	cmd.Flags().IntVar(&maxPages, "max-pages", 100, "maximum URLs to extract; use 0 for no limit")
	cmd.Flags().IntVar(&parallel, "parallel", 4, "maximum parallel page tabs; default 4, hard-capped at 10 and bounded by remaining tab budget")
	cmd.Flags().StringVar(&outDir, "out-dir", "", "directory for page artifacts")
	cmd.Flags().DurationVar(&wait, "wait", 15*time.Second, "hard deadline for each rendered page; use 0 for one immediate sample")
	cmd.Flags().DurationVar(&settle, "settle", 2*time.Second, "continuous content-fingerprint quiet time required after readiness thresholds pass; use 0 to disable")
	cmd.Flags().StringVar(&waitUntil, "wait-until", "useful-content", "readiness policy: useful-content or dom-stable require enabled thresholds plus settling; load completes on document load")
	cmd.Flags().StringVar(&selector, "selector", "body", "CSS selector for readiness and generic capture/fallback; auto uses semantic roots for arXiv/Hacker News plus strict X, LinkedIn, and Reddit post, thread, and profile-feed routes")
	cmd.Flags().StringVar(&contentExtractor, "content-extractor", "auto", "content extractor: auto selects native source profiles; generic preserves legacy HTML conversion")
	cmd.Flags().IntVar(&minVisibleWords, "min-visible-words", 5, "enabled readiness and post-capture quality minimum for visible words; use 0 to disable")
	cmd.Flags().IntVar(&minMarkdownWords, "min-markdown-words", 5, "enabled post-capture quality minimum for Markdown words; use 0 to disable")
	cmd.Flags().IntVar(&minHTMLChars, "min-html-chars", 64, "enabled readiness and post-capture quality minimum for extracted HTML characters; use 0 to disable")
	return cmd
}

func classifyWorkflowExtractFailure(err error) string {
	if err == nil {
		return ""
	}
	var rpcErr *daemon.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == "lease_touch_failed" {
		return "invocation_lease_unavailable"
	}
	var cmdErr *CommandError
	if errors.As(err, &cmdErr) {
		switch cmdErr.Code {
		case "timeout":
			return "page_timeout"
		case "browser_resource_budget_exceeded":
			return "browser_resource_budget_exceeded"
		case "permission_pending":
			return "permission_pending"
		case "connection_not_configured", "connection_failed":
			if looksLikeDaemonDisconnect(cmdErr.Error()) {
				return "daemon_disconnected"
			}
		default:
			if cmdErr.Class == "connection" && looksLikeDaemonDisconnect(cmdErr.Error()) {
				return "daemon_disconnected"
			}
		}
	}
	message := err.Error()
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(message), "context deadline exceeded") {
		return "page_timeout"
	}
	if looksLikeDaemonDisconnect(message) {
		return "daemon_disconnected"
	}
	return "collector_error"
}

func looksLikeDaemonDisconnect(message string) bool {
	message = strings.ToLower(message)
	needles := []string{"use of closed network connection", "daemon runtime socket", "daemon runtime state", "running cdp daemon", "connection is closed", "failed to get reader", "broken pipe"}
	for _, needle := range needles {
		if strings.Contains(message, needle) {
			return true
		}
	}
	return false
}

func isInfrastructureFailureClass(class string) bool {
	switch class {
	case "daemon_disconnected", "permission_pending", "browser_resource_budget_exceeded":
		return true
	default:
		return false
	}
}

func (a *app) repairDaemonForWorkflow(ctx context.Context) error {
	if a.opts.autoConnect && !a.opts.activeProbe {
		return fmt.Errorf("auto-connect daemon repair requires human approval")
	}
	_, err := a.runDaemonStart(ctx, daemonStartConfig{connectionName: a.connectionStateName(ctx), remember: true})
	return err
}

func newlineIfNotEmpty(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return "\n"
}

func saferWebResearchRetryParallel(effectiveParallel int, backpressureApplied bool) int {
	parallel := effectiveParallel
	if parallel <= 0 {
		parallel = 1
	}
	if parallel > 4 {
		parallel = 4
	}
	if backpressureApplied && parallel > 2 {
		parallel = 2
	}
	return parallel
}

type webResearchRetryExecutionContext struct {
	BrowserMode string
	StateDir    string
	Connection  string
	BrowserURL  string
}

func webResearchRetryCommand(outDir string, execution webResearchRetryExecutionContext, wait, settle time.Duration, waitUntil, selector, contentExtractor string, maxPages, minVisibleWords, minMarkdownWords, minHTMLChars, parallel int) string {
	failedURLFile := filepath.Join(outDir, "failed-urls.txt")
	parts := []string{
		"cdp", "--browser-mode", execution.BrowserMode,
	}
	for _, option := range []struct {
		flag  string
		value string
	}{
		{flag: "--state-dir", value: execution.StateDir},
		{flag: "--connection", value: execution.Connection},
		{flag: "--browser-url", value: execution.BrowserURL},
	} {
		if strings.TrimSpace(option.value) != "" {
			parts = append(parts, option.flag, option.value)
		}
	}
	parts = append(parts,
		"workflow", "web-research", "extract",
		"--url-file", failedURLFile,
		"--out-dir", outDir,
	)
	if maxPages > 0 {
		parts = append(parts, "--max-pages", fmt.Sprint(maxPages))
	}
	parts = append(parts,
		"--parallel", fmt.Sprint(parallel),
		"--wait", wait.String(),
		"--settle", settle.String(),
		"--wait-until", waitUntil,
		"--selector", selector,
		"--content-extractor", contentExtractor,
		"--min-visible-words", fmt.Sprint(minVisibleWords),
		"--min-markdown-words", fmt.Sprint(minMarkdownWords),
		"--min-html-chars", fmt.Sprint(minHTMLChars),
		"--json",
	)
	quoted := make([]string, 0, len(parts))
	for _, part := range parts {
		quoted = append(quoted, shellQuote(part))
	}
	return "#!/bin/sh\nset -eu\n" + strings.Join(quoted, " ") + "\n"
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	if strings.IndexFunc(value, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '/' || r == '.' || r == ':' || r == '=' || r == ',' || r == '+' || r == '@' || (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'))
	}) == -1 {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
