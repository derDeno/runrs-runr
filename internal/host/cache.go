package host

import (
	"context"
	"errors"
	"time"
)

type localCaches interface {
	cacheSize(context.Context, string) (uint64, error)
	evictCache(context.Context, string) error
}

type idleCache struct {
	key, profile string
	lastUsed     int64
	maxBytes     uint64
	maxHours     int
	active       bool
	size         uint64
}

// sweepCaches is called by the single host agent between polls.
// Only journaled namespaces with no held assignment can be evicted.
func (e *executor) sweepCaches(ctx context.Context, caches localCaches, now time.Time, rules *CacheRules, pressure func() bool) (int, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT key,profile,last_used,max_bytes,max_hours,
		EXISTS (SELECT 1 FROM tasks WHERE cache_key=cache_usage.key AND phase NOT IN ('cleaned','rejected')) FROM cache_usage
		ORDER BY last_used, key`)
	if err != nil {
		return 0, err
	}
	var idle []idleCache
	for rows.Next() {
		var item idleCache
		if err := rows.Scan(&item.key, &item.profile, &item.lastUsed, &item.maxBytes, &item.maxHours, &item.active); err != nil {
			rows.Close()
			return 0, err
		}
		idle = append(idle, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	var failures []error
	var total uint64
	totals := map[string]uint64{}
	if rules != nil {
		for i := range idle {
			item := &idle[i]
			item.maxHours = minSet(rules.Host.Hours, rules.Profiles[item.profile].Hours)
			if rules.Host.Bytes == 0 && rules.Profiles[item.profile].Bytes == 0 {
				continue
			}
			size, err := caches.cacheSize(ctx, item.key)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			item.size = size
			total += size
			totals[item.profile] += size
		}
	}
	removed := 0
	for _, item := range idle {
		if ctx.Err() != nil {
			break
		}
		if item.active {
			continue
		}
		evict := pressure() || (item.maxHours > 0 && now.Unix()-item.lastUsed >= int64(item.maxHours)*3600)
		if rules != nil {
			limit := rules.Profiles[item.profile].Bytes
			evict = evict || (rules.Host.Bytes > 0 && total > rules.Host.Bytes) || (limit > 0 && totals[item.profile] > limit)
		} else if !evict && item.maxBytes > 0 {
			size, err := caches.cacheSize(ctx, item.key)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			evict = size > item.maxBytes
		}
		if !evict {
			continue
		}
		if err := caches.evictCache(ctx, item.key); err != nil {
			failures = append(failures, err)
			continue
		}
		if _, err := e.db.ExecContext(ctx, "DELETE FROM cache_usage WHERE key=?", item.key); err != nil {
			failures = append(failures, err)
			continue
		}
		total -= item.size
		totals[item.profile] -= item.size
		removed++
	}
	return removed, errors.Join(failures...)
}

func minSet(a, b int) int {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}
