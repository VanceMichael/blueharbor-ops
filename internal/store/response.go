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

func (s *Store) CreateZone(ctx context.Context, zone domain.Zone) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO zones(id,name,coastline_km,timezone,response_tier,version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		zone.ID, zone.Name, zone.CoastlineKM, zone.Timezone, zone.ResponseTier, zone.Version, formatTime(zone.CreatedAt), formatTime(zone.UpdatedAt))
	if err != nil {
		if isUnique(err) {
			return apperr.Wrap(apperr.ErrAlreadyExists, "store.CreateZone", "zone name exists", err)
		}
		return fmt.Errorf("create zone: %w", err)
	}
	return nil
}

func (s *Store) FindZone(ctx context.Context, id string) (domain.Zone, error) {
	var zone domain.Zone
	var created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT id,name,coastline_km,timezone,response_tier,version,created_at,updated_at FROM zones WHERE id=?`, id).
		Scan(&zone.ID, &zone.Name, &zone.CoastlineKM, &zone.Timezone, &zone.ResponseTier, &zone.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Zone{}, apperr.NotFound("store.FindZone", "zone not found")
	}
	if err != nil {
		return domain.Zone{}, fmt.Errorf("find zone: %w", err)
	}
	zone.CreatedAt, err = parseTime(created)
	if err != nil {
		return domain.Zone{}, err
	}
	zone.UpdatedAt, err = parseTime(updated)
	return zone, err
}

func insertSurvey(ctx context.Context, tx *sql.Tx, survey domain.Survey) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO surveys(id,zone_id,inspector_id,observed_at,severity,category,summary,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		survey.ID, survey.ZoneID, survey.InspectorID, formatTime(survey.ObservedAt), survey.Severity, survey.Category, survey.Summary, formatTime(survey.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert survey: %w", err)
	}
	return nil
}

func insertIncident(ctx context.Context, tx *sql.Tx, incident domain.Incident) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO incidents(id,zone_id,survey_id,status,severity,title,description,version,opened_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		incident.ID, incident.ZoneID, incident.SurveyID, incident.Status, incident.Severity, incident.Title, incident.Description, incident.Version, formatTime(incident.OpenedAt), formatTime(incident.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert incident: %w", err)
	}
	return nil
}

func (s *Store) CreateSurveyAndIncident(ctx context.Context, survey domain.Survey, incident *domain.Incident, audit domain.AuditEvent, job *domain.Job) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if err := insertSurvey(ctx, tx, survey); err != nil {
			return err
		}
		if incident != nil {
			if err := insertIncident(ctx, tx, *incident); err != nil {
				return err
			}
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return err
		}
		if job != nil {
			if err := insertJob(ctx, tx, *job); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) FindIncident(ctx context.Context, id string) (domain.Incident, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,zone_id,survey_id,status,severity,title,description,version,opened_at,resolved_at,closed_at,updated_at FROM incidents WHERE id=?`, id)
	return scanIncident(row)
}

func scanIncident(row rowScanner) (domain.Incident, error) {
	var i domain.Incident
	var opened, updated string
	var resolved, closed sql.NullString
	if err := row.Scan(&i.ID, &i.ZoneID, &i.SurveyID, &i.Status, &i.Severity, &i.Title, &i.Description, &i.Version, &opened, &resolved, &closed, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Incident{}, apperr.NotFound("store.scanIncident", "incident not found")
		}
		return domain.Incident{}, fmt.Errorf("scan incident: %w", err)
	}
	var err error
	if i.OpenedAt, err = parseTime(opened); err != nil {
		return domain.Incident{}, err
	}
	if i.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Incident{}, err
	}
	if i.ResolvedAt, err = nullableTime(resolved); err != nil {
		return domain.Incident{}, err
	}
	if i.ClosedAt, err = nullableTime(closed); err != nil {
		return domain.Incident{}, err
	}
	return i, nil
}

