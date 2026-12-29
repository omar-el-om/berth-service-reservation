package redisx

import (
	"context"
	_ "embed"

	"github.com/redis/go-redis/v9"
)

//go:embed token_bucket.lua
var tokenBucketSource string

var tokenBucket = redis.NewScript(tokenBucketSource)

// Limiter applique un seau à jetons partagé par toutes les instances.
type Limiter struct {
	client    redis.UniversalClient
	perSecond int
	burst     int
}

func NewLimiter(client redis.UniversalClient, perSecond, burst int) *Limiter {
	return &Limiter{client: client, perSecond: perSecond, burst: burst}
}

func (l *Limiter) Allow(ctx context.Context, name string) (bool, error) {
	if l.perSecond <= 0 {
		return true, nil
	}
	allowed, err := tokenBucket.Run(ctx, l.client, []string{"rate:" + name},
		l.perSecond, l.burst).Int()
	return allowed == 1, err
}
