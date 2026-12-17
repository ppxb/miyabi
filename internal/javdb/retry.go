package javdb

import (
	"context"
	"time"
)

const (
	maxRateLimitRetries = 3
	maxRateLimitWait    = 2 * time.Minute
)

// All API, form and web callers share the cooldown, including library and
// subscription workers. A late response must never shorten an already
// announced Retry-After interval.
func (c *Client) deferRequests(delay time.Duration) {
	c.gate.Extend(delay, &HTTPError{StatusCode: 429, RetryAfter: delay})
}

func (c *Client) waitRequest(ctx context.Context, deadline time.Time) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if delay := c.gate.Cooldown(); delay > 0 {
			// Do not truncate Retry-After and hit the server early. Long cooldowns
			// survive this call; the caller can retry the failed item later.
			if delay > time.Until(deadline) {
				return &HTTPError{StatusCode: 429, RetryAfter: delay}
			}
			if err := c.gate.WaitCooldown(ctx, delay); err != nil {
				return err
			}
			continue
		}
		if err := c.gate.WaitLimiter(ctx); err != nil {
			return err
		}
		// Another in-flight request may have received 429 while this one waited
		// for its rate token. Recheck, and pace callers again after the cooldown.
		if c.gate.Cooldown() <= 0 {
			return nil
		}
	}
}
