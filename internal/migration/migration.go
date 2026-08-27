package migration

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

type Migration struct {
	Version int
	Name    string
	SQL     string
}

type Runner struct{ migrations []Migration }

func New() *Runner {
	return &Runner{migrations: []Migration{
		{Version: 1, Name: "identity_and_geography", SQL: migrationOne},
		{Version: 2, Name: "response_workflow", SQL: migrationTwo},
		{Version: 3, Name: "reliability_and_audit", SQL: migrationThree},
	}}
}

func (r *Runner) Apply(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create migration ledger: %w", err)
	}
	migrations := append([]Migration(nil), r.migrations...)
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	for _, m := range migrations {
		if err := r.applyOne(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) applyOne(ctx context.Context, db *sql.DB, m Migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %d: %w", m.Version, err)
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRowContext(ctx, `SELECT name FROM schema_migrations WHERE version = ?`, m.Version).Scan(&name)
	if err == nil {
		if name != m.Name {
			return fmt.Errorf("migration %d name mismatch: database=%q code=%q", m.Version, name, m.Name)
		}
		return tx.Commit()
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("read migration %d: %w", m.Version, err)
	}
	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return fmt.Errorf("apply migration %d %s: %w", m.Version, m.Name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, name, applied_at) VALUES(?,?,?)`, m.Version, m.Name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("record migration %d: %w", m.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %d: %w", m.Version, err)
	}
	return nil
}

const migrationOne = `
CREATE TABLE users (
 id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
 role TEXT NOT NULL CHECK(role IN ('coordinator','inspector','operator')),
 disabled INTEGER NOT NULL DEFAULT 0 CHECK(disabled IN (0,1)),
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX users_role_active_idx ON users(role, disabled);
CREATE TABLE sessions (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 token_hash TEXT NOT NULL UNIQUE, expires_at TEXT NOT NULL, revoked_at TEXT,
 created_at TEXT NOT NULL
);
CREATE INDEX sessions_user_active_idx ON sessions(user_id, revoked_at, expires_at);
CREATE TABLE zones (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, coastline_km REAL NOT NULL CHECK(coastline_km > 0),
 timezone TEXT NOT NULL, response_tier INTEGER NOT NULL CHECK(response_tier BETWEEN 1 AND 5),
 version INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
`

const migrationTwo = `
CREATE TABLE surveys (
 id TEXT PRIMARY KEY, zone_id TEXT NOT NULL REFERENCES zones(id), inspector_id TEXT NOT NULL REFERENCES users(id),
 observed_at TEXT NOT NULL, severity INTEGER NOT NULL CHECK(severity BETWEEN 1 AND 5),
 category TEXT NOT NULL, summary TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX surveys_zone_time_idx ON surveys(zone_id, observed_at DESC);
CREATE TABLE incidents (
 id TEXT PRIMARY KEY, zone_id TEXT NOT NULL REFERENCES zones(id), survey_id TEXT NOT NULL UNIQUE REFERENCES surveys(id),
 status TEXT NOT NULL, severity INTEGER NOT NULL CHECK(severity BETWEEN 1 AND 5),
 title TEXT NOT NULL, description TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1,
 opened_at TEXT NOT NULL, resolved_at TEXT, closed_at TEXT, updated_at TEXT NOT NULL
);
CREATE INDEX incidents_status_zone_idx ON incidents(status, zone_id, updated_at DESC);
CREATE TABLE response_plans (
 id TEXT PRIMARY KEY, incident_id TEXT NOT NULL REFERENCES incidents(id), coordinator_id TEXT NOT NULL REFERENCES users(id),
 status TEXT NOT NULL, objective TEXT NOT NULL, starts_at TEXT NOT NULL, ends_at TEXT NOT NULL,
 version INTEGER NOT NULL DEFAULT 1, approved_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 CHECK(ends_at > starts_at)
);
CREATE UNIQUE INDEX one_open_plan_per_incident ON response_plans(incident_id) WHERE status IN ('draft','approved','dispatched');
CREATE TABLE assets (
 id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, kind TEXT NOT NULL,
 capacity INTEGER NOT NULL CHECK(capacity > 0), active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
 version INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE missions (
 id TEXT PRIMARY KEY, plan_id TEXT NOT NULL REFERENCES response_plans(id), asset_id TEXT NOT NULL REFERENCES assets(id),
 operator_id TEXT NOT NULL REFERENCES users(id), status TEXT NOT NULL,
 starts_at TEXT NOT NULL, ends_at TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1,
 notes TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 CHECK(ends_at > starts_at)
);
CREATE INDEX missions_asset_window_idx ON missions(asset_id, starts_at, ends_at);
CREATE INDEX missions_operator_status_idx ON missions(operator_id, status, starts_at);
CREATE TABLE evidence (
 id TEXT PRIMARY KEY, mission_id TEXT NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 submitted_by TEXT NOT NULL REFERENCES users(id), kind TEXT NOT NULL, uri TEXT NOT NULL,
 checksum TEXT NOT NULL, observed_at TEXT NOT NULL, created_at TEXT NOT NULL,
 UNIQUE(mission_id, checksum)
);
CREATE INDEX evidence_mission_time_idx ON evidence(mission_id, observed_at);
`

const migrationThree = `
CREATE TABLE idempotency_keys (
 scope TEXT NOT NULL, key TEXT NOT NULL, request_hash TEXT NOT NULL,
 response_status INTEGER, response_body TEXT, created_at TEXT NOT NULL, expires_at TEXT NOT NULL,
 PRIMARY KEY(scope, key)
);
CREATE INDEX idempotency_expiry_idx ON idempotency_keys(expires_at);
CREATE TABLE outbox_jobs (
 id TEXT PRIMARY KEY, kind TEXT NOT NULL, aggregate_id TEXT NOT NULL, payload TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('pending','processing','retry','done','failed')),
 attempts INTEGER NOT NULL DEFAULT 0, max_attempts INTEGER NOT NULL,
 available_at TEXT NOT NULL, claimed_at TEXT, claimed_by TEXT NOT NULL DEFAULT '',
 last_error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX outbox_claim_idx ON outbox_jobs(status, available_at, attempts);
CREATE TABLE audit_events (
 id TEXT PRIMARY KEY, actor_id TEXT NOT NULL, action TEXT NOT NULL, object_type TEXT NOT NULL,
 object_id TEXT NOT NULL, result TEXT NOT NULL, request_id TEXT NOT NULL,
 metadata TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX audit_object_idx ON audit_events(object_type, object_id, created_at);
CREATE INDEX audit_request_idx ON audit_events(request_id);
`
