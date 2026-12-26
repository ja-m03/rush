package admission

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// Conditions of the cache, as readiness reports them.
const (
	CacheOff         = "not_configured"
	CacheOK          = "ok"
	CacheRebuilding  = "rebuilding"
	CacheUnavailable = "unavailable"
)

// Line is a copy of the waiting tickets in Redis: for every run a sorted set of
// tickets, and the queue revision that set stands for. It answers one question,
// how many are ahead. Losing it costs time, never a place.
type Line struct {
	redis     *redis.Client
	prefix    string
	condition atomic.Value
	rebuilds  atomic.Int64
	log       *slog.Logger
}

// NewLine prepares the cache. It does not connect: Redis may come and go.
// Everything is stored under the prefix, so instances can share a server.
func NewLine(url, instance string, log *slog.Logger) (*Line, error) {
	options, err := redis.ParseURL(url)
	if err != nil {
		return nil, errors.New("the Redis address must look like redis://127.0.0.1:6379/0")
	}
	options.DialTimeout, options.ReadTimeout, options.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond
	options.MaxRetries = -1 // PostgreSQL answers instead
	options.PoolSize = 16
	l := &Line{redis: redis.NewClient(options), prefix: "rush:" + instance + ":line:", log: log}
	l.condition.Store(CacheUnavailable)
	return l, nil
}

// become changes the condition and says so once, not on every failed attempt.
func (l *Line) become(condition string, why error) {
	if l.condition.Swap(condition) == condition {
		return
	}
	if why != nil {
		l.log.Warn("position cache", "condition", condition, "error", why.Error())
	} else {
		l.log.Info("position cache", "condition", condition, "rebuilds", l.rebuilds.Load())
	}
}

func (l *Line) Close() error { return l.redis.Close() }

func (l *Line) Condition() (condition string, rebuilds int64) {
	if l == nil {
		return CacheOff, 0
	}
	return l.condition.Load().(string), l.rebuilds.Load()
}

func (l *Line) keys(runID string) []string {
	return []string{l.prefix + runID + ":waiting", l.prefix + runID + ":revision"}
}

// Ahead returns false when the cache cannot answer for this ticket.
func (l *Line) Ahead(ctx context.Context, runID string, ticket int64) (int64, bool) {
	if l == nil || l.condition.Load() != CacheOK {
		return 0, false
	}
	rank, err := l.redis.ZRank(ctx, l.keys(runID)[0], strconv.FormatInt(ticket, 10)).Result()
	if err != nil && !errors.Is(err, redis.Nil) && ctx.Err() == nil {
		l.become(CacheUnavailable, err) // the next readers need not wait for the timeout
	}
	return rank, err == nil
}

// advance applies changes only on top of the revision they were computed from.
// Copies kept long after their run ended disappear by themselves.
var advance = redis.NewScript(`
if redis.call('GET', KEYS[2]) ~= ARGV[1] then return 0 end
for i = 3, #ARGV, 2 do
  if ARGV[i + 1] == '1' then redis.call('ZADD', KEYS[1], ARGV[i], ARGV[i]) else redis.call('ZREM', KEYS[1], ARGV[i]) end
end
redis.call('SET', KEYS[2], ARGV[2], 'EX', 3600)
redis.call('EXPIRE', KEYS[1], 3600)
return 1`)

// Project brings the copy of one run up to date and returns the revision it
// then has. rebuilt says that there was no usable copy.
func (s *Service) Project(ctx context.Context, runID string) (revision int64, rebuilt bool, err error) {
	l := s.Line
	keys := l.keys(runID)
	cached, err := l.redis.Get(ctx, keys[1]).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 0, false, err
	}
	rebuilt = errors.Is(err, redis.Nil)
	from, _ := strconv.ParseInt(cached, 10, 64)
	type change struct {
		Ticket  int64
		Waiting bool
	}
	var changes []change
	// One snapshot, so the tickets are exactly those of the revision.
	err = pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT revision FROM queues WHERE run_id = $1`, runID).Scan(&revision); err != nil || (!rebuilt && revision == from) {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT ticket, state = 'WAITING' FROM queue_entries
			WHERE run_id = $1 AND CASE WHEN $3 THEN state = 'WAITING' ELSE revision > $2 END`, runID, from, rebuilt)
		if err != nil {
			return err
		}
		changes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[change])
		return err
	})
	if err != nil || (!rebuilt && revision <= from) {
		return revision, false, err
	}
	if !rebuilt {
		args := []any{cached, revision}
		for _, c := range changes {
			waiting := "0"
			if c.Waiting {
				waiting = "1"
			}
			args = append(args, c.Ticket, waiting)
		}
		// Zero means another process was faster. Its copy is just as good.
		_, err = advance.Run(ctx, l.redis, keys, args...).Int()
		return revision, false, err
	}
	// Build the new copy aside and swap it in whole. SetNX lets one of several
	// rebuilding processes win.
	aside := fmt.Sprintf("%s:%d", keys[0], time.Now().UnixNano())
	members := make([]redis.Z, len(changes))
	for i, c := range changes {
		members[i] = redis.Z{Score: float64(c.Ticket), Member: c.Ticket}
	}
	for start := 0; start < len(members); start += 5000 {
		if err := l.redis.ZAdd(ctx, aside, members[start:min(start+5000, len(members))]...).Err(); err != nil {
			return revision, false, err
		}
	}
	if len(members) > 0 {
		if err := l.redis.Expire(ctx, aside, time.Minute).Err(); err != nil {
			return revision, false, err
		}
	}
	err = swap.Run(ctx, l.redis, append(keys, aside), revision).Err()
	return revision, true, err
}

var swap = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then redis.call('DEL', KEYS[3]) return 0 end
redis.call('DEL', KEYS[1])
if redis.call('EXISTS', KEYS[3]) == 1 then redis.call('RENAME', KEYS[3], KEYS[1]) redis.call('EXPIRE', KEYS[1], 3600) end
redis.call('SET', KEYS[2], ARGV[1], 'EX', 3600)
return 1`)

// ProjectAll updates every line in use. The cache answers readers only after a
// whole pass has succeeded.
func (s *Service) ProjectAll(ctx context.Context) error {
	l := s.Line
	if err := l.redis.Ping(ctx).Err(); err != nil {
		l.become(CacheUnavailable, err)
		return err
	}
	if l.condition.Load() == CacheUnavailable {
		l.become(CacheRebuilding, nil)
	}
	runs, err := s.inUse(ctx)
	if err != nil {
		return err
	}
	for _, runID := range runs {
		_, rebuilt, err := s.Project(ctx, runID)
		if err != nil {
			l.become(CacheUnavailable, err)
			return err
		}
		if rebuilt {
			l.rebuilds.Add(1)
		}
	}
	l.become(CacheOK, nil)
	return nil
}

// KeepProjecting follows the lines until the context ends. Failures show up as
// the cache's condition.
func (s *Service) KeepProjecting(ctx context.Context, every time.Duration) {
	repeat(ctx, every, func() { _ = s.ProjectAll(ctx) })
}
