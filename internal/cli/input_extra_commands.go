package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
	"github.com/spf13/cobra"
)

type selectResult struct {
	URL            string     `json:"url,omitempty"`
	Title          string     `json:"title,omitempty"`
	Selector       string     `json:"selector"`
	Count          int        `json:"count"`
	Selected       bool       `json:"selected"`
	Trial          bool       `json:"trial,omitempty"`
	Force          bool       `json:"force,omitempty"`
	Value          string     `json:"value"`
	Previous       string     `json:"previous,omitempty"`
	RequestedValue string     `json:"requested_value,omitempty"`
	MatchedBy      string     `json:"matched_by,omitempty"`
	SelectedValues []string   `json:"selected_values,omitempty"`
	Verified       *bool      `json:"verified,omitempty"`
	Error          *evalError `json:"error,omitempty"`
}

type checkResult struct {
	URL             string     `json:"url,omitempty"`
	Title           string     `json:"title,omitempty"`
	Selector        string     `json:"selector"`
	Count           int        `json:"count"`
	Checked         bool       `json:"checked"`
	DesiredChecked  bool       `json:"desired_checked"`
	PreviousChecked bool       `json:"previous_checked"`
	Changed         bool       `json:"changed"`
	Already         bool       `json:"already,omitempty"`
	Trial           bool       `json:"trial,omitempty"`
	Force           bool       `json:"force,omitempty"`
	Tag             string     `json:"tag,omitempty"`
	Type            string     `json:"type,omitempty"`
	Role            string     `json:"role,omitempty"`
	Name            string     `json:"name,omitempty"`
	Error           *evalError `json:"error,omitempty"`
}

type fileResult struct {
	URL            string     `json:"url,omitempty"`
	Title          string     `json:"title,omitempty"`
	Selector       string     `json:"selector"`
	Count          int        `json:"count"`
	Accepted       bool       `json:"accepted"`
	FileSet        bool       `json:"file_set"`
	Trial          bool       `json:"trial,omitempty"`
	Path           string     `json:"path,omitempty"`
	FileName       string     `json:"file_name,omitempty"`
	ContentOmitted bool       `json:"content_omitted"`
	Tag            string     `json:"tag,omitempty"`
	Type           string     `json:"type,omitempty"`
	Error          *evalError `json:"error,omitempty"`
}

type fileChooserResult struct {
	BackendNodeID  int      `json:"backend_node_id"`
	NodeID         int      `json:"node_id,omitempty"`
	Tag            string   `json:"tag"`
	Type           string   `json:"type"`
	Multiple       bool     `json:"multiple"`
	Accept         string   `json:"accept,omitempty"`
	Trial          bool     `json:"trial,omitempty"`
	FilesSet       bool     `json:"files_set"`
	FileCount      int      `json:"file_count"`
	Paths          []string `json:"paths"`
	FileNames      []string `json:"file_names"`
	ContentOmitted bool     `json:"content_omitted"`
}

type scrollViewportEvidence struct {
	Rect            snapshotRect `json:"rect"`
	InViewport      bool         `json:"in_viewport"`
	FullyInViewport bool         `json:"fully_in_viewport"`
	ViewportWidth   float64      `json:"viewport_width"`
	ViewportHeight  float64      `json:"viewport_height"`
	ScrollX         float64      `json:"scroll_x"`
	ScrollY         float64      `json:"scroll_y"`
}

type scrollResult struct {
	URL      string                 `json:"url,omitempty"`
	Title    string                 `json:"title,omitempty"`
	Selector string                 `json:"selector"`
	Count    int                    `json:"count"`
	Scrolled bool                   `json:"scrolled"`
	Changed  bool                   `json:"changed"`
	Trial    bool                   `json:"trial,omitempty"`
	Block    string                 `json:"block"`
	Inline   string                 `json:"inline"`
	Before   scrollViewportEvidence `json:"before"`
	After    scrollViewportEvidence `json:"after"`
	Error    *evalError             `json:"error,omitempty"`
}

func (a *app) newFocusCommand() *cobra.Command {
	return a.newFormControlCommand("focus", "Focus the first matching element for a CSS selector", focusExpression)
}

func (a *app) newClearCommand() *cobra.Command {
	return a.newFormControlCommand("clear", "Clear the value of the first matching form control", clearExpression)
}

func (a *app) newFormControlCommand(name, short string, expression func(string) string) *cobra.Command {
	var targetID, urlContains, titleContains, frameID string
	cmd := &cobra.Command{
		Use:     name + " <selector>",
		Short:   short,
		Args:    cobra.ExactArgs(1),
		Example: "  cdp " + name + " '#control' --target <page-id> --frame <frame-id> --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)
			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}
				var result map[string]any
				if err := evaluateJSONValueInContext(ctx, session, contextID, expression(args[0]), name, &result); err != nil {
					return err
				}
				report := map[string]any{"ok": true, "target": pageRow(target), name: result}
				if frameID != "" {
					report["frame_id"] = frameID
				}
				addInputTargetIndexEvidence(report, targetIndex)
				return a.render(ctx, fmt.Sprintf("%s\t%s", name, args[0]), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	return cmd
}

func (a *app) newCheckCommand() *cobra.Command {
	return a.newCheckedCommand("check", true)
}

func (a *app) newUncheckCommand() *cobra.Command {
	return a.newCheckedCommand("uncheck", false)
}

func (a *app) newCheckedCommand(name string, desired bool) *cobra.Command {
	var targetID, urlContains, titleContains, frameID string
	var locatorOpts locatorActionOptions
	var trial bool
	var force bool
	actionName := "checked"
	short := "Check a checkbox or radio control by CSS selector or strict locator"
	if !desired {
		actionName = "unchecked"
		short = "Uncheck a checkbox or radio control by CSS selector or strict locator"
	}
	cmd := &cobra.Command{
		Use:   name + " <selector-or-locator>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			runCheck := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, args[0], locatorOpts, name)
				if err != nil {
					return err
				}
				actionability, err := evaluateActionabilityInContext(ctx, session, contextID, selector, name, "")
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp "+name+" 'Subscribe to newsletter' --by label --trial --json")
				}
				prepareActionability(&actionability, name, trial, force)
				var autoScroll *scrollResult
				if !trial && shouldAutoScrollBeforePointerAction(name, actionability) {
					scrolled, err := autoScrollPointerTargetInContext(ctx, session, contextID, selector)
					if err != nil {
						return err
					}
					autoScroll = &scrolled
					if scrolled.Error == nil && scrolled.After.InViewport {
						actionability, err = evaluateActionabilityInContext(ctx, session, contextID, selector, name, "")
						if err != nil {
							return err
						}
						if actionability.Error != nil {
							return invalidSelectorError(selector, actionability.Error, "cdp "+name+" 'Subscribe to newsletter' --by label --trial --json")
						}
						prepareActionability(&actionability, name, trial, force)
					}
				}

				result := checkResult{
					URL:            actionability.URL,
					Title:          actionability.Title,
					Selector:       selector,
					Count:          actionability.Count,
					DesiredChecked: desired,
					Trial:          trial,
					Force:          force,
				}
				if trial && actionability.Actionable {
					if err := evaluateJSONValueInContext(ctx, session, contextID, checkExpression(selector, desired, false), name+" trial", &result); err != nil {
						return err
					}
					result.Trial = true
					result.Force = force
					if result.Error != nil {
						return checkCommandResultError(name, selector, result.Error)
					}
				}
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if autoScroll != nil {
					report["auto_scroll"] = autoScroll
				}
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"], report[name] = actionability.Actionable, action, result
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage(name, selector, actionability), ExitCheckFailed, actionabilityRemediations(name, args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}

				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				if err := evaluateJSONValueInContext(ctx, session, contextID, checkExpression(selector, desired, true), name, &result); err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					return checkCommandResultError(name, selector, result.Error)
				}
				if result.Checked != desired {
					return commandError(name+"_failed", "check_failed", fmt.Sprintf("%s %q did not reach checked state %t", name, selector, desired), ExitCheckFailed, []string{"cdp form get " + shellQuote(selector) + " --json"})
				}
				report["ok"], report["action"], report[name] = true, actionName, result
				return a.render(ctx, fmt.Sprintf("%s\t%s\t%s", actionName, target.TargetID, result.Selector), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, runCheck)
			}
			return runCheck(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without changing checked state")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential checked-state actionability checks and record skipped checks in JSON")
	return cmd
}

