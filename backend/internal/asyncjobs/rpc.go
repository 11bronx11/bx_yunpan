package asyncjobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type RPCWorker struct {
	Committer *Committer
	AI        pbv2.AICommandServiceClient
}

func (w *RPCWorker) Lookup(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, bool, error) {
	if t.Kind != asynccontrol.CoreRetireTask {
		return asynccontrol.Completion{}, false, asynccontrol.ErrInvalid
	}
	return w.Committer.Lookup(ctx, t)
}

func (w *RPCWorker) Execute(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, *time.Time, error) {
	var in aiprotocol.Retirement
	digest, _, err := asynccontrol.Digest(t.Input)
	if err != nil || digest != t.InputDigest || t.Kind != asynccontrol.CoreRetireTask ||
		json.Unmarshal(t.Input, &in) != nil || in.EventID == uuid.Nil || in.Tombstone.Validate() != nil {
		return asynccontrol.Completion{}, nil, asynccontrol.ErrInvalid
	}
	deadline := t.Deadline
	if t.LeaseUntil != nil && t.LeaseUntil.Before(deadline) {
		deadline = *t.LeaseUntil
	}
	call, cancel := context.WithDeadline(ctx, deadline)
	response, err := w.AI.RetireObject(call, &pbv2.RetireObjectRequest{EventId: in.EventID.String(), ObjectId: in.ObjectID.String(),
		ContentGeneration: in.ContentGeneration, LifecycleRevision: in.LifecycleRevision})
	cancel()
	if err != nil {
		switch status.Code(err) {
		case codes.AlreadyExists:
			err = asynccontrol.ErrConflict
		case codes.InvalidArgument, codes.PermissionDenied, codes.Unauthenticated, codes.Unimplemented:
			err = asynccontrol.ErrInvalid
		default:
			err = errors.New("AI retirement RPC " + status.Code(err).String())
		}
		return asynccontrol.Completion{}, nil, err
	}
	switch response.GetDisposition() {
	case "retired", "already_retired", "superseded":
	default:
		return asynccontrol.Completion{}, nil, asynccontrol.ErrConflict
	}
	bounded, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finish()
	result := coreCompletion(t, asynccontrol.Succeeded)
	err = w.Committer.Business.WithContext(bounded).Transaction(func(tx *gorm.DB) error {
		if err := dblock.Transaction(tx, "core-rpc-receipt:"+t.SemanticKey); err != nil {
			return err
		}
		var previous receipt
		q := tx.Where("semantic_key=?", t.SemanticKey).Find(&previous)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 0 {
			if previous.InputDigest != digest || previous.ResultID != t.ReceiptID() || previous.EffectKind != t.Kind {
				return asynccontrol.ErrConflict
			}
			return nil
		}
		return tx.Exec(`INSERT INTO async_commit_receipts(result_id,task_id,semantic_key,input_digest,result_digest,effect_kind,outcome)
 VALUES(?,?,?,?,?,?,?)`, t.ReceiptID(), t.ID, t.SemanticKey, digest, aiprotocol.HashJSON(response.GetDisposition()), t.Kind, result.Outcome).Error
	})
	return result, nil, err
}
