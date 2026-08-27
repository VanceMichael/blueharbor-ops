package domain

import "time"

type User struct {
	ID           string
	Email        string
	PasswordHash string
	Role         Role
	Disabled     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Session struct {
	ID        string
	UserID    string
	TokenHash string
	ExpiresAt time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
}

type Zone struct {
	ID           string
	Name         string
	CoastlineKM  float64
	Timezone     string
	ResponseTier int
	Version      int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Survey struct {
	ID          string
	ZoneID      string
	InspectorID string
	ObservedAt  time.Time
	Severity    int
	Category    string
	Summary     string
	CreatedAt   time.Time
}

type Incident struct {
	ID          string
	ZoneID      string
	SurveyID    string
	Status      IncidentStatus
	Severity    int
	Title       string
	Description string
	Version     int
	OpenedAt    time.Time
	ResolvedAt  *time.Time
	ClosedAt    *time.Time
	UpdatedAt   time.Time
}

type ResponsePlan struct {
	ID          string
	IncidentID  string
	Coordinator string
	Status      PlanStatus
	Objective   string
	StartsAt    time.Time
	EndsAt      time.Time
	Version     int
	ApprovedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Asset struct {
	ID        string
	Name      string
	Kind      string
	Capacity  int
	Active    bool
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Mission struct {
	ID         string
	PlanID     string
	AssetID    string
	OperatorID string
	Status     MissionStatus
	StartsAt   time.Time
	EndsAt     time.Time
	Version    int
	Notes      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type Evidence struct {
	ID          string
	MissionID   string
	SubmittedBy string
	Kind        string
	URI         string
	Checksum    string
	ObservedAt  time.Time
	CreatedAt   time.Time
}

type AuditEvent struct {
	ID         string
	ActorID    string
	Action     string
	ObjectType string
	ObjectID   string
	Result     string
	RequestID  string
	Metadata   string
	CreatedAt  time.Time
}

type Job struct {
	ID          string
	Kind        string
	AggregateID string
	Payload     string
	Status      string
	Attempts    int
	MaxAttempts int
	AvailableAt time.Time
	ClaimedAt   *time.Time
	ClaimedBy   string
	LastError   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Page struct {
	Limit  int
	Offset int
	Sort   string
}

func (p Page) Normalize() Page {
	if p.Limit <= 0 {
		p.Limit = 20
	}
	if p.Limit > 100 {
		p.Limit = 100
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	if p.Sort != "oldest" {
		p.Sort = "newest"
	}
	return p
}
