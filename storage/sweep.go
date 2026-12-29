package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Sweep is the cleanup pass. It removes unfinished and refused uploads whose
// time has passed, finishes deletions that could not reach storage, and
// takes over checks whose server stopped. It is safe to run from several
// processes at once, and again and again.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.o.Now()
	var problems []error
	if _, err := s.pool.Exec(ctx,
		`update keel.files set status = 'deleting' where status in ('pending', 'refused') and expires_at < $1`, now); err != nil {
		problems = append(problems, err)
	}

	ids, err := s.ids(ctx, `select id from keel.files where status = 'deleting' order by id limit 200`)
	if err != nil {
		problems = append(problems, err)
	}
	for _, id := range ids {
		// Another process may have removed it first; that is fine.
		if err := s.purgeID(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
			problems = append(problems, err)
		}
	}

	ids, err = s.ids(ctx, `select id from keel.files where status = 'checking' and check_started_at < $1 order by id limit 50`, now.Add(-staleCheck))
	if err != nil {
		problems = append(problems, err)
	}
	for _, id := range ids {
		if job := s.startCheck(ctx, id); job != nil {
			select {
			case <-job.done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return errors.Join(problems...)
}

// ids runs a query that returns row ids.
func (s *Service) ids(ctx context.Context, sql string, args ...any) ([]int64, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// Run runs the cleanup pass every ten minutes until ctx ends. Start it in
// its own goroutine when the site starts.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("storage: the cleanup pass had problems", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
