package degradation_detector

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/slack-go/slack"
)

// SlackFailure is the messages that Slack did not accept for one channel.
type SlackFailure struct {
	Channel string
	Count   int
	// Redirected is how many of the messages went to the fallback channel instead; the rest are lost.
	Redirected int
	// Error is the error of the last failed message.
	Error string
}

// slackFailureLog collects the failed messages of a run by channel.
type slackFailureLog struct {
	mu        sync.Mutex
	byChannel map[string]*SlackFailure
}

var slackFailures slackFailureLog

// slackFallbackChannel is the channel without the leading #, empty when a rejected message is dropped.
var slackFallbackChannel atomic.Pointer[string]

// SetSlackFallbackChannel sets the channel that gets a message when Slack rejects the channel of the message.
func SetSlackFallbackChannel(channel string) {
	channel = strings.TrimPrefix(channel, "#")
	slackFallbackChannel.Store(&channel)
}

func slackFallback() string {
	if channel := slackFallbackChannel.Load(); channel != nil {
		return *channel
	}
	return ""
}

func (l *slackFailureLog) record(channel string, err error, redirected bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byChannel == nil {
		l.byChannel = map[string]*SlackFailure{}
	}
	failure, ok := l.byChannel[channel]
	if !ok {
		failure = &SlackFailure{Channel: channel}
		l.byChannel[channel] = failure
	}
	failure.Count++
	if redirected {
		failure.Redirected++
	}
	failure.Error = err.Error()
}

func (l *slackFailureLog) list() []SlackFailure {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := make([]SlackFailure, 0, len(l.byChannel))
	for _, failure := range l.byChannel {
		result = append(result, *failure)
	}
	slices.SortFunc(result, func(a, b SlackFailure) int { return strings.Compare(a.Channel, b.Channel) })
	return result
}

// SlackFailures returns the channels that did not get a message of this run, sorted by name. Such a message went to
// the fallback channel or is lost.
func SlackFailures() []SlackFailure {
	return slackFailures.list()
}

// FindUnreachableSlackChannels returns the channels that the bot cannot post to, sorted: the ones that are not among
// the public channels of the workspace and the private channels with the bot. The bot posts to every public channel,
// and to a private channel only as its member. Such a channel does not exist, is archived, or is private without the bot.
//
// Slack lists the private channels of the bot only for a token with the groups:read scope. Without the scope the
// private channels are not known and the second result is false: every private channel is in the first result then.
func FindUnreachableSlackChannels(ctx context.Context, client *http.Client, channels []string) ([]string, bool, error) {
	slackToken := os.Getenv("SLACK_TOKEN")
	if slackToken == "" {
		return nil, false, errors.New("SLACK_TOKEN is not set")
	}
	return findUnreachableSlackChannels(ctx, slack.New(slackToken, slack.OptionHTTPClient(client)), channels)
}

func findUnreachableSlackChannels(ctx context.Context, api *slack.Client, channels []string) ([]string, bool, error) {
	unreachable, err := findSlackChannelsOutside(ctx, api, channels, []string{"public_channel", "private_channel"})
	if err == nil {
		return unreachable, true, nil
	}
	if !strings.Contains(err.Error(), "missing_scope") {
		return nil, false, err
	}
	slog.Warn("the slack token has no groups:read scope, the private channels are not checked", "error", err)
	unreachable, err = findSlackChannelsOutside(ctx, api, channels, []string{"public_channel"})
	return unreachable, false, err
}

// slackChannelId matches a channel that the settings give by its ID: the list of the channels has only names to compare.
var slackChannelId = regexp.MustCompile(`^[CG][A-Z0-9]{8,}$`)

// findSlackChannelsOutside returns the channels that Slack does not list among its channels of the types, sorted.
func findSlackChannelsOutside(ctx context.Context, api *slack.Client, channels []string, types []string) ([]string, error) {
	missing := map[string]bool{}
	for _, channel := range channels {
		name := strings.TrimPrefix(channel, "#")
		if name != "" && !slackChannelId.MatchString(name) {
			missing[name] = true
		}
	}
	params := &slack.GetConversationsParameters{ExcludeArchived: true, Limit: 1000, Types: types}
	for len(missing) > 0 {
		page, cursor, err := api.GetConversationsContext(ctx, params)
		if rateLimited, ok := errors.AsType[*slack.RateLimitedError](err); ok {
			slog.Info("slack rate limited the list of the channels, retrying", "retryAfter", rateLimited.RetryAfter)
			select {
			case <-ctx.Done():
				return nil, err
			case <-time.After(rateLimited.RetryAfter):
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, channel := range page {
			delete(missing, channel.Name)
		}
		if cursor == "" {
			break
		}
		params.Cursor = cursor
	}
	result := make([]string, 0, len(missing))
	for name := range missing {
		result = append(result, name)
	}
	slices.Sort(result)
	return result, nil
}
