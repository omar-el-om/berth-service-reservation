// Package redisx contient le cache des disponibilités et la limite de débit.
package redisx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/omar-el-om/berth-service-reservation/internal/booking"
)

const (
	contentTTL = 30 * time.Second
	versionTTL = 24 * time.Hour
)

// La version ne peut qu'augmenter : un message en retard ne ramène jamais un
// ancien contenu.
var raiseVersion = redis.NewScript(`
local current = tonumber(redis.call('GET', KEYS[1]) or '-1')
if tonumber(ARGV[1]) > current then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
  return 1
end
return 0`)

// Cache range chaque réponse sous une clé qui contient la version du quai.
//
// Le piège classique : A lit la base, B réserve et vide le cache, puis A écrit
// son ancienne réponse. Ici, A écrit sous l'ancienne version, que plus personne
// ne lit : le problème disparaît sans verrou.
type Cache struct {
	client redis.UniversalClient
	log    *slog.Logger
	group  singleflight.Group
	onRead func(result string)
}

func NewCache(client redis.UniversalClient, log *slog.Logger, onRead func(result string)) *Cache {
	return &Cache{client: client, log: log, onRead: onRead}
}

func versionKey(berthID int64) string { return fmt.Sprintf("berth:{%d}:version", berthID) }

func (c *Cache) Availability(ctx context.Context, berthID int64, w booking.Slot,
	load func(context.Context) ([]booking.Slot, error)) ([]booking.Slot, error) {
	// La version est lue AVANT la base : c'est ce qui rend l'écriture sûre.
	version, err := c.client.Get(ctx, versionKey(berthID)).Result()
	if errors.Is(err, redis.Nil) {
		version, err = "0", nil
	}
	if err != nil {
		c.onRead("error")
		c.log.WarnContext(ctx, "cache indisponible, lecture directe", "error", err)
		return load(ctx)
	}

	key := fmt.Sprintf("berth:{%d}:free:%s:%d:%d", berthID, version,
		w.Start.UnixMicro(), w.End.UnixMicro())
	if raw, err := c.client.Get(ctx, key).Bytes(); err == nil {
		var slots []booking.Slot
		if json.Unmarshal(raw, &slots) == nil {
			c.onRead("hit")
			return slots, nil
		}
	}

	c.onRead("miss")
	// Mille lectures simultanées d'une clé absente = une seule requête SQL.
	// Le contexte est détaché : l'abandon d'un client ne pénalise pas les autres.
	result := c.group.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		slots, err := load(ctx)
		if err != nil {
			return nil, err
		}
		if raw, err := json.Marshal(slots); err == nil {
			if err := c.client.Set(ctx, key, raw, contentTTL).Err(); err != nil {
				c.log.WarnContext(ctx, "écriture du cache impossible", "error", err)
			}
		}
		return slots, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.([]booking.Slot), nil
	}
}

func (c *Cache) Invalidate(ctx context.Context, berthID, version int64) error {
	return raiseVersion.Run(ctx, c.client, []string{versionKey(berthID)}, version,
		int(versionTTL.Seconds())).Err()
}

// NoCache lit toujours la base. Il sert à mesurer le gain du cache.
type NoCache struct{}

func (NoCache) Availability(ctx context.Context, _ int64, _ booking.Slot,
	load func(context.Context) ([]booking.Slot, error)) ([]booking.Slot, error) {
	return load(ctx)
}

func (NoCache) Invalidate(context.Context, int64, int64) error { return nil }
