package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"rush/internal/payment"

	"github.com/jackc/pgx/v5"
)

const (
	callbackTries  = 8
	callbackBatch  = 32
	callbackWindow = 10 * time.Minute // nobody is told about older answers
)

// callback is one planned announcement: what to say, which copy of it, and
// after how long.
type callback struct {
	says  string
	copy  int
	after time.Duration
}

// plan decides how an operation is announced. Normally that is once, as soon as
// there is an answer. Two scenarios say more than that.
func plan(scenario string, wait time.Duration) []callback {
	switch scenario {
	case AnswerLate:
		return []callback{{"pending", 1, 0}, {"final", 1, wait}}
	case ShuffledCallbacks: // the answer twice, then the older news, then the answer again
		return []callback{{"final", 1, 0}, {"final", 2, 0}, {"pending", 1, 250 * time.Millisecond}, {"final", 3, 500 * time.Millisecond}}
	}
	return []callback{{"final", 1, wait}}
}

func schedule(ctx context.Context, tx pgx.Tx, runID, key, scenario string, now, available time.Time) error {
	for _, c := range plan(scenario, available.Sub(now)) {
		if _, err := tx.Exec(ctx, `INSERT INTO callbacks (run_id, operation_key, says, copy, due_at) VALUES ($1, $2, $3, $4, $5)`,
			runID, key, c.says, c.copy, now.Add(c.after)); err != nil {
			return err
		}
	}
	return nil
}

// Announcer delivers callbacks. It repeats one until the receiver says it got
// it, so a receiver may see any of them more than once.
type Announcer struct {
	Service *Service
	URL     string
	Secret  string
	Log     *slog.Logger
	client  http.Client
}

// Run delivers until ctx ends.
func (a *Announcer) Run(ctx context.Context) {
	a.client.Timeout = 2 * time.Second
	for ctx.Err() == nil {
		sent, err := a.deliver(ctx)
		if err != nil && ctx.Err() == nil {
			a.Log.Warn("callbacks could not be sent", "error", err.Error())
		}
		pause := 50 * time.Millisecond
		if err != nil {
			pause = time.Second
		}
		if sent == callbackBatch {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

type due struct {
	RunID, Key, Says string
	Copy, Try        int
}

func (a *Announcer) deliver(ctx context.Context) (int, error) {
	rows, err := a.Service.Pool.Query(ctx, `SELECT c.run_id, c.operation_key, c.says, c.copy, count(d.try) + 1
		FROM callbacks c LEFT JOIN deliveries d USING (run_id, operation_key, says, copy)
		WHERE c.due_at <= clock_timestamp() AND c.due_at > clock_timestamp() - $1 * interval '1 millisecond'
		GROUP BY c.run_id, c.operation_key, c.says, c.copy, c.due_at
		HAVING NOT coalesce(bool_or(d.outcome = 'acknowledged'), false) AND count(d.try) < $2
		   AND coalesce(max(d.sent_at) + power(2, count(d.try)) * interval '250 milliseconds', '-infinity') <= clock_timestamp()
		ORDER BY c.due_at LIMIT $3`, callbackWindow.Milliseconds(), callbackTries, callbackBatch)
	if err != nil {
		return 0, err
	}
	batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return 0, err
	}
	errs := make([]error, len(batch))
	var wg sync.WaitGroup
	for i, d := range batch {
		wg.Go(func() { errs[i] = a.send(ctx, d) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return len(batch), err
		}
	}
	return len(batch), nil
}

func (a *Announcer) send(ctx context.Context, d due) error {
	news, err := a.Service.Lookup(ctx, d.RunID, d.Key)
	if err != nil {
		return err
	}
	if d.Says == "pending" {
		news.Status, news.Reason, news.AuthorizationID, news.EffectID = payment.Pending, "", "", ""
	}
	body, err := json.Marshal(news)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(payment.SignatureHeader, payment.Sign(a.Secret, body))
	outcome := "no_reply"
	if res, err := a.client.Do(req); err == nil {
		io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		res.Body.Close()
		outcome = "refused"
		if res.StatusCode/100 == 2 {
			outcome = "acknowledged"
		}
	}
	a.Log.Info("callback", "run", d.RunID, "operation", d.Key, "says", d.Says, "copy", d.Copy, "try", d.Try, "outcome", outcome)
	_, err = a.Service.Pool.Exec(ctx, `INSERT INTO deliveries (run_id, operation_key, says, copy, try, outcome, sent_at)
		VALUES ($1, $2, $3, $4, $5, $6, clock_timestamp())`, d.RunID, d.Key, d.Says, d.Copy, d.Try, outcome)
	return err
}
