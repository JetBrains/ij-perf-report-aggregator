package degradation_detector

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// Hook posts the new degradations of one team to a webhook, besides the Slack message.
//
// A hook selects the degradations of the settings whose Slack channel is Channel, so it gets what the team gets in its
// channel. Db, Table, ProjectPrefix, Branch and MetricPrefix narrow the selection further when they are set.
// A degradation reaches a hook once: the detector sends only the degradations that it stored as new accidents.
//
// The URL and the token of the webhook come from the environment variables URLEnv and TokenEnv. The CronJob reads them
// from the Kubernetes secret Secret, which is listed in degradationDetector.hookSecrets of the Helm values. A hook
// whose variables are not set sends nothing.
type Hook struct {
	// Name identifies the hook in the logs.
	Name    string
	Channel string

	Db            string
	Table         string
	ProjectPrefix string
	Branch        string
	MetricPrefix  string

	Secret   string
	URLEnv   string
	TokenEnv string
	// AuthScheme is the scheme of the Authorization header: "Bearer" when empty, "ApiKey" for Air Automation.
	AuthScheme string
}

// HookEvent is the JSON body of a hook request: the degradations of one build of a hook. Its own fields are those of the
// largest change, and Degradations lists every change of the build, the largest first. One change of the code often
// moves several metrics of a build, so the receiver gets one event for it, not one event for each metric.
type HookEvent struct {
	// EventID is the same for every delivery of one set of degradations of a build, so the receiver can drop a repeated
	// one. A later run that finds other degradations of the same build sends them with another id.
	EventID string `json:"eventId"`
	Source  string `json:"source"`
	Kind    string `json:"kind"`
	Db      string `json:"db"`
	Table   string `json:"table"`
	Project string `json:"project"`
	Metric  string `json:"metric"`
	Mode    string `json:"mode"`
	Branch  string `json:"branch"`
	Machine string `json:"machine"`
	Build   string `json:"build"`
	// PreviousBuild is the last build with the old value, when the analysis knows it. Then the change came with the
	// commits between PreviousBuild and Build.
	PreviousBuild string `json:"previousBuild,omitempty"`
	// Analysis names the check that found the change: "step", "drift", "threshold" or "change-point".
	Analysis      string  `json:"analysis"`
	Date          string  `json:"date"`
	PreviousValue float64 `json:"previousValue"`
	NewValue      float64 `json:"newValue"`
	ChangePercent float64 `json:"changePercent"`
	Reason        string  `json:"reason"`
	ChartURL      string  `json:"chartUrl"`
	ReportURL     string  `json:"reportUrl"`
	// Degradations lists every change of the build that the hook got, with the change of the fields above first.
	Degradations []HookChange `json:"degradations"`
}

// HookChange is one changed metric of the build of a HookEvent.
type HookChange struct {
	Project       string  `json:"project"`
	Metric        string  `json:"metric"`
	PreviousBuild string  `json:"previousBuild,omitempty"`
	Analysis      string  `json:"analysis"`
	PreviousValue float64 `json:"previousValue"`
	NewValue      float64 `json:"newValue"`
	ChangePercent float64 `json:"changePercent"`
	Reason        string  `json:"reason"`
	ChartURL      string  `json:"chartUrl"`
}

func (e HookEvent) change() HookChange {
	return HookChange{
		Project: e.Project, Metric: e.Metric, PreviousBuild: e.PreviousBuild, Analysis: e.Analysis,
		PreviousValue: e.PreviousValue, NewValue: e.NewValue, ChangePercent: e.ChangePercent, Reason: e.Reason, ChartURL: e.ChartURL,
	}
}

// buildEvent joins the events of one build of the hook named hook into one event. The largest change gives the fields of
// the event, and the rest go into Degradations after it.
func buildEvent(hook string, events []HookEvent) HookEvent {
	sorted := slices.Clone(events)
	slices.SortStableFunc(sorted, func(a, b HookEvent) int {
		if c := cmp.Compare(b.ChangePercent, a.ChangePercent); c != 0 {
			return c
		}
		return cmp.Compare(a.Project+a.Metric, b.Project+b.Metric)
	})
	event := sorted[0]
	event.Degradations = make([]HookChange, 0, len(sorted))
	keys := make([]string, 0, len(sorted))
	for _, e := range sorted {
		event.Degradations = append(event.Degradations, e.change())
		keys = append(keys, e.Project+"/"+e.Metric)
	}
	slices.Sort(keys)
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	event.EventID = hook + ":" + event.Build + ":" + hex.EncodeToString(digest[:4])
	return event
}

