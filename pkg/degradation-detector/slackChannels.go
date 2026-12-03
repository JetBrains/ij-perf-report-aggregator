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
	"time"

	"github.com/slack-go/slack"
)

// SlackFailure is the messages that Slack did not accept for one channel.
type SlackFailure struct {
	Channel string
	Count   int
	// Error is the error of the last failed message.
	Error string
}

// slackFailureLog collects the failed messages of a run by channel.
type slackFailureLog struct {
	mu        sync.Mutex
	byChannel map[string]*SlackFailure
}

var slackFailures slackFailureLog

func (l *slackFailureLog) record(channel string, err error) {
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

// SlackFailures returns the channels that did not get a message of this run, sorted by name.
func SlackFailures() []SlackFailure {
	return slackFailures.list()
}

// FindNonPublicSlackChannels returns the channels that are not among the public channels of the workspace, sorted.
// The bot posts to every public channel. Such a channel does not exist, is archived, or is private: the bot posts to
// a private channel only as its member, and its token has no scope to list the private channels.
func FindNonPublicSlackChannels(ctx context.Context, client *http.Client, channels []string) ([]string, error) {
	slackToken := os.Getenv("SLACK_TOKEN")
	if slackToken == "" {
		return nil, errors.New("SLACK_TOKEN is not set")
	}
	return findNonPublicSlackChannels(ctx, slack.New(slackToken, slack.OptionHTTPClient(client)), channels)
}

// slackChannelId matches a channel that the settings give by its ID: the list of the channels has only names to compare.
var slackChannelId = regexp.MustCompile(`^[CG][A-Z0-9]{8,}$`)

func findNonPublicSlackChannels(ctx context.Context, api *slack.Client, channels []string) ([]string, error) {
	missing := map[string]bool{}
	for _, channel := range channels {
		name := strings.TrimPrefix(channel, "#")
		if name != "" && !slackChannelId.MatchString(name) {
			missing[name] = true
		}
	}
	params := &slack.GetConversationsParameters{ExcludeArchived: true, Limit: 1000, Types: []string{"public_channel"}}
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
