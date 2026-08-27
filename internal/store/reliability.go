package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func insertAudit(ctx context.Context, tx *sql.Tx, event domain.AuditEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(id,actor_id,action,object_type,object_id,result,request_id,metadata,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		event.ID, event.ActorID, event.Action, event.ObjectType, event.ObjectID, event.Result, event.RequestID, event.Metadata, formatTime(event.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}
	return nil
}

func (s *Store) WriteAudit(ctx context.Context, event domain.AuditEvent) error {
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_events(id,actor_id,action,object_type,object_id,result,request_id,metadata,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		event.ID, event.ActorID, event.Action, event.ObjectType, event.ObjectID, event.Result, event.RequestID, event.Metadata, formatTime(event.CreatedAt))
	if err != nil {
		return fmt.Errorf("write audit: %w", err)
	}
	return nil
}

func insertJob(ctx context.Context, tx *sql.Tx, job domain.Job) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO outbox_jobs(id,kind,aggregate_id,payload,status,attempts,max_attempts,available_at,claimed_by,last_error,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		job.ID, job.Kind, job.AggregateID, job.Payload, job.Status, job.Attempts, job.MaxAttempts, formatTime(job.AvailableAt), job.ClaimedBy, job.LastError, formatTime(job.CreatedAt), formatTime(job.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert outbox job: %w", err)
	}
	return nil
}

func (s *Store) EnqueueJob(ctx context.Context, job domain.Job) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO outbox_jobs(id,kind,aggregate_id,payload,status,attempts,max_attempts,available_at,claimed_by,last_error,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		job.ID, job.Kind, job.AggregateID, job.Payload, job.Status, job.Attempts, job.MaxAttempts, formatTime(job.AvailableAt), job.ClaimedBy, job.LastError, formatTime(job.CreatedAt), formatTime(job.UpdatedAt))
	if err != nil {
		return fmt.Errorf("enqueue job: %w", err)
	}
	return nil
}

func (s *Store) RecoverStaleJobs(ctx context.Context, before, now time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE outbox_jobs SET status='retry',claimed_at=NULL,claimed_by='',available_at=?,last_error='claim expired during restart',updated_at=? WHERE status='processing' AND claimed_at < ?`, formatTime(now), formatTime(now), formatTime(before))
	if err != nil {
		return 0, fmt.Errorf("recover stale jobs: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read recovered count: %w", err)
	}
	return n, nil
}

func (s *Store) ClaimJobs(ctx context.Context, workerID string, limit int, now time.Time) ([]domain.Job, error) {
	if limit <= 0 {
		return nil, apperr.Invalid("store.ClaimJobs", "limit must be positive")
	}
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		claimed, err := s.claimJobsOnce(ctx, workerID, limit, now)
		if err == nil {
			return claimed, nil
		}
		if !isSQLiteBusy(err) {
			return nil, err
		}
		lastErr = err
		delay := time.Duration(attempt+1) * 10 * time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, fmt.Errorf("claim jobs after lock retries: %w", lastErr)
}

func (s *Store) claimJobsOnce(ctx context.Context, workerID string, limit int, now time.Time) ([]domain.Job, error) {
	claimed := make([]domain.Job, 0, limit)
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,kind,aggregate_id,payload,status,attempts,max_attempts,available_at,claimed_at,claimed_by,last_error,created_at,updated_at FROM outbox_jobs WHERE status IN ('pending','retry') AND available_at <= ? ORDER BY available_at,id LIMIT ?`, formatTime(now), limit)
		if err != nil {
			return fmt.Errorf("select claimable jobs: %w", err)
		}
		defer rows.Close()
		var candidates []domain.Job
		for rows.Next() {
			job, err := scanJob(rows)
			if err != nil {
				return err
			}
			candidates = append(candidates, job)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate claimable jobs: %w", err)
		}
		for _, job := range candidates {
			result, err := tx.ExecContext(ctx, `UPDATE outbox_jobs SET status='processing',claimed_at=?,claimed_by=?,attempts=attempts+1,updated_at=? WHERE id=? AND status IN ('pending','retry')`, formatTime(now), workerID, formatTime(now), job.ID)
			if err != nil {
				return fmt.Errorf("claim job %s: %w", job.ID, err)
			}
			n, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("read claim count: %w", err)
			}
			if n == 1 {
				job.Status = "processing"
				job.Attempts++
				job.ClaimedAt = &now
				job.ClaimedBy = workerID
				claimed = append(claimed, job)
			}
		}
		return nil
	})
	return claimed, err
}