func (s *Store) UpdateIncidentStatus(ctx context.Context, id string, from, to domain.IncidentStatus, version int, at time.Time) error {
	resolved := any(nil)
	closed := any(nil)
	if to == domain.IncidentResolved {
		resolved = formatTime(at)
	}
	if to == domain.IncidentClosed {
		closed = formatTime(at)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE incidents SET status=?,version=version+1,resolved_at=COALESCE(?,resolved_at),closed_at=COALESCE(?,closed_at),updated_at=? WHERE id=? AND status=? AND version=?`,
		to, resolved, closed, formatTime(at), id, from, version)
	if err != nil {
		return fmt.Errorf("update incident status: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read incident update count: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.UpdateIncidentStatus", "incident was concurrently changed")
	}
	return nil
}

func (s *Store) ListIncidents(ctx context.Context, status domain.IncidentStatus, zoneID string, page domain.Page) ([]domain.Incident, error) {
	page = page.Normalize()
	order := "DESC"
	if page.Sort == "oldest" {
		order = "ASC"
	}
	query := `SELECT id,zone_id,survey_id,status,severity,title,description,version,opened_at,resolved_at,closed_at,updated_at FROM incidents WHERE (?='' OR status=?) AND (?='' OR zone_id=?) ORDER BY updated_at ` + order + `, id ` + order + ` LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, query, status, status, zoneID, zoneID, page.Limit, page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list incidents: %w", err)
	}
	defer rows.Close()
	items := make([]domain.Incident, 0, page.Limit)
	for rows.Next() {
		item, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incidents: %w", err)
	}
	return items, nil
}

func (s *Store) CreatePlan(ctx context.Context, plan domain.ResponsePlan, audit domain.AuditEvent) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		var status domain.IncidentStatus
		if err := tx.QueryRowContext(ctx, `SELECT status FROM incidents WHERE id=?`, plan.IncidentID).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return apperr.NotFound("store.CreatePlan", "incident not found")
			}
			return fmt.Errorf("read incident for plan: %w", err)
		}
		if status != domain.IncidentTriaged {
			return apperr.Conflict("store.CreatePlan", "incident must be triaged")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO response_plans(id,incident_id,coordinator_id,status,objective,starts_at,ends_at,version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			plan.ID, plan.IncidentID, plan.Coordinator, plan.Status, plan.Objective, formatTime(plan.StartsAt), formatTime(plan.EndsAt), plan.Version, formatTime(plan.CreatedAt), formatTime(plan.UpdatedAt))
		if err != nil {
			if isUnique(err) {
				return apperr.Conflict("store.CreatePlan", "incident already has an open plan")
			}
			return fmt.Errorf("insert response plan: %w", err)
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return err
		}
		return nil
	})
}

