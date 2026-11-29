package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

// contextOrigins retains observed top-level frame origins for contexts created
// through this daemon connection. It never attaches to default profile pages.
type contextOrigins struct {
	lifetime context.Context
	client   *cdp.Client

	startMu sync.Mutex
	browser string
	mu      sync.Mutex
	origins map[string]map[string]struct{}
	pages   map[string]observedPage // by observer session ID
	reads   map[string]struct{}     // temporary export target IDs
	failed  bool
}

type observedPage struct{ targetID, contextID string }

type observedFrame struct {
	ParentID       string
	SecurityOrigin string
	UnreachableURL string
}

func (o *contextOrigins) track(ctx context.Context, id string) error {
	o.startMu.Lock()
	defer o.startMu.Unlock()
	if o.browser == "" {
		var attached struct{ SessionID string }
		if err := o.client.Call(ctx, "Target.attachToBrowserTarget", nil, &attached); err != nil {
			return err
		}
		if attached.SessionID == "" {
			return fmt.Errorf("Chrome returned no observer session ID")
		}
		events := make(chan cdp.TargetInfo, 128)
		unsubscribe := o.client.SubscribeEvent("*", func(event cdp.Event) bool {
			o.mu.Lock()
			defer o.mu.Unlock()
			if event.SessionID == attached.SessionID {
				switch event.Method {
				case "Target.targetCreated":
					var params struct{ TargetInfo cdp.TargetInfo }
					if json.Unmarshal(event.Params, &params) == nil && params.TargetInfo.Type == "page" && o.origins[params.TargetInfo.BrowserContextID] != nil {
						select {
						case events <- params.TargetInfo:
						default:
							o.failed = true
						}
					}
				case "Target.targetDestroyed":
					var params struct{ TargetID string }
					if json.Unmarshal(event.Params, &params) == nil {
						if _, read := o.reads[params.TargetID]; read {
							delete(o.reads, params.TargetID)
							for session, page := range o.pages {
								if page.targetID == params.TargetID {
									delete(o.pages, session)
								}
							}
						}
					}
				case "Target.detachedFromTarget":
					var params struct{ SessionID string }
					if json.Unmarshal(event.Params, &params) == nil {
						delete(o.pages, params.SessionID)
					}
				}
				return true
			}
			page, owned := o.pages[event.SessionID]
			if !owned {
				return false
			}
			if event.Method == "Page.frameNavigated" {
				var params struct{ Frame observedFrame }
				if json.Unmarshal(event.Params, &params) == nil {
					o.record(page, params.Frame)
				}
			}
			return true
		})
		if err := o.client.CallSession(ctx, attached.SessionID, "Target.setDiscoverTargets", map[string]any{
			"discover": true, "filter": []map[string]any{{"type": "page"}},
		}, nil); err != nil {
			unsubscribe()
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = o.client.Call(cleanup, "Target.detachFromTarget", map[string]string{"sessionId": attached.SessionID}, nil)
			return err
		}
		o.browser = attached.SessionID
		go func() {
			defer unsubscribe()
			o.observe(attached.SessionID, events)
		}()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.origins[id] = make(map[string]struct{})
	return nil
}

func (o *contextOrigins) observe(browser string, events <-chan cdp.TargetInfo) {
	for {
		select {
		case target := <-events:
			o.observePage(browser, target)
		case <-o.lifetime.Done():
			return
		}
	}
}

func (o *contextOrigins) observePage(browser string, target cdp.TargetInfo) {
	o.mu.Lock()
	_, owned := o.origins[target.BrowserContextID]
	_, read := o.reads[target.TargetID]
	o.mu.Unlock()
	if !owned || read {
		return
	}
	ctx, cancel := context.WithTimeout(o.lifetime, 3*time.Second)
	defer cancel()
	var attached struct{ SessionID string }
	if err := o.client.CallSession(ctx, browser, "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil || attached.SessionID == "" {
		return
	}
	o.mu.Lock()
	page := observedPage{targetID: target.TargetID, contextID: target.BrowserContextID}
	o.pages[attached.SessionID] = page
	o.mu.Unlock()
	if err := o.client.CallSession(ctx, attached.SessionID, "Page.enable", nil, nil); err != nil {
		_ = o.client.CallSession(ctx, browser, "Target.detachFromTarget", map[string]string{"sessionId": attached.SessionID}, nil)
		return
	}
	var result struct{ FrameTree struct{ Frame observedFrame } }
	if err := o.client.CallSession(ctx, attached.SessionID, "Page.getFrameTree", nil, &result); err == nil {
		o.mu.Lock()
		if o.pages[attached.SessionID] == page {
			o.record(page, result.FrameTree.Frame)
		}
		o.mu.Unlock()
	}
}

func (o *contextOrigins) record(page observedPage, frame observedFrame) {
	_, read := o.reads[page.targetID]
	if origins := o.origins[page.contextID]; !read && origins != nil && frame.ParentID == "" && frame.UnreachableURL == "" &&
		(strings.HasPrefix(frame.SecurityOrigin, "http://") || strings.HasPrefix(frame.SecurityOrigin, "https://")) {
		origins[frame.SecurityOrigin] = struct{}{}
	}
}

func (o *contextOrigins) list(id string) ([]string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	origins, ok := o.origins[id]
	if !ok || o.failed {
		return nil, fmt.Errorf("origin history is unavailable for this browser context; pass --origin explicitly")
	}
	result := make([]string, 0, len(origins))
	for origin := range origins {
		result = append(result, origin)
	}
	sort.Strings(result)
	return result, nil
}

func (o *contextOrigins) ignoreRead(contextID, targetID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.origins[contextID] != nil {
		if o.reads == nil {
			o.reads = make(map[string]struct{})
		}
		o.reads[targetID] = struct{}{}
	}
}

func (o *contextOrigins) release(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.origins, id)
}