func isSQLiteBusy(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") || strings.Contains(message, "sqlite_busy")
}

func scanJob(row rowScanner) (domain.Job, error) {
	var job domain.Job
	var available, created, updated string
	var claimed sql.NullString
	if err := row.Scan(&job.ID, &job.Kind, &job.AggregateID, &job.Payload, &job.Status, &job.Attempts, &job.MaxAttempts, &available, &claimed, &job.ClaimedBy, &job.LastError, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Job{}, apperr.NotFound("store.scanJob", "job not found")
		}
		return domain.Job{}, fmt.Errorf("scan job: %w", err)
	}
	var err error
	if job.AvailableAt, err = parseTime(available); err != nil {
		return domain.Job{}, err
	}
	if job.CreatedAt, err = parseTime(created); err != nil {
		return domain.Job{}, err
	}
	if job.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Job{}, err
	}
	if job.ClaimedAt, err = nullableTime(claimed); err != nil {
		return domain.Job{}, err
	}
	return job, nil
}

func (s *Store) CompleteJob(ctx context.Context, id, workerID string, at time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE outbox_jobs SET status='done',claimed_at=NULL,claimed_by='',last_error='',updated_at=? WHERE id=? AND status='processing' AND claimed_by=?`, formatTime(at), id, workerID)
	if err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read complete count: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.CompleteJob", "job claim is no longer owned")
	}
	return nil
}

func (s *Store) FailJob(ctx context.Context, job domain.Job, workerID, message string, retryAt, now time.Time) error {
	status := "retry"
	if job.Attempts >= job.MaxAttempts {
		status = "failed"
	}
	result, err := s.db.ExecContext(ctx, `UPDATE outbox_jobs SET status=?,claimed_at=NULL,claimed_by='',last_error=?,available_at=?,updated_at=? WHERE id=? AND status='processing' AND claimed_by=?`, status, message, formatTime(retryAt), formatTime(now), job.ID, workerID)
	if err != nil {
		return fmt.Errorf("fail job: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read fail count: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.FailJob", "job claim is no longer owned")
	}
	return nil
}

func (s *Store) FindJob(ctx context.Context, id string) (domain.Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,kind,aggregate_id,payload,status,attempts,max_attempts,available_at,claimed_at,claimed_by,last_error,created_at,updated_at FROM outbox_jobs WHERE id=?`, id)
	return scanJob(row)
}

type IdempotencyRecord struct {
	Scope, Key, RequestHash string
	ResponseStatus          int
	ResponseBody            string
	CreatedAt, ExpiresAt    time.Time
}

func (s *Store) ReserveIdempotency(ctx context.Context, record IdempotencyRecord) (IdempotencyRecord, bool, error) {
	_, err := s.db.ExecContext(ctx, `INSERT INTO idempotency_keys(scope,key,request_hash,created_at,expires_at) VALUES(?,?,?,?,?)`, record.Scope, record.Key, record.RequestHash, formatTime(record.CreatedAt), formatTime(record.ExpiresAt))
	if err == nil {
		return record, true, nil
	}
	if !isUnique(err) {
		return IdempotencyRecord{}, false, fmt.Errorf("reserve idempotency key: %w", err)
	}
	var existing IdempotencyRecord
	var created, expires string
	err = s.db.QueryRowContext(ctx, `SELECT scope,key,request_hash,COALESCE(response_status,0),COALESCE(response_body,''),created_at,expires_at FROM idempotency_keys WHERE scope=? AND key=?`, record.Scope, record.Key).
		Scan(&existing.Scope, &existing.Key, &existing.RequestHash, &existing.ResponseStatus, &existing.ResponseBody, &created, &expires)
	if err != nil {
		return IdempotencyRecord{}, false, fmt.Errorf("read idempotency record: %w", err)
	}
	existing.CreatedAt, err = parseTime(created)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	existing.ExpiresAt, err = parseTime(expires)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	if existing.RequestHash != record.RequestHash {
		return IdempotencyRecord{}, false, apperr.Conflict("store.ReserveIdempotency", "idempotency key was reused with another request")
	}
	return existing, false, nil
}

func (s *Store) CompleteIdempotency(ctx context.Context, scope, key string, status int, body string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE idempotency_keys SET response_status=?,response_body=? WHERE scope=? AND key=? AND response_status IS NULL`, status, body, scope, key)
	if err != nil {
		return fmt.Errorf("complete idempotency record: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read idempotency completion: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.CompleteIdempotency", "idempotency response already completed")
	}
	return nil
}