const (
	maxHookAttempts = 4
	hookRetryPause  = 5 * time.Second
	hookTimeout     = 2 * time.Minute
	maxHookRequests = 5
)

func (h Hook) matches(s PerformanceSettings) bool {
	if normalizeChannel(s.Channel) != normalizeChannel(h.Channel) {
		return false
	}
	if h.Db != "" && s.Db != h.Db || h.Table != "" && s.Table != h.Table || h.Branch != "" && s.Branch != h.Branch {
		return false
	}
	// MergeDegradations merges the projects and the metrics of one channel, metric and build; it joins the metrics with commas.
	return slices.ContainsFunc(s.Projects(), func(p string) bool { return strings.HasPrefix(p, h.ProjectPrefix) }) &&
		anyHasPrefix(s.Metric, h.MetricPrefix)
}

func normalizeChannel(channel string) string {
	return strings.TrimPrefix(channel, "#")
}

// anyHasPrefix tells whether one of the comma-separated values starts with prefix. An empty prefix matches all values.
func anyHasPrefix(values string, prefix string) bool {
	for value := range strings.SplitSeq(values, ",") {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func (h Hook) authorization(token string) string {
	scheme := h.AuthScheme
	if scheme == "" {
		scheme = "Bearer"
	}
	return scheme + " " + token
}

func newHookEvent(s PerformanceSettings, d Degradation) HookEvent {
	kind := "improvement"
	if d.IsDegradation {
		kind = "degradation"
	}
	mode := "default"
	if s.Mode != "" {
		mode = s.Mode
	}
	// The receiver gets the merged projects joined with commas, as before they were kept as a list.
	project := strings.Join(s.Projects(), ",")
	return HookEvent{
		EventID:       project + "/" + s.Metric + ":" + d.Build,
		Source:        "ij-perf",
		Kind:          kind,
		Db:            s.Db,
		Table:         s.Table,
		Project:       project,
		Metric:        s.Metric,
		Mode:          mode,
		Branch:        s.Branch,
		Machine:       s.Machine,
		Build:         d.Build,
		PreviousBuild: d.PreviousBuild,
		Analysis:      analysisName(d),
		Date:          time.UnixMilli(d.timestamp).UTC().Format(time.RFC3339),
		PreviousValue: d.medianValues.previousValue,
		NewValue:      d.medianValues.newValue,
		ChangePercent: d.medianValues.PercentageChange(),
		Reason:        getReason(d),
		ChartURL:      slackLinkURL(s.ChartLink(d)),
		ReportURL:     slackLinkURL(eventLink(s.Projects(), d.Build, d.timestamp)),
	}
}

func analysisName(d Degradation) string {
	switch {
	case d.step != nil && d.step.kind == StepDrift:
		return "drift"
	case d.step != nil:
		return "step"
	case d.threshold != nil:
		return "threshold"
	}
	return "change-point"
}

// slackLinkURL returns the URL of a Slack link "<url|text>", or the text itself when it is no Slack link.
func slackLinkURL(link string) string {
	if !strings.HasPrefix(link, "<") || !strings.HasSuffix(link, ">") {
		return link
	}
	url, _, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(link, "<"), ">"), "|")
	return url
}

// SendDegradationsToHooks posts the degradations to every configured hook that matches their settings: one event for each
// build of a hook, with every degradation of the build, see buildEvent. A delivery that fails after its retries is logged:
// the accidents are stored already, so a later run does not send them again.
//
// The hook is the only delivery of the degradations of HookOnly settings. So such a degradation goes to the Slack channel
// of its settings when no configured hook matches it or when its event fails, see fallBackToSlack.
func SendDegradationsToHooks(degradations <-chan DegradationWithSettings, client *http.Client, hooks []Hook) {
	sendDegradationsToHooks(degradations, client, hooks, hookTimeout, fallBackToSlack)
}

