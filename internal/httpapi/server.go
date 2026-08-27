package httpapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/auth"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/idempotency"
	"github.com/VanceMichael/blueharbor-ops/internal/middleware"
	"github.com/VanceMichael/blueharbor-ops/internal/service"
)

type Readiness interface{ Ready(context.Context) error }

type Server struct {
	auth        *auth.Service
	operations  *service.Service
	idempotency *idempotency.Service
	ready       Readiness
	logger      *slog.Logger
	mux         *http.ServeMux
}

func New(authService *auth.Service, operations *service.Service, idempotencyService *idempotency.Service, ready Readiness, logger *slog.Logger) *Server {
	s := &Server{auth: authService, operations: operations, idempotency: idempotencyService, ready: ready, logger: logger, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return middleware.Chain(s.mux,
		middleware.RequestIDMiddleware,
		func(next http.Handler) http.Handler { return middleware.AccessLog(s.logger, next) },
		func(next http.Handler) http.Handler { return middleware.Recover(s.logger, next) },
	)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.health)
	s.mux.HandleFunc("GET /readyz", s.readiness)
	s.mux.HandleFunc("POST /api/v1/login", s.login)
	s.mux.Handle("POST /api/v1/logout", s.requireAuth(http.HandlerFunc(s.logout)))
	s.mux.Handle("POST /api/v1/surveys", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.recordSurvey))))
	s.mux.Handle("GET /api/v1/incidents", s.requireAuth(http.HandlerFunc(s.listIncidents)))
	s.mux.Handle("PATCH /api/v1/incidents/{id}/status", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.transitionIncident))))
	s.mux.Handle("POST /api/v1/plans", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.createPlan))))
	s.mux.Handle("POST /api/v1/plans/{id}/approve", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.approvePlan))))
	s.mux.Handle("GET /api/v1/missions", s.requireAuth(http.HandlerFunc(s.listMissions)))
	s.mux.Handle("PATCH /api/v1/missions/{id}/status", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.transitionMission))))
	s.mux.Handle("POST /api/v1/missions/{id}/complete", s.requireAuth(s.requireIdempotency(http.HandlerFunc(s.completeMission))))
}

type responseCapture struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newResponseCapture() *responseCapture {
	return &responseCapture{header: make(http.Header), status: http.StatusOK}
}

func (w *responseCapture) Header() http.Header { return w.header }
func (w *responseCapture) WriteHeader(status int) {
	if w.status == http.StatusOK {
		w.status = status
	}
}
func (w *responseCapture) Write(body []byte) (int, error) { return w.body.Write(body) }

