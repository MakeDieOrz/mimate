package publisher

import (
	"context"
	"time"
)

// Event represents a read-only vehicle or system event emitted by MiMate.
type Event struct {
	Type      string                 `json:"type"`
	VehicleID int64                  `json:"vehicle_id,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
	Payload   map[string]interface{} `json:"payload"`
}

// Publisher dispatches read-only events to optional downstream channels.
type Publisher interface {
	Publish(ctx context.Context, evt Event) error
}