func checkCommandResultError(action, selector string, err *evalError) error {
	if err == nil {
		return nil
	}
	switch err.Name {
	case "InvalidTargetError":
		return commandError("invalid_target", "usage", fmt.Sprintf("%s %q: %s", action, selector, err.Message), ExitUsage, []string{"cdp form get " + shellQuote(selector) + " --json"})
	case "StateMismatchError":
		return commandError(action+"_failed", "check_failed", fmt.Sprintf("%s %q: %s", action, selector, err.Message), ExitCheckFailed, []string{"cdp form get " + shellQuote(selector) + " --json"})
	default:
		return commandError("invalid_selector", "usage", fmt.Sprintf("%s %q: %s", action, selector, err.Message), ExitUsage, []string{"cdp " + action + " input[type=checkbox] --json"})
	}
}

func (a *app) newScrollCommand() *cobra.Command {
	var targetID, urlContains, titleContains, frameID string
	var locatorOpts locatorActionOptions
	var trial bool
	var block, inline string
	cmd := &cobra.Command{
		Use:     "scroll <selector-or-locator>",
		Short:   "Scroll a CSS selector or strict locator into the viewport and report before/after evidence",
		Args:    cobra.ExactArgs(1),
		Example: "  cdp scroll '#control' --target <page-id> --frame <frame-id> --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			block, err = normalizeScrollAlignment(block, "--block")
			if err != nil {
				return err
			}
			inline, err = normalizeScrollAlignment(inline, "--inline")
			if err != nil {
				return err
			}

			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)
			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, args[0], locatorOpts, "scroll")
				if err != nil {
					return err
				}
				actionability, err := evaluateActionabilityInContext(ctx, session, contextID, selector, "scroll", "")
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp scroll '#target' --trial --json")
				}
				prepareActionability(&actionability, "scroll", trial, false)
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				if frameID != "" {
					report["frame_id"] = frameID
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if !actionability.Actionable {
					result := scrollResult{
						URL:      actionability.URL,
						Title:    actionability.Title,
						Selector: selector,
						Count:    actionability.Count,
						Trial:    trial,
						Block:    block,
						Inline:   inline,
					}
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"], report["scroll"] = false, action, result
					return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("scroll", selector, actionability), ExitCheckFailed, actionabilityRemediations("scroll", args[0], selector, locatorOpts), report)
				}

				if frameID != "" && !trial {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}
				var result scrollResult
				if err := evaluateJSONValueInContext(ctx, session, contextID, scrollExpression(selector, block, inline, !trial), "scroll", &result); err != nil {
					return err
				}
				result.Trial = trial
				result.Block = block
				result.Inline = inline
				if result.Error != nil {
					return invalidSelectorError(selector, result.Error, "cdp scroll '#target' --json")
				}
				report["ok"], report["action"], report["scroll"] = true, "scrolled", result
				if trial {
					report["action"] = "trial"
				} else if !result.After.InViewport {
					report["ok"] = false
				}
				if !trial && !result.After.InViewport {
					return commandErrorWithData("scroll_failed", "check_failed", fmt.Sprintf("scroll %q did not bring the element into the viewport", selector), ExitCheckFailed, []string{"cdp layout overflow --json", "cdp scroll " + shellQuote(selector) + " --block center --json"}, report)
				}
				return a.render(ctx, fmt.Sprintf("%s\t%s\t%s", report["action"], target.TargetID, selector), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&trial, "trial", false, "resolve the target and report scroll evidence without changing page scroll")
	cmd.Flags().StringVar(&block, "block", "center", "vertical scroll alignment: start, center, end, or nearest")
	cmd.Flags().StringVar(&inline, "inline", "nearest", "horizontal scroll alignment: start, center, end, or nearest")
	return cmd
}

func normalizeScrollAlignment(value, flag string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "start", "center", "end", "nearest":
		return value, nil
	default:
		return "", commandError("usage", "usage", flag+" must be start, center, end, or nearest", ExitUsage, []string{"cdp scroll '#target' --block center --inline nearest --json"})
	}
}

func (a *app) newSelectCommand() *cobra.Command {
	var targetID, urlContains, titleContains, frameID string
	var locatorOpts locatorActionOptions
	var trial bool
	var force bool
	var waitText string
	var waitSelector string
	var poll time.Duration
	cmd := &cobra.Command{
		Use:   "select <selector-or-locator> <value>",
		Short: "Select an option value in the first matching select control by CSS selector or strict locator",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			hasWaitText := strings.TrimSpace(waitText) != ""
			hasWaitSelector := strings.TrimSpace(waitSelector) != ""
			if hasWaitText && hasWaitSelector {
				return commandError("usage", "usage", "use only one select wait mode: --wait-text or --wait-selector", ExitUsage, []string{"cdp select Plan pro --by label --wait-text Pro --json"})
			}
			if poll <= 0 {
				return commandError("usage", "usage", "--poll must be positive", ExitUsage, []string{"cdp select Plan pro --by label --wait-text Pro --poll 250ms --json"})
			}
			if trial && (hasWaitText || hasWaitSelector) {
				return commandError("usage", "usage", "--trial does not change the page, so it cannot use select wait flags", ExitUsage, []string{"cdp select Plan pro --by label --wait-text Pro --json"})
			}
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)

			runSelect := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {
				selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, args[0], locatorOpts, "select")
				if err != nil {
					return err
				}
				actionability, err := evaluateActionabilityInContext(ctx, session, contextID, selector, "select", "")
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp select 'select[name=plan]' pro --trial --json")
				}
				prepareActionability(&actionability, "select", trial, force)
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if frameID != "" {
					report["parent_target_id"], report["frame_id"] = target.TargetID, frameID
				}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if trial || !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"] = actionability.Actionable, action
					report["select"] = selectResult{URL: actionability.URL, Title: actionability.Title, Selector: selector, Count: actionability.Count, Trial: trial, Force: force, Value: args[1], RequestedValue: args[1]}
					if !actionability.Actionable {
						return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("select", selector, actionability), ExitCheckFailed, actionabilityRemediations("select", args[0], selector, locatorOpts), report)
					}
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}

				if frameID != "" {
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
				}

				var result selectResult
				if err := evaluateJSONValueInContext(ctx, session, contextID, selectExpression(selector, args[1]), "select", &result); err != nil {
					return err
				}
				result.Force = force
				if result.Error != nil {
					if result.Error.Name == "OptionNotFoundError" {
						return commandError("option_not_found", "check_failed", fmt.Sprintf("select %q: %s", selector, result.Error.Message), ExitCheckFailed, []string{"cdp form get " + shellQuote(selector) + " --json"})
					}
					return commandError("invalid_selector", "usage", fmt.Sprintf("select %q: %s", selector, result.Error.Message), ExitUsage, []string{"cdp select 'select[name=plan]' pro --json"})
				}
				if !result.Selected {
					return commandError("option_not_selected", "check_failed", fmt.Sprintf("select %q did not select value %q", selector, args[1]), ExitCheckFailed, []string{"cdp form get " + shellQuote(selector) + " --json"})
				}
				verified := true
				if hasWaitText || hasWaitSelector {
					criteria := actionWaitCriteria{Text: waitText, Selector: waitSelector}
					var wait waitResult
					if frameID == "" {
						wait, err = waitForActionVerification(ctx, root, poll, criteria)
					} else {
						wait, err = waitForFrameActionVerification(ctx, client, root, target.TargetID, frameID, poll, criteria)
					}
					if err != nil {
						return err
					}
					verified = wait.Matched
					result.Verified = &verified
					report["verification"] = wait
				}
				report["ok"], report["action"], report["select"] = verified, "selected", result
				human := fmt.Sprintf("selected\t%s\t%s", target.TargetID, result.Selector)
				if !verified {
					human = fmt.Sprintf("select-unverified\t%s\t%s", target.TargetID, result.Selector)
				}
				return a.render(ctx, human, report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, runSelect)
			}
			return runSelect(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&trial, "trial", false, "run locator resolution and actionability checks without changing the selected option")
	cmd.Flags().BoolVar(&force, "force", false, "skip non-essential select actionability checks and record skipped checks in JSON")
	cmd.Flags().StringVar(&waitText, "wait-text", "", "verify by waiting until visible page text contains this string")
	cmd.Flags().StringVar(&waitSelector, "wait-selector", "", "verify by waiting until this CSS selector matches")
	cmd.Flags().DurationVar(&poll, "poll", 250*time.Millisecond, "poll interval while waiting for verification")
	return cmd
}

