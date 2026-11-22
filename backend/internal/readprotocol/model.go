// Package readprotocol contains transport-only cache evidence. Revisions are
// decimal strings all the way through JSON and Redis (including above 2^53).
package readprotocol

import (
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
)

const Event = "cache.projection.requested.v1"
const TaskKind = "cache.version.publish"
const Version = 1

type Scope struct {
	Type       string    `json:"type"`
	OwnerID    uuid.UUID `json:"owner_id"`
	ResourceID uuid.UUID `json:"resource_id"`
}

func (s Scope) Key() string { return s.Type + ":" + s.OwnerID.String() + ":" + s.ResourceID.String() }
func (s Scope) Valid() bool {
	if s.OwnerID == uuid.Nil || s.ResourceID == uuid.Nil {
		return false
	}
	switch s.Type {
	case "directory", "file", "tree", "shares", "media", "ai":
		return true
	}
	return false
}

type Evidence struct {
	Scope
	Revision         string     `json:"revision"`
	State            string     `json:"state"`
	ObservedAt       time.Time  `json:"observed_at"`
	ValidUntil       time.Time  `json:"valid_until"`
	BoundaryAt       *time.Time `json:"boundary_at,omitempty"`
	TemporalRevision string     `json:"temporal_revision,omitempty"`
	Identity         string     `json:"identity,omitempty"`
}
type Bundle struct {
	OperationID   uuid.UUID  `json:"operation_id"`
	Source        string     `json:"source"`
	Epoch         uuid.UUID  `json:"origin_epoch"`
	SchemaVersion int        `json:"schema_version"`
	Scopes        []Evidence `json:"affected_scopes"`
}

func Revision(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}
func Compare(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
func (b Bundle) Validate() error {
	if b.SchemaVersion != Version || b.OperationID == uuid.Nil || (b.Source != "core" && b.Source != "ai") || len(b.Scopes) == 0 || len(b.Scopes) > 100 {
		return errors.New("invalid cache evidence bundle")
	}
	for _, e := range b.Scopes {
		if (b.Source == "ai" && e.Type != "ai") || (b.Source == "core" && e.Type == "ai") {
			return errors.New("cache evidence source mismatch")
		}
		if (e.Type == "tree" || e.Type == "shares" || e.Type == "media" || e.Type == "ai") && e.OwnerID != e.ResourceID {
			return errors.New("cache scope identity mismatch")
		}
		if !e.Scope.Valid() || !Revision(e.Revision) || (e.State != "readable" && e.State != "deleted") || e.ObservedAt.IsZero() || !e.ValidUntil.After(e.ObservedAt) {
			return errors.New("invalid cache scope evidence")
		}
	}
	return nil
}
