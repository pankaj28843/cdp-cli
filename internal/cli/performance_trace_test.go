package cli

import (
	"encoding/json"
	"testing"
)

func TestPerformanceTraceInsightsDoNotClaimMissingMetrics(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"traceEvents": []map[string]any{{"name": "RunTask", "ts": 1, "dur": 10000}}})
	if err != nil {
		t.Fatal(err)
	}
	insights := performanceTraceInsights(raw)
	for _, name := range []string{"lcp", "cls", "blocking_requests", "interaction_latency"} {
		insight := insights[name].(map[string]any)
		if available, _ := insight["available"].(bool); available || insight["reason"] == "" {
			t.Fatalf("%s insight = %+v, want unavailable with reason", name, insight)
		}
	}
	longTasks := insights["long_tasks"].(map[string]any)
	if available, _ := longTasks["available"].(bool); !available || longTasks["count"] != 0 {
		t.Fatalf("long_tasks insight = %+v, want available zero count", longTasks)
	}
}

func TestPerformanceTraceInsightsRejectInvalidTrace(t *testing.T) {
	insights := performanceTraceInsights([]byte("not-json"))
	for name, raw := range insights {
		insight := raw.(map[string]any)
		if available, _ := insight["available"].(bool); available || insight["reason"] == "" {
			t.Fatalf("%s insight = %+v, want honest unavailable result", name, insight)
		}
	}
}

func TestPerformanceTraceInteractionLatency(t *testing.T) {
	insights := performanceTraceInsights([]byte(`[
		{"name":"EventTiming","ph":"e","pid":1,"id":"0x1","ts":140000},
		{"name":"EventTiming","ph":"b","pid":1,"id":"0x1","ts":20000,"args":{"data":{"interactionId":7}}},
		{"name":"EventTiming","ph":"e","pid":2,"id":"0x1","ts":450000},
		{"name":"EventTiming","ph":"b","pid":1,"id":"0x2","ts":25000,"args":{"data":{"interactionId":7}}},
		{"name":"EventTiming","ph":"e","pid":1,"id":"0x3","ts":900000},
		{"name":"EventTiming","ph":"b","pid":1,"id":"0x3","ts":20000,"args":{"data":{"interactionId":0}}}
	]`))
	insight, _ := insights["interaction_latency"].(map[string]any)
	if insight["available"] != true || insight["max_ms"] != 120.0 {
		t.Fatalf("interaction latency = %+v, want available trace-window maximum of 120 ms", insight)
	}
}
