package listen

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/baoopn/spotify-tracker/internal/platform/redisx"
)

const (
	rateWindow = time.Hour
	// ChecksPerHour is how many Turnstile checks one client may cause per
	// hour, on every public /listen form together. It is looser than each
	// form's own limit, which counts verified submissions only: a failed
	// check or a Cloudflare outage does not use that up.
	ChecksPerHour = 20
)

// ErrRateLimited means the client sent too many requests this hour.
type ErrRateLimited struct{ RetryAfter time.Duration }

func (e ErrRateLimited) Error() string { return "too many listen requests" }

// turnstileVerifier checks Turnstile tokens (implemented by *Turnstile).
type turnstileVerifier interface {
	Verify(ctx context.Context, token, remoteIP string) error
}

// rateKV counts requests per client and window (Redis; tests replace it).
type rateKV interface {
	incr(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

type redisRate struct{ rdb *redis.Client }

func (r redisRate) incr(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	pipe := r.rdb.TxPipeline()
	n := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return n.Val(), nil
}

// visitor is who sends a public /listen form: the salted hash of their IP,
// and the Turnstile token with the IP it is checked for.
type visitor struct{ hash, token, ip string }

// gate stands in front of the public /listen forms (no sign-in).
type gate struct {
	rate rateKV
	// turnstile checks the Turnstile token; nil when Turnstile is off.
	turnstile turnstileVerifier
	now       func() time.Time
}

func newGate(rdb *redis.Client) gate { return gate{rate: redisRate{rdb}, now: time.Now} }

// pass checks one submission, in order: the Turnstile attempts limit (a
// flood never reaches Cloudflare), the Turnstile check, then the form's own
// limit of perHour verified submissions, counted under prefix.
func (g gate) pass(ctx context.Context, prefix string, perHour int64, v visitor) error {
	if g.turnstile != nil {
		if err := g.count(ctx, redisx.KeyListenCheckRatePrefix, ChecksPerHour, v.hash); err != nil {
			return err
		}
		if err := g.turnstile.Verify(ctx, v.token, v.ip); err != nil {
			return err
		}
	}
	return g.count(ctx, prefix, perHour, v.hash)
}

// count counts a use in the current hour (a fixed window); ErrRateLimited
// past limit.
func (g gate) count(ctx context.Context, prefix string, limit int64, hash string) error {
	now := g.now()
	window := now.Truncate(rateWindow)
	n, err := g.rate.incr(ctx, prefix+hash+":"+strconv.FormatInt(window.Unix(), 10), rateWindow)
	if err != nil {
		return fmt.Errorf("listen rate limit: %w", err)
	}
	if n > limit {
		return ErrRateLimited{RetryAfter: window.Add(rateWindow).Sub(now)}
	}
	return nil
}