func (a *app) newFileCommand() *cobra.Command {
	var targetID, urlContains, titleContains, frameID string
	var locatorOpts locatorActionOptions
	var trial bool
	cmd := &cobra.Command{
		Use:     "file <selector-or-locator> <path>",
		Short:   "Set a file input by CSS selector or strict locator without printing file contents",
		Args:    cobra.ExactArgs(2),
		Example: "  cdp file 'input[type=file]' tmp/upload.txt --target <page-id> --frame <frame-id> --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			if frameID != "" && targetID == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, nil)
			}
			if _, err := os.Stat(args[1]); err != nil {
				return commandError("usage", "usage", fmt.Sprintf("file path is not readable: %v", err), ExitUsage, []string{"cdp file input[type=file] tmp/upload.txt --json"})
			}
			if err := normalizeLocatorActionOptions(&locatorOpts); err != nil {
				return err
			}
			absPath, err := filepath.Abs(args[1])
			if err != nil {
				return commandError("usage", "usage", fmt.Sprintf("resolve file path %s: %v", args[1], err), ExitUsage, []string{"cdp file input[type=file] tmp/upload.txt --json"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, root, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer root.Close(ctx)
			run := func(session *cdp.PageSession, contextID int, boundaries []frameBoundary) error {

				selector, locator, err := resolveActionSelectorInContext(ctx, session, contextID, args[0], locatorOpts, "file")
				if err != nil {
					return err
				}
				actionability, err := evaluateActionabilityInContext(ctx, session, contextID, selector, "file", "")
				if err != nil {
					return err
				}
				if actionability.Error != nil {
					return invalidSelectorError(selector, actionability.Error, "cdp file input[type=file] tmp/upload.txt --trial --json")
				}
				prepareActionability(&actionability, "file", trial, false)
				result := fileResult{
					URL:            actionability.URL,
					Title:          actionability.Title,
					Selector:       selector,
					Count:          actionability.Count,
					Trial:          trial,
					Path:           args[1],
					FileName:       filepath.Base(args[1]),
					ContentOmitted: true,
				}
				report := map[string]any{"target": pageRow(target), "actionability": actionability}
				if locator != nil {
					report["locator"], report["resolved_selector"] = locator, selector
				}
				if frameID != "" {
					report["frame_id"] = frameID
				}
				addInputTargetIndexEvidence(report, targetIndex)
				if !actionability.Actionable {
					action := "blocked"
					if trial {
						action = "trial"
					}
					report["ok"], report["action"], report["file"] = false, action, result
					return commandErrorWithData("actionability_failed", "check_failed", actionabilityFailureMessage("file", selector, actionability), ExitCheckFailed, actionabilityRemediations("file", args[0], selector, locatorOpts), report)
				}
				if err := evaluateJSONValueInContext(ctx, session, contextID, fileInputExpression(selector, filepath.Base(args[1])), "file", &result); err != nil {
					return err
				}
				result.Trial = trial
				result.Path = args[1]
				result.FileName = filepath.Base(args[1])
				result.ContentOmitted = true
				if result.Error != nil {
					return fileCommandResultError(selector, result.Error)
				}
				if !result.Accepted {
					return commandError("invalid_target", "usage", fmt.Sprintf("file %q did not resolve to an input[type=file]", selector), ExitUsage, []string{"cdp locator find 'Upload file' --by label --json", "cdp file input[type=file] tmp/upload.txt --json"})
				}
				report["ok"], report["action"], report["file"] = true, "file_set", result
				if trial {
					report["action"] = "trial"
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%s", target.TargetID, selector), report)
				}
				if contextID != 0 {
					expression := fmt.Sprintf(`(() => {
					  const input = document.querySelector(%s);
					  return input?.localName === "input" && input.type === "file" ? input : null;
					})()`, jsStringLiteral(selector))
					objectID, err := frameActionObject(ctx, session, contextID, expression)
					if err != nil {
						return frameInspectionError(target.TargetID, frameID, "file_node", err)
					}
					defer execSessionJSON(ctx, session, "Runtime.releaseObject", map[string]any{"objectId": objectID}, nil)
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
					if err := assignFileInput(ctx, session, selector, absPath, "objectId", objectID); err != nil {
						return err
					}
				} else if err := setFileInputFiles(ctx, session, selector, absPath); err != nil {
					return err
				}
				result.FileSet = true
				report["file"] = result
				return a.render(ctx, fmt.Sprintf("file\t%s\t%s", selector, filepath.Base(args[1])), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, root, targetID, frameID, run)
			}
			return run(root, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID within the exact page --target")
	addInputTargetIndexFlag(cmd)
	addLocatorActionFlags(cmd, &locatorOpts)
	cmd.Flags().BoolVar(&trial, "trial", false, "resolve and validate the file input without assigning the local file")
	cmd.AddCommand(a.newFileChooserCommand())
	return cmd
}

func (a *app) newFileChooserCommand() *cobra.Command {
	var targetID, frameID string
	var trial bool
	cmd := &cobra.Command{
		Use:   "chooser <backend-node-id> <path> [path...]",
		Short: "Set one or more files on a detached DevTools file chooser",
		Long:  "Validate a Page.fileChooserOpened backend node, then assign one or more local files through DOM.setFileInputFiles. Select the emitting page with --target or the 1-based page-only --target-index because backend node IDs are target-scoped. For a frame-scoped chooser, supply the exact page --target and matching --frame. File contents are never printed.",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, "", "")
			if err != nil {
				return err
			}
			if strings.TrimSpace(targetID) == "" && targetIndex == 0 {
				return commandError("target_required", "usage", "file chooser requires --target or --target-index because backend node IDs are target-scoped", ExitUsage, []string{"cdp click 'Upload file' --wait-file-chooser --json", "cdp file chooser <backend-node-id> tmp/upload.txt --target <target-id> --trial --json", "cdp file chooser <backend-node-id> tmp/upload.txt --target-index 2 --trial --json"})
			}
			frameID = strings.TrimSpace(frameID)
			if frameID != "" && strings.TrimSpace(targetID) == "" {
				return commandError("usage", "usage", "--frame requires an exact page --target", ExitUsage, []string{"cdp file chooser --help"})
			}

			backendNodeID, err := strconv.Atoi(args[0])
			if err != nil || backendNodeID <= 0 {
				return commandError("invalid_backend_node", "usage", fmt.Sprintf("backend node ID must be a positive integer: %q", args[0]), ExitUsage, []string{"cdp click 'Upload file' --wait-file-chooser --json"})
			}
			absPaths, fileNames, err := normalizeChooserFilePaths(args[1:])
			if err != nil {
				return err
			}

			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, "", "", targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)

			use := func(renderer *cdp.PageSession, world int, boundaries []frameBoundary) error {
				result, err := describeFileChooserNode(ctx, renderer, backendNodeID, args[1:], fileNames, trial)
				if err != nil {
					return err
				}
				report := map[string]any{
					"ok":           true,
					"action":       "files_set",
					"target":       pageRow(target),
					"file_chooser": result,
				}
				addInputTargetIndexEvidence(report, targetIndex)
				node := map[string]any{"backendNodeId": backendNodeID}
				if frameID != "" {
					objectID, err := resolveFrameChooserInput(ctx, renderer, world, frameID, backendNodeID)
					if err != nil {
						return err
					}
					if err := verifyFrameBoundaries(ctx, target.TargetID, frameID, boundaries); err != nil {
						return err
					}
					node = map[string]any{"objectId": objectID}
					report["frame_id"] = frameID
				}
				if trial {
					report["action"] = "trial"
					return a.render(ctx, fmt.Sprintf("trial\t%s\t%d\t%d", target.TargetID, backendNodeID, len(fileNames)), report)
				}
				node["files"] = absPaths
				if err := execSessionJSON(ctx, renderer, "DOM.setFileInputFiles", node, nil); err != nil {
					return commandError("file_set_failed", "connection", fmt.Sprintf("set files on chooser backend node %d: %v", backendNodeID, err), ExitConnection, []string{"cdp protocol describe DOM.setFileInputFiles --json", "cdp file chooser " + strconv.Itoa(backendNodeID) + " <path> --target " + shellQuote(target.TargetID) + " --trial --json"})
				}
				result.FilesSet = true
				report["file_chooser"] = result
				return a.render(ctx, fmt.Sprintf("files\t%s\t%d\t%d", target.TargetID, backendNodeID, len(fileNames)), report)
			}
			if frameID != "" {
				return withExactFrame(ctx, client, session, strings.TrimSpace(targetID), frameID, use)
			}
			return use(session, 0, nil)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "explicit page target id or unique prefix that emitted Page.fileChooserOpened")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact descendant frame ID for a frame-scoped chooser")
	cmd.Example = "cdp file chooser 42 tmp/upload.txt --target PAGE_ID --frame FRAME_ID --json"
	addInputTargetIndexFlag(cmd)
	cmd.Flags().BoolVar(&trial, "trial", false, "validate the backend node and local files without assigning them")
	return cmd
}

func resolveFrameChooserInput(ctx context.Context, renderer *cdp.PageSession, world int, frameID string, backendNodeID int) (string, error) {
	var resolved struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	if err := execSessionJSON(ctx, renderer, "DOM.resolveNode", map[string]any{
		"backendNodeId": backendNodeID, "executionContextId": world,
	}, &resolved); err != nil {
		return "", frameInspectionError(renderer.TargetID, frameID, "chooser_node", err)
	}
	var verified struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	if err := execSessionJSON(ctx, renderer, "Runtime.callFunctionOn", map[string]any{
		"objectId": resolved.Object.ID, "functionDeclaration": "function(){return this.isConnected && this.ownerDocument === document && this.localName === 'input' && this.type === 'file'}",
		"returnByValue": true,
	}, &verified); err != nil {
		return "", frameInspectionError(renderer.TargetID, frameID, "chooser_node", err)
	}
	if !verified.Result.Value {
		return "", commandError("invalid_target", "usage", fmt.Sprintf("backend node %d is outside the selected frame or is no longer a file input", backendNodeID), ExitUsage, []string{"cdp file chooser --help"})
	}
	return resolved.Object.ID, nil
}

func normalizeChooserFilePaths(paths []string) ([]string, []string, error) {
	absPaths := make([]string, 0, len(paths))
	fileNames := make([]string, 0, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, nil, commandError("usage", "usage", fmt.Sprintf("file path is not readable: %v", err), ExitUsage, []string{"cdp file chooser <backend-node-id> tmp/upload.txt --target <target-id> --trial --json"})
		}
		if !info.Mode().IsRegular() {
			return nil, nil, commandError("usage", "usage", fmt.Sprintf("file path is not a regular file: %s", path), ExitUsage, []string{"cdp file chooser <backend-node-id> tmp/upload.txt --target <target-id> --trial --json"})
		}
		handle, err := os.Open(path)
		if err != nil {
			return nil, nil, commandError("usage", "usage", fmt.Sprintf("file path is not readable: %v", err), ExitUsage, []string{"cdp file chooser <backend-node-id> tmp/upload.txt --target <target-id> --trial --json"})
		}
		if err := handle.Close(); err != nil {
			return nil, nil, commandError("usage", "usage", fmt.Sprintf("close file after readability check: %v", err), ExitUsage, nil)
		}
		absPath, err := filepath.Abs(path)
		if err != nil {
			return nil, nil, commandError("usage", "usage", fmt.Sprintf("resolve file path %s: %v", path, err), ExitUsage, []string{"cdp file chooser <backend-node-id> tmp/upload.txt --target <target-id> --trial --json"})
		}
		absPaths = append(absPaths, absPath)
		fileNames = append(fileNames, filepath.Base(path))
	}
	return absPaths, fileNames, nil
}

func describeFileChooserNode(ctx context.Context, session *cdp.PageSession, backendNodeID int, paths, fileNames []string, trial bool) (fileChooserResult, error) {
	var description struct {
		Node struct {
			NodeID        int      `json:"nodeId"`
			BackendNodeID int      `json:"backendNodeId"`
			NodeType      int      `json:"nodeType"`
			NodeName      string   `json:"nodeName"`
			LocalName     string   `json:"localName"`
			Attributes    []string `json:"attributes"`
		} `json:"node"`
	}
	if err := execSessionJSON(ctx, session, "DOM.describeNode", map[string]any{
		"backendNodeId": backendNodeID,
		"depth":         0,
	}, &description); err != nil {
		return fileChooserResult{}, commandError("invalid_backend_node", "usage", fmt.Sprintf("describe chooser backend node %d: %v", backendNodeID, err), ExitUsage, []string{"cdp click 'Upload file' --wait-file-chooser --json", "cdp protocol describe DOM.describeNode --json"})
	}
	node := description.Node
	attributes := make(map[string]string, len(node.Attributes)/2)
	for index := 0; index+1 < len(node.Attributes); index += 2 {
		attributes[strings.ToLower(node.Attributes[index])] = node.Attributes[index+1]
	}
	tag := strings.ToLower(strings.TrimSpace(node.LocalName))
	if tag == "" {
		tag = strings.ToLower(strings.TrimSpace(node.NodeName))
	}
	inputType := strings.ToLower(strings.TrimSpace(attributes["type"]))
	multiple := false
	if _, present := attributes["multiple"]; present {
		multiple = true
	}
	result := fileChooserResult{
		BackendNodeID:  backendNodeID,
		NodeID:         node.NodeID,
		Tag:            tag,
		Type:           inputType,
		Multiple:       multiple,
		Accept:         attributes["accept"],
		Trial:          trial,
		FilesSet:       false,
		FileCount:      len(paths),
		Paths:          append([]string(nil), paths...),
		FileNames:      append([]string(nil), fileNames...),
		ContentOmitted: true,
	}
	if node.BackendNodeID != backendNodeID {
		return result, commandErrorWithData("invalid_backend_node", "usage", fmt.Sprintf("DOM.describeNode returned backend node %d for requested node %d", node.BackendNodeID, backendNodeID), ExitUsage, []string{"cdp click 'Upload file' --wait-file-chooser --json"}, map[string]any{"file_chooser": result})
	}
	if node.NodeType != 1 || tag != "input" || inputType != "file" {
		return result, commandErrorWithData("invalid_target", "usage", fmt.Sprintf("backend node %d is %s[type=%s], not input[type=file]", backendNodeID, tag, inputType), ExitUsage, []string{"cdp click 'Upload file' --wait-file-chooser --json"}, map[string]any{"file_chooser": result})
	}
	if len(paths) > 1 && !multiple {
		return result, commandErrorWithData("file_multiplicity", "usage", fmt.Sprintf("backend node %d is a single-file input but %d files were requested", backendNodeID, len(paths)), ExitUsage, []string{"cdp file chooser " + strconv.Itoa(backendNodeID) + " <one-path> --target <target-id> --trial --json"}, map[string]any{"file_chooser": result})
	}
	return result, nil
}

func fileCommandResultError(selector string, err *evalError) error {
	if err == nil {
		return nil
	}
	switch err.Name {
	case "InvalidTargetError":
		return commandError("invalid_target", "usage", fmt.Sprintf("file %q: %s", selector, err.Message), ExitUsage, []string{"cdp form values --json", "cdp locator find 'Upload file' --by label --json"})
	default:
		return commandError("invalid_selector", "usage", fmt.Sprintf("file %q: %s", selector, err.Message), ExitUsage, []string{"cdp file input[type=file] tmp/upload.txt --json"})
	}
}

func setFileInputFiles(ctx context.Context, session *cdp.PageSession, selector, path string) error {
	var doc struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := execSessionJSON(ctx, session, "DOM.getDocument", map[string]any{"depth": 0, "pierce": true}, &doc); err != nil {
		return commandError("connection_failed", "connection", fmt.Sprintf("inspect DOM for file input: %v", err), ExitConnection, []string{"cdp protocol describe DOM.getDocument --json"})
	}
	if doc.Root.NodeID == 0 {
		return commandError("dom_unavailable", "connection", "DOM.getDocument did not return a root node", ExitConnection, []string{"cdp daemon health --json"})
	}
	var query struct {
		NodeID int `json:"nodeId"`
	}
	if err := execSessionJSON(ctx, session, "DOM.querySelector", map[string]any{"nodeId": doc.Root.NodeID, "selector": selector}, &query); err != nil {
		return commandError("invalid_selector", "usage", fmt.Sprintf("query file input %q: %v", selector, err), ExitUsage, []string{"cdp dom query " + shellQuote(selector) + " --json"})
	}
	if query.NodeID == 0 {
		return commandError("invalid_selector", "usage", fmt.Sprintf("selector %q matched no DOM node for file assignment", selector), ExitUsage, []string{"cdp dom query " + shellQuote(selector) + " --json"})
	}
	return assignFileInput(ctx, session, selector, path, "nodeId", query.NodeID)
}

func assignFileInput(ctx context.Context, session *cdp.PageSession, selector, path, nodeKey string, node any) error {
	if err := execSessionJSON(ctx, session, "DOM.setFileInputFiles", map[string]any{nodeKey: node, "files": []string{path}}, nil); err != nil {
		return commandError("file_set_failed", "connection", fmt.Sprintf("set file input %q: %v", selector, err), ExitConnection, []string{"cdp protocol describe DOM.setFileInputFiles --json"})
	}
	return nil
}

func (a *app) newDialogCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "dialog", Short: "Observe and handle JavaScript dialogs"}
	cmd.AddCommand(a.newDialogHandleCommand("accept", true))
	cmd.AddCommand(a.newDialogHandleCommand("dismiss", false))
	return cmd
}

