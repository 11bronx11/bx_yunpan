package aisystem

import (
	"errors"

	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func resolveBuildInputs(db *gorm.DB, in *aiprotocol.Input) error {
	if in.Dependencies == nil {
		return nil
	}
	for _, dep := range []struct {
		task   *uuid.UUID
		output *uuid.UUID
		kind   string
	}{
		{in.Dependencies.Source, &in.SourceID, sourceKind},
		{in.Dependencies.Text, &in.ContentVersionID, textKind},
		{in.Dependencies.Vector, &in.EmbeddingSetID, vectorKind},
	} {
		if dep.task == nil {
			continue
		}
		var receipt Receipt
		err := db.Take(&receipt, "task_id=? AND object_id=? AND content_generation=? AND effect_kind=? AND outcome=?",
			*dep.task, in.Intent.ObjectID, in.Intent.ContentGeneration, dep.kind, asynccontrol.Succeeded).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return asynccontrol.ErrConflict
		}
		if err != nil {
			return err
		}
		ref, err := decode[aiprotocol.Published](receipt.PublishedRefs)
		if err != nil || ref.Validate() != nil || ref.ObjectID != in.Intent.ObjectID || ref.ContentGeneration != in.Intent.ContentGeneration || ref.OutputID == uuid.Nil {
			return asynccontrol.ErrConflict
		}
		*dep.output = ref.OutputID
		// Qdrant depends on the set and the exact text version the set used.
		if dep.kind == vectorKind && in.ContentVersionID == uuid.Nil {
			in.ContentVersionID = ref.ContentVersionID
		}
	}
	return nil
}
