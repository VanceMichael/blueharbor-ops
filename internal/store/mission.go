package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func (s *Store) FindMission(ctx context.Context, id string) (domain.Mission, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,plan_id,asset_id,operator_id,status,starts_at,ends_at,version,notes,created_at,updated_at FROM missions WHERE id=?`, id)
	return scanMission(row)
}

func scanMission(row rowScanner) (domain.Mission, error) {
	var m domain.Mission
	var starts, ends, created, updated string
	if err := row.Scan(&m.ID, &m.PlanID, &m.AssetID, &m.OperatorID, &m.Status, &starts, &ends, &m.Version, &m.Notes, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Mission{}, apperr.NotFound("store.scanMission", "mission not found")
		}
		return domain.Mission{}, fmt.Errorf("scan mission: %w", err)
	}
	var err error
	if m.StartsAt, err = parseTime(starts); err != nil {
		return domain.Mission{}, err
	}
	if m.EndsAt, err = parseTime(ends); err != nil {
		return domain.Mission{}, err
	}
	if m.CreatedAt, err = parseTime(created); err != nil {
		return domain.Mission{}, err
	}
	if m.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Mission{}, err
	}
	return m, nil
}

func (s *Store) UpdateMissionStatus(ctx context.Context, id string, operatorID string, from, to domain.MissionStatus, version int, notes string, at time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE missions SET status=?,notes=?,version=version+1,updated_at=? WHERE id=? AND operator_id=? AND status=? AND version=?`,
		to, notes, formatTime(at), id, operatorID, from, version)
	if err != nil {
		return fmt.Errorf("update mission status: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read mission update: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.UpdateMissionStatus", "mission was concurrently changed or belongs to another operator")
	}
	return nil
}

func (s *Store) CompleteMissionWithEvidence(ctx context.Context, mission domain.Mission, evidence []domain.Evidence, audit domain.AuditEvent, job domain.Job) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE missions SET status='completed',version=version+1,updated_at=? WHERE id=? AND status='evidence_pending' AND version=?`, formatTime(mission.UpdatedAt), mission.ID, mission.Version)
		if err != nil {
			return fmt.Errorf("complete mission: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("read completion result: %w", err)
		}
		if n != 1 {
			return apperr.Conflict("store.CompleteMissionWithEvidence", "mission was concurrently changed")
		}
		if len(evidence) == 0 {
			return apperr.Invalid("store.CompleteMissionWithEvidence", "completion evidence is required")
		}
		for _, item := range evidence {
			_, err := tx.ExecContext(ctx, `INSERT INTO evidence(id,mission_id,submitted_by,kind,uri,checksum,observed_at,created_at) VALUES(?,?,?,?,?,?,?,?)`,
				item.ID, item.MissionID, item.SubmittedBy, item.Kind, item.URI, item.Checksum, formatTime(item.ObservedAt), formatTime(item.CreatedAt))
			if err != nil {
				return fmt.Errorf("insert evidence: %w", err)
			}
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return err
		}
		if err := insertJob(ctx, tx, job); err != nil {
			return err
		}
		var remaining int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM missions WHERE plan_id=? AND status <> 'completed'`, mission.PlanID).Scan(&remaining); err != nil {
			return fmt.Errorf("count remaining missions: %w", err)
		}
		if remaining == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE response_plans SET status='completed',version=version+1,updated_at=? WHERE id=? AND status IN ('approved','dispatched')`, formatTime(mission.UpdatedAt), mission.PlanID); err != nil {
				return fmt.Errorf("complete response plan: %w", err)
			}
		}
		return nil
	})
}

func (s *Store) ListMissions(ctx context.Context, operatorID string, status domain.MissionStatus, page domain.Page) ([]domain.Mission, error) {
	page = page.Normalize()
	rows, err := s.db.QueryContext(ctx, `SELECT id,plan_id,asset_id,operator_id,status,starts_at,ends_at,version,notes,created_at,updated_at FROM missions WHERE (?='' OR operator_id=?) AND (?='' OR status=?) ORDER BY starts_at ASC,id ASC LIMIT ? OFFSET ?`, operatorID, operatorID, status, status, page.Limit, page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list missions: %w", err)
	}
	defer rows.Close()
	items := make([]domain.Mission, 0, page.Limit)
	for rows.Next() {
		item, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate missions: %w", err)
	}
	return items, nil
}

func (s *Store) EvidenceForMission(ctx context.Context, missionID string) ([]domain.Evidence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,mission_id,submitted_by,kind,uri,checksum,observed_at,created_at FROM evidence WHERE mission_id=? ORDER BY observed_at,id`, missionID)
	if err != nil {
		return nil, fmt.Errorf("list evidence: %w", err)
	}
	defer rows.Close()
	var items []domain.Evidence
	for rows.Next() {
		var e domain.Evidence
		var observed, created string
		if err := rows.Scan(&e.ID, &e.MissionID, &e.SubmittedBy, &e.Kind, &e.URI, &e.Checksum, &observed, &created); err != nil {
			return nil, fmt.Errorf("scan evidence: %w", err)
		}
		if e.ObservedAt, err = parseTime(observed); err != nil {
			return nil, err
		}
		if e.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		items = append(items, e)
	}
	return items, rows.Err()
}