func (s *Server) requireIdempotency(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, err := actor(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		scope, err := idempotency.Scope(a.UserID, r.Method, r.URL.Path)
		if err != nil {
			writeError(w, r, err)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil || len(body) > 1<<20 {
			writeError(w, r, apperr.Invalid("httpapi.requireIdempotency", "request body exceeds one megabyte"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		reservation, err := s.idempotency.Reserve(r.Context(), scope, r.Header.Get("Idempotency-Key"), body)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if !reservation.Owned {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Idempotency-Replayed", "true")
			w.WriteHeader(reservation.ReplayStatus)
			_, _ = io.WriteString(w, reservation.ReplayBody)
			return
		}
		capture := newResponseCapture()
		next.ServeHTTP(capture, r)
		if err := s.idempotency.CompleteAsync(r.Context(), reservation, capture.status, capture.body.Bytes(), func(err error) {
			s.logger.Error("idempotency completion failed", "scope", reservation.Scope, "key", reservation.Key, "error", err)
		}); err != nil {
			writeError(w, r, err)
			return
		}
		for key, values := range capture.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(capture.status)
		_, _ = w.Write(capture.body.Bytes())
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "alive"})
}

func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.ready.Ready(ctx); err != nil {
		writeError(w, r, apperr.Wrap(apperr.ErrUnavailable, "httpapi.readiness", "database unavailable", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	result, err := s.auth.Login(r.Context(), input.Email, input.Password)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.Logout(r.Context(), bearerToken(r)); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := s.auth.Authenticate(r.Context(), bearerToken(r))
		if err != nil {
			writeError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(middleware.WithActor(r.Context(), actor)))
	})
}

func bearerToken(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(value) < 8 || !strings.EqualFold(value[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(value[7:])
}

func actor(r *http.Request) (domain.Actor, error) {
	value, ok := middleware.Actor(r.Context())
	if !ok {
		return domain.Actor{}, apperr.Wrap(apperr.ErrUnauthorized, "httpapi.actor", "missing actor", nil)
	}
	return value, nil
}

func (s *Server) recordSurvey(w http.ResponseWriter, r *http.Request) {
	var input service.SurveyInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	a, err := actor(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	result, err := s.operations.RecordSurvey(r.Context(), a, middleware.RequestID(r.Context()), input)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	a, _ := actor(r)
	page, err := parsePage(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items, err := s.operations.ListIncidents(r.Context(), a, domain.IncidentStatus(r.URL.Query().Get("status")), r.URL.Query().Get("zone_id"), page)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": page.Normalize().Limit, "offset": page.Normalize().Offset})
}

func (s *Server) transitionIncident(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status  domain.IncidentStatus `json:"status"`
		Version int                   `json:"version"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	a, _ := actor(r)
	item, err := s.operations.TransitionIncident(r.Context(), a, r.PathValue("id"), input.Version, input.Status)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) createPlan(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IncidentID string    `json:"incident_id"`
		Objective  string    `json:"objective"`
		StartsAt   time.Time `json:"starts_at"`
		EndsAt     time.Time `json:"ends_at"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	a, _ := actor(r)
	item, err := s.operations.CreatePlan(r.Context(), a, middleware.RequestID(r.Context()), service.PlanInput{IncidentID: input.IncidentID, Objective: input.Objective, StartsAt: input.StartsAt, EndsAt: input.EndsAt})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) approvePlan(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Version     int `json:"version"`
		Assignments []struct {
			AssetID    string    `json:"asset_id"`
			OperatorID string    `json:"operator_id"`
			Notes      string    `json:"notes"`
			StartsAt   time.Time `json:"starts_at"`
			EndsAt     time.Time `json:"ends_at"`
		} `json:"assignments"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	assignments := make([]service.MissionAssignment, 0, len(input.Assignments))
	for _, value := range input.Assignments {
		assignments = append(assignments, service.MissionAssignment{AssetID: value.AssetID, OperatorID: value.OperatorID, Notes: value.Notes, StartsAt: value.StartsAt, EndsAt: value.EndsAt})
	}
	a, _ := actor(r)
	items, err := s.operations.ApprovePlan(r.Context(), a, middleware.RequestID(r.Context()), r.PathValue("id"), input.Version, assignments)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"missions": items})
}

func (s *Server) listMissions(w http.ResponseWriter, r *http.Request) {
	page, err := parsePage(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	a, _ := actor(r)
	items, err := s.operations.ListMissions(r.Context(), a, domain.MissionStatus(r.URL.Query().Get("status")), page)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) transitionMission(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status  domain.MissionStatus `json:"status"`
		Version int                  `json:"version"`
		Notes   string               `json:"notes"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	a, _ := actor(r)
	item, err := s.operations.TransitionMission(r.Context(), a, r.PathValue("id"), input.Version, input.Status, input.Notes)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) completeMission(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Version  int                     `json:"version"`
		Evidence []service.EvidenceInput `json:"evidence"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, r, err)
		return
	}
	a, _ := actor(r)
	item, err := s.operations.CompleteMission(r.Context(), a, middleware.RequestID(r.Context()), r.PathValue("id"), input.Version, input.Evidence)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func parsePage(r *http.Request) (domain.Page, error) {
	page := domain.Page{Limit: 20, Sort: r.URL.Query().Get("sort")}
	var err error
	if value := r.URL.Query().Get("limit"); value != "" {
		page.Limit, err = strconv.Atoi(value)
		if err != nil {
			return domain.Page{}, apperr.Invalid("httpapi.parsePage", "limit must be an integer")
		}
	}
	if value := r.URL.Query().Get("offset"); value != "" {
		page.Offset, err = strconv.Atoi(value)
		if err != nil {
			return domain.Page{}, apperr.Invalid("httpapi.parsePage", "offset must be an integer")
		}
	}
	if page.Limit < 1 || page.Limit > 100 || page.Offset < 0 {
		return domain.Page{}, apperr.Invalid("httpapi.parsePage", "pagination is out of range")
	}
	return page, nil
}