func (a *app) newDialogHandleCommand(name string, accept bool) *cobra.Command {
	var targetID, urlContains, titleContains, promptText string
	var waitForDialog bool
	var dialogType, message, messageContains, redact string
	cmd := &cobra.Command{
		Use:   name,
		Short: name + " a JavaScript dialog, optionally waiting in this session",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			waitMode := waitForDialog || cmd.Flags().Changed("type") || cmd.Flags().Changed("message") || cmd.Flags().Changed("message-contains") || cmd.Flags().Changed("redact")
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			if waitMode {
				opts := dialogWaitOptions{
					Criteria: dialogWaitCriteria{
						Type:            dialogType,
						Message:         message,
						MessageContains: messageContains,
					},
					Action:     name,
					PromptText: promptText,
					Redact:     redact,
				}
				if err := normalizeDialogWaitOptions(&opts); err != nil {
					return err
				}
				redactor, err := networkWaitRedactor(opts.Redact)
				if err != nil {
					return err
				}
				client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
				if err != nil {
					return err
				}
				defer closeWaitSession(session)

				start := time.Now()
				observation, err := waitForDialogEvent(ctx, client, session.SessionID, opts.Criteria)
				elapsed := time.Since(start)
				report := dialogWaitReport(observation, opts, elapsed, a.effectiveNetworkWaitTimeout(), redactor)
				report["target"] = pageRow(target)
				addInputTargetIndexEvidence(report, targetIndex)
				if err != nil {
					return dialogWaitError(ctx, session.TargetID, opts, report, err)
				}
				if err := handleDialogWaitAction(ctx, client, session.SessionID, session.TargetID, opts, report); err != nil {
					return err
				}
				return a.render(ctx, fmt.Sprintf("handled dialog\t%s", observation.Event.Type), report)
			}

			session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			params := map[string]any{"accept": accept}
			if promptText != "" {
				params["promptText"] = promptText
			}
			if err := execSessionJSON(ctx, session, "Page.handleJavaScriptDialog", params, nil); err != nil {
				return commandError("connection_failed", "connection", fmt.Sprintf("handle dialog: %v", err), ExitConnection, []string{"cdp events tap --enable page --match Page.javascriptDialogOpening --json"})
			}
			report := map[string]any{"ok": true, "target": pageRow(target), "dialog": map[string]any{"action": name, "accepted": accept, "prompt_text_supplied": promptText != ""}}
			addInputTargetIndexEvidence(report, targetIndex)
			return a.render(ctx, "dialog "+name, report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().StringVar(&promptText, "prompt-text", "", "prompt text to send when accepting a prompt dialog")
	cmd.Flags().BoolVar(&waitForDialog, "wait", false, "wait for a matching dialog and handle it on this same attached session")
	cmd.Flags().StringVar(&dialogType, "type", "", "dialog type to match in wait mode: alert, confirm, prompt, or beforeunload; implies --wait")
	cmd.Flags().StringVar(&message, "message", "", "exact dialog message to match in wait mode; implies --wait")
	cmd.Flags().StringVar(&messageContains, "message-contains", "", "substring that the dialog message must contain in wait mode; implies --wait")
	cmd.Flags().StringVar(&redact, "redact", "safe", "redaction preset for returned dialog URL in wait mode: safe or none; implies --wait")
	addInputTargetIndexFlag(cmd)
	return cmd
}

func (a *app) newEmulateCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "emulate", Short: "Apply or clear target emulation settings"}
	cmd.AddCommand(a.newEmulateViewportCommand())
	cmd.AddCommand(a.newEmulateClearCommand())
	cmd.AddCommand(a.newEmulateMediaCommand())
	cmd.AddCommand(a.newEmulateColorSchemeCommand())
	cmd.AddCommand(a.newEmulateUserAgentCommand())
	cmd.AddCommand(a.newEmulateGeolocationCommand())
	cmd.AddCommand(a.newEmulateTimezoneCommand())
	cmd.AddCommand(a.newEmulateLocaleCommand())
	cmd.AddCommand(a.newEmulateCPUCommand())
	cmd.AddCommand(a.newEmulateNetworkCommand())
	return cmd
}