func (s *Store) FindPlan(ctx context.Context, id string) (domain.ResponsePlan, error) {
	var p domain.ResponsePlan
	var starts, ends, created, updated string
	var approved sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id,incident_id,coordinator_id,status,objective,starts_at,ends_at,version,approved_at,created_at,updated_at FROM response_plans WHERE id=?`, id).
		Scan(&p.ID, &p.IncidentID, &p.Coordinator, &p.Status, &p.Objective, &starts, &ends, &p.Version, &approved, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ResponsePlan{}, apperr.NotFound("store.FindPlan", "plan not found")
	}
	if err != nil {
		return domain.ResponsePlan{}, fmt.Errorf("find plan: %w", err)
	}
	if p.StartsAt, err = parseTime(starts); err != nil {
		return domain.ResponsePlan{}, err
	}
	if p.EndsAt, err = parseTime(ends); err != nil {
		return domain.ResponsePlan{}, err
	}
	if p.CreatedAt, err = parseTime(created); err != nil {
		return domain.ResponsePlan{}, err
	}
	if p.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.ResponsePlan{}, err
	}
	if p.ApprovedAt, err = nullableTime(approved); err != nil {
		return domain.ResponsePlan{}, err
	}
	return p, nil
}

func (s *Store) CreateAsset(ctx context.Context, asset domain.Asset) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO assets(id,name,kind,capacity,active,version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, asset.ID, asset.Name, asset.Kind, asset.Capacity, asset.Active, asset.Version, formatTime(asset.CreatedAt), formatTime(asset.UpdatedAt))
	if err != nil {
		if isUnique(err) {
			return apperr.Wrap(apperr.ErrAlreadyExists, "store.CreateAsset", "asset name exists", err)
		}
		return fmt.Errorf("create asset: %w", err)
	}
	return nil
}

func (s *Store) ApprovePlanHeader(ctx context.Context, plan domain.ResponsePlan) error {
	result, err := s.db.ExecContext(ctx, `UPDATE response_plans SET status='approved',approved_at=?,version=version+1,updated_at=? WHERE id=? AND status='draft' AND version=?`, formatTime(plan.UpdatedAt), formatTime(plan.UpdatedAt), plan.ID, plan.Version)
	if err != nil {
		return fmt.Errorf("approve plan header: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read plan header update: %w", err)
	}
	if n != 1 {
		return apperr.Conflict("store.ApprovePlanHeader", "plan was concurrently changed")
	}
	return nil
}

func (s *Store) CreateMissionsAndArtifacts(ctx context.Context, plan domain.ResponsePlan, missions []domain.Mission, audit domain.AuditEvent, jobs []domain.Job) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		for _, mission := range missions {
			var conflicts int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM missions WHERE asset_id=? AND status NOT IN ('completed','failed') AND starts_at < ? AND ends_at > ?`, mission.AssetID, formatTime(mission.EndsAt), formatTime(mission.StartsAt)).Scan(&conflicts); err != nil {
				return fmt.Errorf("check asset window: %w", err)
			}
			if conflicts > 0 {
				return apperr.Conflict("store.CreateMissionsAndArtifacts", "asset is already allocated in the requested window")
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO missions(id,plan_id,asset_id,operator_id,status,starts_at,ends_at,version,notes,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
				mission.ID, mission.PlanID, mission.AssetID, mission.OperatorID, mission.Status, formatTime(mission.StartsAt), formatTime(mission.EndsAt), mission.Version, mission.Notes, formatTime(mission.CreatedAt), formatTime(mission.UpdatedAt)); err != nil {
				return fmt.Errorf("insert mission: %w", err)
			}
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return err
		}
		for _, job := range jobs {
			if err := insertJob(ctx, tx, job); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ApprovePlanAndCreateMissions(ctx context.Context, plan domain.ResponsePlan, missions []domain.Mission, audit domain.AuditEvent, jobs []domain.Job) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE response_plans SET status='approved',approved_at=?,version=version+1,updated_at=? WHERE id=? AND status='draft' AND version=?`, formatTime(plan.UpdatedAt), formatTime(plan.UpdatedAt), plan.ID, plan.Version)
		if err != nil {
			return fmt.Errorf("approve plan: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("read plan update: %w", err)
		}
		if n != 1 {
			return apperr.Conflict("store.ApprovePlanAndCreateMissions", "plan was concurrently changed")
		}
		for _, mission := range missions {
			var conflicts int
			err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM missions WHERE asset_id=? AND status NOT IN ('completed','failed') AND starts_at < ? AND ends_at > ?`, mission.AssetID, formatTime(mission.EndsAt), formatTime(mission.StartsAt)).Scan(&conflicts)
			if err != nil {
				return fmt.Errorf("check asset window: %w", err)
			}
			if conflicts > 0 {
				return apperr.Conflict("store.ApprovePlanAndCreateMissions", "asset is already allocated in the requested window")
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO missions(id,plan_id,asset_id,operator_id,status,starts_at,ends_at,version,notes,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
				mission.ID, mission.PlanID, mission.AssetID, mission.OperatorID, mission.Status, formatTime(mission.StartsAt), formatTime(mission.EndsAt), mission.Version, mission.Notes, formatTime(mission.CreatedAt), formatTime(mission.UpdatedAt))
			if err != nil {
				return fmt.Errorf("insert mission: %w", err)
			}
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return err
		}
		for _, job := range jobs {
			if err := insertJob(ctx, tx, job); err != nil {
				return err
			}
		}
		return nil
	})
}
