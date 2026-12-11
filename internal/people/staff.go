package people

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	// problemEvery is how often one failing source may post: a dependency
	// that stays down is one post an hour, not one per poll.
	problemEvery = time.Hour
	// maxPost keeps a problem post inside Discord's 2000-character limit.
	maxPost = 1900
)

// staff posts to the private staff channel.
type staff struct {
	dc      core.Discord
	channel string
	now     func() time.Time

	mu   sync.Mutex
	last map[string]time.Time // source → when its last problem was posted
}

// NewStaff returns the Staff port posting to channel. Problem posts
// "{source} is failing: {err}" at most once an hour per source; Post posts
// the text as is.
func NewStaff(dc core.Discord, channel string, now func() time.Time) core.Staff {
	if now == nil {
		now = time.Now
	}
	return &staff{dc: dc, channel: channel, now: now, last: make(map[string]time.Time)}
}

func (s *staff) Post(ctx context.Context, text string) {
	if s.dc == nil || s.channel == "" || text == "" {
		return
	}
	if _, err := s.dc.Send(ctx, s.channel, core.Message{Content: text}); err != nil {
		slog.Default().Warn("staff post failed", "err", err)
	}
}

func (s *staff) Problem(ctx context.Context, source string, err error) {
	if err == nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	if last, ok := s.last[source]; ok && now.Sub(last) < problemEvery {
		s.mu.Unlock()
		return
	}
	// Counted even if the post then fails: a Discord outage must not turn
	// every poll into a send attempt.
	s.last[source] = now
	s.mu.Unlock()
	s.Post(ctx, clip(source+" is failing: "+err.Error(), maxPost))
}

// clip shortens text to at most n characters.
func clip(text string, n int) string {
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	return string(r[:n-1]) + "…"
}