func sendDegradationsToHooks(
	degradations <-chan DegradationWithSettings,
	client *http.Client,
	hooks []Hook,
	timeout time.Duration,
	fallBack func(ctx context.Context, client *http.Client, settings PerformanceSettings, degradation Degradation),
) {
	type target struct {
		hook  Hook
		url   string
		token string
	}
	targets := make([]target, 0, len(hooks))
	for _, hook := range hooks {
		url, token := os.Getenv(hook.URLEnv), os.Getenv(hook.TokenEnv)
		if url == "" || token == "" {
			slog.Info("hook is not configured, it sends nothing", "hook", hook.Name, "urlEnv", hook.URLEnv, "tokenEnv", hook.TokenEnv)
			continue
		}
		targets = append(targets, target{hook, url, token})
	}

	type key struct {
		target int
		build  string
	}
	type hookOnly struct {
		settings    PerformanceSettings
		degradation Degradation
	}
	byBuild := map[key][]HookEvent{}
	hookOnlyByBuild := map[key][]hookOnly{}
	var unmatched []hookOnly
	var order []key
	for result := range degradations {
		settings, ok := result.Settings.(PerformanceSettings)
		if !ok {
			continue
		}
		matched := false
		for i, t := range targets {
			if !t.hook.matches(settings) {
				continue
			}
			matched = true
			k := key{i, result.Details.Build}
			if _, known := byBuild[k]; !known {
				order = append(order, k)
			}
			byBuild[k] = append(byBuild[k], newHookEvent(settings, result.Details))
			if settings.HookOnly {
				hookOnlyByBuild[k] = append(hookOnlyByBuild[k], hookOnly{settings, result.Details})
			}
		}
		if settings.HookOnly && !matched {
			unmatched = append(unmatched, hookOnly{settings, result.Details})
		}
	}

	var group errgroup.Group
	group.SetLimit(maxHookRequests)
	for _, d := range unmatched {
		group.Go(func() error {
			slog.Warn("no configured hook gets a degradation of hook-only settings, it goes to Slack", "channel", d.settings.Channel, "metric", d.settings.Metric)
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			fallBack(ctx, client, d.settings, d.degradation)
			return nil
		})
	}
	for _, k := range order {
		t := targets[k.target]
		event := buildEvent(t.hook.Name, byBuild[k])
		group.Go(func() error {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if err := sendHookEvent(ctx, client, t.url, t.hook.authorization(t.token), event, hookRetryPause); err != nil {
				slog.Error("hook did not accept the event", "hook", t.hook.Name, "event", event.EventID, "error", err)
				// The attempts of a hook that hangs use up the deadline of ctx, so the fallback gets a deadline of its own.
				fallBackCtx, cancelFallBack := context.WithTimeout(context.Background(), timeout)
				defer cancelFallBack()
				for _, d := range hookOnlyByBuild[k] {
					fallBack(fallBackCtx, client, d.settings, d.degradation)
				}
				return nil
			}
			slog.Info("hook event was sent", "hook", t.hook.Name, "event", event.EventID, "degradations", len(event.Degradations))
			return nil
		})
	}
	_ = group.Wait()
}

// fallBackToSlack posts the detector message of a degradation of HookOnly settings to the channel of the settings, as for
// settings without HookOnly. A failure of the post goes to the Slack failures, see SlackFailures.
func fallBackToSlack(ctx context.Context, client *http.Client, settings PerformanceSettings, degradation Degradation) {
	message := settings.CreateSlackMessage(degradation)
	message.Channel = settings.Channel
	if err := SendSlackMessage(ctx, client, message); err != nil {
		slog.Error("error while sending the slack message of an undelivered hook event", "error", err, "message", message)
	}
}

// sendHookEvent retries a network error and a 5xx or 429 answer after retryPause times the attempt, and fails at once
// on another answer that is not 2xx.
func sendHookEvent(ctx context.Context, client *http.Client, url string, authorization string, event HookEvent, retryPause time.Duration) error {
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal the hook event: %w", err)
	}
	for attempt := 1; ; attempt++ {
		retry, err := postHookEvent(ctx, client, url, authorization, body)
		if err == nil {
			return nil
		}
		if !retry || attempt == maxHookAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * retryPause):
		}
	}
}

func postHookEvent(ctx context.Context, client *http.Client, url string, authorization string, body []byte) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("failed to create the request: %w", err)
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return true, fmt.Errorf("failed to send the request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	return resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests, fmt.Errorf("the hook answered %v", resp.Status)
}