func (a *app) newEmulateViewportCommand() *cobra.Command {
	var targetID, urlContains, titleContains, preset string
	var width, height int
	var dpr float64
	var mobile bool
	cmd := &cobra.Command{
		Use:   "viewport",
		Short: "Apply device metrics emulation to a page target",
		RunE: func(cmd *cobra.Command, args []string) error {
			targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
			if err != nil {
				return err
			}
			normalizedPreset := strings.ToLower(strings.TrimSpace(preset))
			if preset != "" {
				selected, ok := knownViewportPreset(preset)
				if !ok {
					return commandError("usage", "usage", "unknown viewport preset", ExitUsage, []string{"cdp emulate viewport --preset mobile --json"})
				}
				width, height, dpr, mobile = selected.Width, selected.Height, selected.DeviceScaleFactor, selected.Mobile
				normalizedPreset = selected.Name
			}
			if width <= 0 || height <= 0 || dpr <= 0 {
				return commandError("usage", "usage", "--width, --height, and --dpr must be positive", ExitUsage, []string{"cdp emulate viewport --preset mobile --json"})
			}
			ctx, cancel := a.browserCommandContext(cmd)
			defer cancel()
			session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
			if err != nil {
				return err
			}
			defer session.Close(ctx)
			params := map[string]any{"width": width, "height": height, "deviceScaleFactor": dpr, "mobile": mobile}
			if err := execSessionJSON(ctx, session, "Emulation.setDeviceMetricsOverride", params, nil); err != nil {
				return commandError("connection_failed", "connection", fmt.Sprintf("emulate viewport: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setDeviceMetricsOverride --json"})
			}
			observed, err := observeViewport(ctx, session)
			if err != nil {
				return err
			}
			report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"viewport": params, "observed": observed, "preset": normalizedPreset, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
			addInputTargetIndexEvidence(report, targetIndex)
			return a.render(ctx, fmt.Sprintf("viewport\t%dx%d", width, height), report)
		},
	}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&preset, "preset", "", "viewport preset: desktop, laptop, tablet, mobile, iphone-12")
	cmd.Flags().IntVar(&width, "width", 390, "viewport width in CSS pixels")
	cmd.Flags().IntVar(&height, "height", 844, "viewport height in CSS pixels")
	cmd.Flags().Float64Var(&dpr, "dpr", 1, "device scale factor")
	cmd.Flags().BoolVar(&mobile, "mobile", false, "enable mobile viewport mode")
	return cmd
}

