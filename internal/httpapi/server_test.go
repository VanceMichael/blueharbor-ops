package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/auth"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/idempotency"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
	"github.com/VanceMichael/blueharbor-ops/internal/service"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

type apiFixture struct {
	handler http.Handler
	repo    *store.Store
	clock   *clock.Fixed
	zone    domain.Zone
}

func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "httpapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	clk := clock.NewFixed(time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC))
	ids := &identity.Sequence{}
	authService := auth.New(repo, ids, clk, 30*time.Minute)
	for _, user := range []struct {
		email string
		role  domain.Role
	}{
		{"coordinator@example.test", domain.RoleCoordinator},
		{"inspector@example.test", domain.RoleInspector},
		{"operator@example.test", domain.RoleOperator},
	} {
		if _, err := authService.CreateUser(context.Background(), user.email, "ValidPassword123!", user.role); err != nil {
			t.Fatal(err)
		}
	}
	zone := domain.Zone{ID: "zone-east", Name: "Eastern Bay", CoastlineKM: 36.5, Timezone: "Asia/Shanghai", ResponseTier: 3, Version: 1, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}
	if err := repo.CreateZone(context.Background(), zone); err != nil {
		t.Fatal(err)
	}
	operations := service.New(repo, ids, clk, 5)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idempotencyService := idempotency.New(repo, clk, time.Hour)
	return &apiFixture{handler: New(authService, operations, idempotencyService, repo, logger).Handler(), repo: repo, clock: clk, zone: zone}
}

func request(t *testing.T, handler http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost || method == http.MethodPatch {
		req.Header.Set("Idempotency-Key", "http-request-0001")
	}
	req.Header.Set("X-Request-ID", "http-test-request")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func login(t *testing.T, fixture *apiFixture, email string) string {
	t.Helper()
	response := request(t, fixture.handler, http.MethodPost, "/api/v1/login", "", map[string]string{
		"email": email, "password": "ValidPassword123!",
	})
	if response.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Token string `json:"token"`
		Actor struct {
			Role domain.Role `json:"role"`
		} `json:"actor"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Token == "" {
		t.Fatal("login returned an empty token")
	}
	return result.Token
}

func TestHealthAndReadiness(t *testing.T) {
	fixture := newAPIFixture(t)
	for _, endpoint := range []string{"/healthz", "/readyz"} {
		response := request(t, fixture.handler, http.MethodGet, endpoint, "", nil)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", endpoint, response.Code, response.Body.String())
		}
		if response.Header().Get("X-Request-ID") != "http-test-request" {
			t.Fatalf("%s omitted request id", endpoint)
		}
	}
}

func TestProtectedEndpointRequiresAuthentication(t *testing.T) {
	fixture := newAPIFixture(t)
	response := request(t, fixture.handler, http.MethodGet, "/api/v1/incidents", "", nil)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.Code != "unauthorized" || envelope.Error.RequestID != "http-test-request" {
		t.Fatalf("error envelope=%+v", envelope)
	}
}

func TestRoleAuthorizationIsEnforcedAtHTTPBoundary(t *testing.T) {
	fixture := newAPIFixture(t)
	token := login(t, fixture, "inspector@example.test")
	response := request(t, fixture.handler, http.MethodPost, "/api/v1/plans", token, map[string]any{
		"incident_id": "incident-any",
		"objective":   "protect a coastal habitat",
		"starts_at":   fixture.clock.Now().Add(time.Hour),
		"ends_at":     fixture.clock.Now().Add(2 * time.Hour),
	})
	if response.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSurveyCreatesIncidentThroughHTTP(t *testing.T) {
	fixture := newAPIFixture(t)
	token := login(t, fixture, "inspector@example.test")
	payload := map[string]any{
		"zone_id":     fixture.zone.ID,
		"observed_at": fixture.clock.Now(),
		"severity":    4,
		"category":    "oil sheen",
		"summary":     "surface contamination near a shellfish habitat",
	}
	response := request(t, fixture.handler, http.MethodPost, "/api/v1/surveys", token, payload)
	if response.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var result service.SurveyResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Survey.ID == "" || result.Incident == nil || result.Incident.Status != domain.IncidentReported {
		t.Fatalf("result=%+v", result)
	}
	replay := request(t, fixture.handler, http.MethodPost, "/api/v1/surveys", token, payload)
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotency-Replayed") != "true" || replay.Body.String() != response.Body.String() {
		t.Fatalf("replay status=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	var surveys int
	if err := fixture.repo.DB().QueryRow(`SELECT COUNT(1) FROM surveys`).Scan(&surveys); err != nil || surveys != 1 {
		t.Fatalf("survey count=%d err=%v", surveys, err)
	}
	coordinator := login(t, fixture, "coordinator@example.test")
	listed := request(t, fixture.handler, http.MethodGet, "/api/v1/incidents?limit=10&sort=newest", coordinator, nil)
	if listed.Code != http.StatusOK || !bytes.Contains(listed.Body.Bytes(), []byte(result.Incident.ID)) {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
}

func TestLogoutRevokesToken(t *testing.T) {
	fixture := newAPIFixture(t)
	token := login(t, fixture, "coordinator@example.test")
	logout := request(t, fixture.handler, http.MethodPost, "/api/v1/logout", token, nil)
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout status=%d body=%s", logout.Code, logout.Body.String())
	}
	reuse := request(t, fixture.handler, http.MethodGet, "/api/v1/incidents", token, nil)
	if reuse.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d body=%s", reuse.Code, reuse.Body.String())
	}
}

func TestExpiredTokenAndMalformedJSON(t *testing.T) {
	fixture := newAPIFixture(t)
	token := login(t, fixture, "operator@example.test")
	fixture.clock.Advance(31 * time.Minute)
	expired := request(t, fixture.handler, http.MethodGet, "/api/v1/missions", token, nil)
	if expired.Code != http.StatusUnauthorized {
		t.Fatalf("expired status=%d body=%s", expired.Code, expired.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/login", bytes.NewBufferString(`{"email":"inspector@example.test","password":"ValidPassword123!","unknown":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", "malformed-request")
	response := httptest.NewRecorder()
	fixture.handler.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestPaginationValidation(t *testing.T) {
	fixture := newAPIFixture(t)
	token := login(t, fixture, "operator@example.test")
	for _, query := range []string{"?limit=0", "?limit=101", "?offset=-1", "?limit=many"} {
		response := request(t, fixture.handler, http.MethodGet, "/api/v1/incidents"+query, token, nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("query=%s status=%d body=%s", query, response.Code, response.Body.String())
		}
	}
}
