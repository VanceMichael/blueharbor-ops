package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

type Writer interface {
	WriteAudit(context.Context, domain.AuditEvent) error
}

type Recorder struct{ writer Writer }

func New(writer Writer) *Recorder { return &Recorder{writer: writer} }

type Entry struct {
	ActorID    string
	Action     string
	ObjectType string
	ObjectID   string
	Result     string
	RequestID  string
	Metadata   map[string]any
}

func (r *Recorder) Record(ctx context.Context, eventID string, entry Entry) error {
	payload, err := json.Marshal(entry.Metadata)
	if err != nil {
		return fmt.Errorf("encode audit metadata: %w", err)
	}
	event := domain.AuditEvent{
		ID: eventID, ActorID: entry.ActorID, Action: entry.Action,
		ObjectType: entry.ObjectType, ObjectID: entry.ObjectID,
		Result: entry.Result, RequestID: entry.RequestID, Metadata: string(payload),
	}
	if err := r.writer.WriteAudit(ctx, event); err != nil {
		return fmt.Errorf("persist audit event: %w", err)
	}
	return nil
}