func (a *app) newEmulateClearCommand() *cobra.Command {
	var targetID, urlContains, titleContains string
	cmd := &cobra.Command{Use: "clear", Short: "Clear viewport, media, user-agent, geolocation, timezone, locale, CPU, and network emulation", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		cleared := []string{}
		if err := execSessionJSON(ctx, session, "Emulation.clearDeviceMetricsOverride", map[string]any{}, nil); err == nil {
			cleared = append(cleared, "viewport")
		}
		if err := execSessionJSON(ctx, session, "Emulation.clearGeolocationOverride", map[string]any{}, nil); err == nil {
			cleared = append(cleared, "geolocation")
		}
		if err := execSessionJSON(ctx, session, "Emulation.setEmulatedMedia", map[string]any{}, nil); err == nil {
			cleared = append(cleared, "media")
		}
		if err := execSessionJSON(ctx, session, "Emulation.setUserAgentOverride", map[string]any{"userAgent": ""}, nil); err == nil {
			cleared = append(cleared, "user-agent")
		}
		if err := execSessionJSON(ctx, session, "Emulation.setTimezoneOverride", map[string]any{"timezoneId": ""}, nil); err == nil {
			cleared = append(cleared, "timezone")
		}
		if err := execSessionJSON(ctx, session, "Emulation.setLocaleOverride", map[string]any{"locale": ""}, nil); err == nil {
			cleared = append(cleared, "locale")
		}
		if err := execSessionJSON(ctx, session, "Emulation.setCPUThrottlingRate", map[string]any{"rate": 1}, nil); err == nil {
			cleared = append(cleared, "cpu")
		}
		if err := execSessionJSON(ctx, session, "Network.emulateNetworkConditions", networkEmulationResetParams(), nil); err == nil {
			cleared = append(cleared, "network")
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"cleared": true, "cleared_overrides": cleared}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "emulation cleared", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	return cmd
}

func (a *app) newEmulateMediaCommand() *cobra.Command {
	var targetID, urlContains, titleContains, colorScheme string
	cmd := &cobra.Command{Use: "media", Short: "Apply media feature emulation", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		features := []map[string]string{}
		if colorScheme != "" {
			features = append(features, map[string]string{"name": "prefers-color-scheme", "value": colorScheme})
		}
		if err := execSessionJSON(ctx, session, "Emulation.setEmulatedMedia", map[string]any{"features": features}, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate media: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setEmulatedMedia --json"})
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"media_features": features}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "media emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&colorScheme, "prefers-color-scheme", "", "emulate prefers-color-scheme: light or dark")
	return cmd
}

func (a *app) newEmulateColorSchemeCommand() *cobra.Command {
	var targetID, urlContains, titleContains, scheme string
	cmd := &cobra.Command{Use: "color-scheme", Short: "Apply prefers-color-scheme emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		scheme = strings.ToLower(strings.TrimSpace(scheme))
		if scheme != "dark" && scheme != "light" {
			return commandError("usage", "usage", "--scheme must be dark or light", ExitUsage, []string{"cdp emulate color-scheme --scheme dark --json", "cdp emulate color-scheme --scheme light --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		features := []map[string]string{{"name": "prefers-color-scheme", "value": scheme}}
		if err := execSessionJSON(ctx, session, "Emulation.setEmulatedMedia", map[string]any{"features": features}, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate color-scheme: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setEmulatedMedia --json"})
		}
		colorScheme := map[string]any{"scheme": scheme, "media_features": features}
		if result, err := session.Evaluate(ctx, `matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"`, false); err == nil && result.Exception == nil {
			var observed string
			if err := json.Unmarshal(result.Object.Value, &observed); err == nil && strings.TrimSpace(observed) != "" {
				colorScheme["observed_scheme"] = observed
				colorScheme["verified"] = observed == scheme
			}
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"color_scheme": colorScheme, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "color-scheme emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&scheme, "scheme", "", "prefers-color-scheme value to emulate: dark or light")
	return cmd
}

func (a *app) newEmulateUserAgentCommand() *cobra.Command {
	var targetID, urlContains, titleContains, userAgent, platform string
	cmd := &cobra.Command{Use: "user-agent", Short: "Apply user-agent emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		if userAgent == "" {
			return commandError("usage", "usage", "--user-agent is required", ExitUsage, []string{"cdp emulate user-agent --user-agent 'Mozilla/5.0 ...' --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		params := map[string]any{"userAgent": userAgent}
		if platform != "" {
			params["platform"] = platform
		}
		if err := execSessionJSON(ctx, session, "Emulation.setUserAgentOverride", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate user-agent: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setUserAgentOverride --json"})
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"user_agent": userAgent, "platform": platform, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "user-agent emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&userAgent, "user-agent", "", "user-agent string to apply")
	cmd.Flags().StringVar(&platform, "platform", "", "optional navigator platform override")
	return cmd
}

func (a *app) newEmulateGeolocationCommand() *cobra.Command {
	var targetID, urlContains, titleContains string
	var latitude, longitude, accuracy float64
	cmd := &cobra.Command{Use: "geolocation", Short: "Apply geolocation emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		if latitude < -90 || latitude > 90 {
			return commandError("usage", "usage", "--latitude must be between -90 and 90", ExitUsage, []string{"cdp emulate geolocation --latitude 55.6761 --longitude 12.5683 --json"})
		}
		if longitude < -180 || longitude > 180 {
			return commandError("usage", "usage", "--longitude must be between -180 and 180", ExitUsage, []string{"cdp emulate geolocation --latitude 55.6761 --longitude 12.5683 --json"})
		}
		if accuracy < 0 {
			return commandError("usage", "usage", "--accuracy must be non-negative", ExitUsage, []string{"cdp emulate geolocation --latitude 55.6761 --longitude 12.5683 --accuracy 100 --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		params := map[string]any{"latitude": latitude, "longitude": longitude, "accuracy": accuracy}
		if err := execSessionJSON(ctx, session, "Emulation.setGeolocationOverride", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate geolocation: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setGeolocationOverride --json"})
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"geolocation": params, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "geolocation emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().Float64Var(&latitude, "latitude", 0, "latitude to emulate")
	cmd.Flags().Float64Var(&longitude, "longitude", 0, "longitude to emulate")
	cmd.Flags().Float64Var(&accuracy, "accuracy", 100, "geolocation accuracy in meters")
	return cmd
}

func (a *app) newEmulateTimezoneCommand() *cobra.Command {
	var targetID, urlContains, titleContains, timezoneID string
	cmd := &cobra.Command{Use: "timezone", Short: "Apply timezone emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		timezoneID = strings.TrimSpace(timezoneID)
		if timezoneID == "" {
			return commandError("usage", "usage", "--timezone-id is required", ExitUsage, []string{"cdp emulate timezone --timezone-id UTC --json", "cdp emulate timezone --timezone-id America/New_York --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		params := map[string]any{"timezoneId": timezoneID}
		if err := execSessionJSON(ctx, session, "Emulation.setTimezoneOverride", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate timezone: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setTimezoneOverride --json"})
		}
		timezone := map[string]any{"timezone_id": timezoneID}
		if result, err := session.Evaluate(ctx, "Intl.DateTimeFormat().resolvedOptions().timeZone", false); err == nil && result.Exception == nil {
			var observed string
			if err := json.Unmarshal(result.Object.Value, &observed); err == nil && strings.TrimSpace(observed) != "" {
				timezone["observed_timezone"] = observed
				timezone["verified"] = observed == timezoneID
			}
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"timezone": timezone, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "timezone emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&timezoneID, "timezone-id", "", "IANA timezone id to emulate, for example UTC or America/New_York")
	return cmd
}

func (a *app) newEmulateLocaleCommand() *cobra.Command {
	var targetID, urlContains, titleContains, locale string
	cmd := &cobra.Command{Use: "locale", Short: "Apply locale emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		locale = strings.TrimSpace(locale)
		if locale == "" {
			return commandError("usage", "usage", "--locale is required", ExitUsage, []string{"cdp emulate locale --locale de-DE --json", "cdp emulate locale --locale en-US --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		params := map[string]any{"locale": locale}
		if err := execSessionJSON(ctx, session, "Emulation.setLocaleOverride", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate locale: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setLocaleOverride --json"})
		}
		localeInfo := map[string]any{"locale": locale}
		if result, err := session.Evaluate(ctx, "Intl.DateTimeFormat().resolvedOptions().locale", false); err == nil && result.Exception == nil {
			var observed string
			if err := json.Unmarshal(result.Object.Value, &observed); err == nil && strings.TrimSpace(observed) != "" {
				localeInfo["observed_locale"] = observed
				localeInfo["verified"] = strings.EqualFold(observed, locale)
			}
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"locale": localeInfo, "cleanup_command": fmt.Sprintf("cdp emulate clear --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, "locale emulation", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&locale, "locale", "", "BCP 47 locale to emulate, for example de-DE or en-US")
	return cmd
}

func (a *app) newEmulateCPUCommand() *cobra.Command {
	var targetID, urlContains, titleContains string
	var rate float64
	cmd := &cobra.Command{Use: "cpu", Short: "Apply CPU throttling emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		if rate < 1 {
			return commandError("usage", "usage", "--rate must be >= 1; 1 disables CPU throttling", ExitUsage, []string{"cdp emulate cpu --rate 4 --json", "cdp emulate cpu --rate 1 --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		params := map[string]any{"rate": rate}
		if err := execSessionJSON(ctx, session, "Emulation.setCPUThrottlingRate", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate cpu: %v", err), ExitConnection, []string{"cdp protocol describe Emulation.setCPUThrottlingRate --json"})
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"cpu": params, "cleanup_command": fmt.Sprintf("cdp emulate cpu --rate 1 --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, fmt.Sprintf("cpu throttling	%.2fx", rate), report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().Float64Var(&rate, "rate", 4, "CPU slowdown multiplier; use 1 to disable throttling")
	return cmd
}

func (a *app) newEmulateNetworkCommand() *cobra.Command {
	var targetID, urlContains, titleContains, preset string
	var latency int
	var downloadKbps, uploadKbps float64
	var offline bool
	cmd := &cobra.Command{Use: "network", Short: "Apply network throttling emulation to a page target", RunE: func(cmd *cobra.Command, args []string) error {
		targetIndex, err := inputTargetIndex(cmd, targetID, urlContains, titleContains)
		if err != nil {
			return err
		}
		params, label, err := networkEmulationParams(preset, offline, latency, downloadKbps, uploadKbps)
		if err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		if err := execSessionJSON(ctx, session, "Network.emulateNetworkConditions", params, nil); err != nil {
			return commandError("connection_failed", "connection", fmt.Sprintf("emulate network: %v", err), ExitConnection, []string{"cdp protocol describe Network.emulateNetworkConditions --json"})
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "emulation": map[string]any{"network": params, "preset": label, "cleanup_command": fmt.Sprintf("cdp emulate network --preset none --target %s --json", target.TargetID)}}
		addInputTargetIndexEvidence(report, targetIndex)
		return a.render(ctx, fmt.Sprintf("network throttling\t%s", label), report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	addInputTargetIndexFlag(cmd)
	cmd.Flags().StringVar(&preset, "preset", "", "network preset: none, offline, slow-3g, fast-3g, wifi")
	cmd.Flags().BoolVar(&offline, "offline", false, "emulate offline network state")
	cmd.Flags().IntVar(&latency, "latency", 0, "round-trip latency in milliseconds")
	cmd.Flags().Float64Var(&downloadKbps, "download-kbps", 0, "download throughput in kilobits per second; 0 disables throttling")
	cmd.Flags().Float64Var(&uploadKbps, "upload-kbps", 0, "upload throughput in kilobits per second; 0 disables throttling")
	return cmd
}

type networkPreset struct {
	Latency      int
	DownloadKbps float64
	UploadKbps   float64
	Offline      bool
}

func networkEmulationParams(preset string, offline bool, latency int, downloadKbps, uploadKbps float64) (map[string]any, string, error) {
	if latency < 0 || downloadKbps < 0 || uploadKbps < 0 {
		return nil, "", commandError("usage", "usage", "--latency, --download-kbps, and --upload-kbps must be non-negative", ExitUsage, []string{"cdp emulate network --preset slow-3g --json", "cdp emulate network --latency 100 --download-kbps 750 --upload-kbps 250 --json"})
	}
	label := strings.TrimSpace(strings.ToLower(preset))
	if label == "" {
		label = "custom"
	}
	presets := map[string]networkPreset{
		"none":    {},
		"offline": {Offline: true},
		"slow-3g": {Latency: 400, DownloadKbps: 400, UploadKbps: 400},
		"fast-3g": {Latency: 150, DownloadKbps: 1600, UploadKbps: 750},
		"wifi":    {Latency: 20, DownloadKbps: 30000, UploadKbps: 15000},
	}
	if presetValues, ok := presets[label]; ok {
		latency = presetValues.Latency
		downloadKbps = presetValues.DownloadKbps
		uploadKbps = presetValues.UploadKbps
		offline = presetValues.Offline
	} else if strings.TrimSpace(preset) != "" {
		return nil, "", commandError("usage", "usage", "unknown network preset", ExitUsage, []string{"cdp emulate network --preset slow-3g --json", "cdp emulate network --preset none --json"})
	}
	return map[string]any{
		"offline":            offline,
		"latency":            latency,
		"downloadThroughput": kbpsToBytesPerSecond(downloadKbps),
		"uploadThroughput":   kbpsToBytesPerSecond(uploadKbps),
	}, label, nil
}

func networkEmulationResetParams() map[string]any {
	return map[string]any{
		"offline":            false,
		"latency":            0,
		"downloadThroughput": 0.0,
		"uploadThroughput":   0.0,
	}
}

func kbpsToBytesPerSecond(kbps float64) float64 {
	return kbps * 1000 / 8
}

func (a *app) newA11yCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "a11y", Short: "Inspect accessibility tree information"}
	cmd.AddCommand(a.newA11yTreeCommand())
	cmd.AddCommand(a.newA11yFindCommand())
	cmd.AddCommand(a.newA11yNodeCommand())
	cmd.AddCommand(a.newA11ySnapshotCommand())
	return cmd
}

func (a *app) newA11yTreeCommand() *cobra.Command {
	var targetID, urlContains, titleContains string
	var targetIndex int
	var depth, limit int
	var ignored bool
	cmd := &cobra.Command{Use: "tree", Short: "Return a bounded accessibility tree", RunE: func(cmd *cobra.Command, args []string) error {
		if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		nodes, truncated, err := collectA11yNodes(ctx, session, depth, limit, ignored)
		if err != nil {
			return err
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "nodes": nodes, "truncated": truncated}
		if targetIndex > 0 {
			report["target_index"] = targetIndex
		}
		return a.render(ctx, fmt.Sprintf("a11y\t%d nodes", len(nodes)), report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().IntVar(&depth, "depth", 4, "maximum tree depth to return")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum nodes to return")
	cmd.Flags().BoolVar(&ignored, "include-ignored", false, "include ignored accessibility nodes")
	return cmd
}

func (a *app) newA11yFindCommand() *cobra.Command {
	var targetID, urlContains, titleContains, role, name string
	var targetIndex int
	var limit int
	cmd := &cobra.Command{Use: "find", Short: "Find accessibility nodes by role and accessible name", RunE: func(cmd *cobra.Command, args []string) error {
		if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		nodes, truncated, err := collectA11yNodes(ctx, session, 0, limit, false)
		if err != nil {
			return err
		}
		nodes = filterA11yNodes(nodes, role, name)
		report := map[string]any{"ok": true, "target": pageRow(target), "nodes": nodes, "truncated": truncated}
		if targetIndex > 0 {
			report["target_index"] = targetIndex
		}
		return a.render(ctx, fmt.Sprintf("a11y-find\t%d nodes", len(nodes)), report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().StringVar(&role, "role", "", "accessibility role to match")
	cmd.Flags().StringVar(&name, "name", "", "accessible name substring to match")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum nodes to inspect")
	return cmd
}

func (a *app) newA11yNodeCommand() *cobra.Command {
	var targetID, urlContains, titleContains string
	var targetIndex int
	cmd := &cobra.Command{Use: "node <selector>", Short: "Inspect accessibility information for a CSS selector", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
			return err
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		session, target, err := a.attachPageSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		var result map[string]any
		if err := evaluateJSONValue(ctx, session, a11yNodeExpression(args[0]), "a11y node", &result); err != nil {
			return err
		}
		report := map[string]any{"ok": true, "target": pageRow(target), "node": result}
		if targetIndex > 0 {
			report["target_index"] = targetIndex
		}
		return a.render(ctx, "a11y node", report)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	return cmd
}

func (a *app) newA11ySnapshotCommand() *cobra.Command {
	var targetID, urlContains, titleContains, selector, frameID string
	var targetIndex int
	var depth, limit int
	var includeIgnored, refs bool
	cmd := &cobra.Command{Use: "snapshot", Short: "Generate a bounded ARIA snapshot from the accessibility tree", Example: "  cdp a11y snapshot --target <target-id> --refs --json\n  cdp a11y snapshot --target <target-id> --frame <frame-id> --refs --json", RunE: func(cmd *cobra.Command, args []string) error {
		if err := validatePageTargetIndexSelector(cmd, targetID, urlContains, titleContains, targetIndex); err != nil {
			return err
		}
		if frameID != "" && (targetID == "" || targetIndex > 0 || urlContains != "" || titleContains != "") {
			return commandError("usage", "usage", "--frame requires an exact parent --target ID", ExitUsage, []string{"cdp frames --target <target-id> --json"})
		}
		if depth < 0 {
			return commandError("usage", "usage", "--depth must be non-negative", ExitUsage, []string{"cdp a11y snapshot --depth 4 --json"})
		}
		if limit < 0 {
			return commandError("usage", "usage", "--limit must be non-negative", ExitUsage, []string{"cdp a11y snapshot --limit 100 --json"})
		}
		ctx, cancel := a.browserCommandContext(cmd)
		defer cancel()
		client, session, target, err := a.attachPageEventSessionWithIndex(ctx, targetID, urlContains, titleContains, targetIndex)
		if err != nil {
			return err
		}
		defer session.Close(ctx)
		collect := func(session *cdp.PageSession, contextID int, _ []frameBoundary) error {
			var references map[int]int
			var loaderID string
			if refs {
				references = make(map[int]int)
				loaderID, err = snapshotLoaderID(ctx, session, frameID)
				if err != nil {
					return err
				}
			}
			snapshot, err := collectA11ySnapshot(ctx, session, selector, frameID, contextID, depth, limit, includeIgnored, references)
			if err != nil {
				return err
			}
			snapshot.URL = target.URL
			snapshot.Title = target.Title
			report := map[string]any{
				"ok":        true,
				"target":    pageRow(target),
				"snapshot":  snapshot,
				"lines":     snapshot.Lines,
				"text":      snapshot.Text,
				"truncated": snapshot.Truncated,
			}
			if refs {
				currentLoaderID, err := snapshotLoaderID(ctx, session, frameID)
				if err != nil {
					return err
				}
				if loaderID != currentLoaderID {
					return commandError("snapshot_document_changed", "page", "Page navigated during snapshot collection. Take a fresh snapshot.", ExitConnection, []string{"cdp a11y snapshot --refs --json"})
				}
				scope := target.TargetID
				if frameID != "" {
					scope += ":" + frameID
				}
				tokens := make(map[int]string, len(references))
				for line, nodeID := range references {
					tokens[line] = fmt.Sprintf("%s:%s:%d", scope, loaderID, nodeID)
				}
				report["references"] = tokens
				report["loader_id"] = loaderID
			}
			if frameID != "" {
				report["frame_id"] = frameID
			}
			if targetIndex > 0 {
				report["target_index"] = targetIndex
			}
			return a.render(ctx, fmt.Sprintf("a11y-snapshot\t%d lines", snapshot.LineCount), report)
		}
		if frameID != "" {
			return withExactFrame(ctx, client, session, targetID, frameID, collect)
		}
		return collect(session, 0, nil)
	}}
	cmd.Flags().StringVar(&targetID, "target", "", "page target id or unique prefix")
	cmd.Flags().StringVar(&urlContains, "url-contains", "", "use the unique page whose URL contains this text")
	cmd.Flags().StringVar(&titleContains, "title-contains", "", "use the unique page whose title contains this text")
	cmd.Flags().IntVar(&targetIndex, "target-index", 0, "select a 1-based page target index")
	cmd.Flags().StringVar(&frameID, "frame", "", "exact child frame ID within the selected page target")
	cmd.Flags().StringVar(&selector, "selector", "body", "CSS selector that names the intended snapshot scope")
	cmd.Flags().IntVar(&depth, "depth", 4, "maximum accessibility tree depth to include")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum snapshot lines to return")
	cmd.Flags().BoolVar(&includeIgnored, "include-ignored", false, "include ignored accessibility nodes")
	cmd.Flags().BoolVar(&refs, "refs", false, "include click references keyed by 1-based snapshot line in JSON")
	return cmd
}

func snapshotLoaderID(ctx context.Context, session *cdp.PageSession, frameID string) (string, error) {
	var tree frameTreeResponse
	if err := execSessionJSON(ctx, session, "Page.getFrameTree", nil, &tree); err != nil {
		return "", fmt.Errorf("read snapshot document identity: %w", err)
	}
	if loader := frameLoaderID(tree.FrameTree, frameID); loader != "" {
		return loader, nil
	}
	return "", commandError("snapshot_document_unavailable", "page", "Chrome did not report the snapshot frame loader ID. Take a fresh snapshot.", ExitConnection, []string{"cdp a11y snapshot --refs --json"})
}

func frameLoaderID(tree *frameTreeNode, frameID string) string {
	if tree == nil || tree.Frame == nil {
		return ""
	}
	if frameID == "" || tree.Frame.ID == frameID {
		return tree.Frame.LoaderID
	}
	for i := range tree.ChildFrames {
		if loader := frameLoaderID(&tree.ChildFrames[i], frameID); loader != "" {
			return loader
		}
	}
	return ""
}
