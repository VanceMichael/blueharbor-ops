package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

type NotificationHandler struct{ logger *slog.Logger }

type deliveryContextMarker struct{}

func detachedDeliveryContext(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), deliveryContextMarker{}, true)
}

func NewNotificationHandler(logger *slog.Logger) *NotificationHandler {
	return &NotificationHandler{logger: logger}
}

func (h *NotificationHandler) Handle(ctx context.Context, job domain.Job) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
		return fmt.Errorf("decode notification payload: %w", err)
	}
	h.logger.InfoContext(ctx, "business notification delivered", "kind", job.Kind, "aggregate_id", job.AggregateID, "payload", payload)
	return nil
}

type CompositeHandler struct{ handlers []Handler }

func NewCompositeHandler(handlers ...Handler) *CompositeHandler {
	return &CompositeHandler{handlers: handlers}
}

func (h *CompositeHandler) Handle(ctx context.Context, job domain.Job) error {
	for index, handler := range h.handlers {
		if err := handler.Handle(ctx, job); err != nil {
			return fmt.Errorf("handler %d: %w", index, err)
		}
	}
	return nil
}
