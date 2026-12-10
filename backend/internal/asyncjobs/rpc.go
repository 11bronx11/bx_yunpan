package asyncjobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/ai/pbv2"
	"github.com/11bronx11/bx_yunpan/backend/internal/aiprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asyncprotocol"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dblock"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type RPCWorker struct {
	Committer *Committer
	AI        pbv2.AICommandServiceClient
	Index     func(context.Context, uuid.UUID, int64) error
}

func (w *RPCWorker) Lookup(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, bool, error) {
	if t.Kind != asynccontrol.CoreRetireTask && t.Kind != asynccontrol.CoreIndexTask {
		return asynccontrol.Completion{}, false, asynccontrol.ErrInvalid
	}
	return w.Committer.Lookup(ctx, t)
}

func (w *RPCWorker) Execute(ctx context.Context, t asynccontrol.Task) (asynccontrol.Completion, *time.Time, error) {
	digest, _, err := asynccontrol.Digest(t.Input)
	if err != nil || digest != t.InputDigest || !t.IsDirect() || t.Phase == "reconcile" {
		return asynccontrol.Completion{}, nil, asynccontrol.ErrInvalid
	}
	deadline := t.Deadline
	if t.LeaseUntil != nil && t.LeaseUntil.Before(deadline) {
		deadline = *t.LeaseUntil
	}
	call, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var disposition string
	outcome := asynccontrol.Succeeded
	switch t.Kind {
	case asynccontrol.CoreIndexTask:
		var in asyncprotocol.Input
		if w.Index == nil || json.Unmarshal(t.Input, &in) != nil || in.ObjectID == uuid.Nil || in.ContentGeneration < 1 {
			return asynccontrol.Completion{}, nil, asynccontrol.ErrInvalid
		}
		err = w.Index(call, in.ObjectID, in.ContentGeneration)
		disposition = "accepted"
		if status.Code(err) == codes.NotFound {
			disposition, outcome, err = "superseded", asynccontrol.Superseded, nil
		}
	case asynccontrol.CoreRetireTask:
		var in aiprotocol.Retirement
		if w.AI == nil || json.Unmarshal(t.Input, &in) != nil || in.EventID == uuid.Nil || in.Tombstone.Validate() != nil {
			return asynccontrol.Completion{}, nil, asynccontrol.ErrInvalid
		}
		var response *pbv2.RetireObjectResponse
		response, err = w.AI.RetireObject(call, &pbv2.RetireObjectRequest{EventId: in.EventID.String(), ObjectId: in.ObjectID.String(),
			ContentGeneration: in.ContentGeneration, LifecycleRevision: in.LifecycleRevision})
		disposition = response.GetDisposition()
		if err == nil && disposition != "retired" && disposition != "already_retired" && disposition != "superseded" {
			return asynccontrol.Completion{}, nil, asynccontrol.ErrConflict
		}
	default:
		return asynccontrol.Completion{}, nil, asynccontrol.ErrInvalid
	}
	if err != nil {
		switch status.Code(err) {
		case codes.AlreadyExists:
			err = asynccontrol.ErrConflict
		case codes.InvalidArgument, codes.PermissionDenied, codes.Unauthenticated, codes.Unimplemented:
			err = asynccontrol.ErrInvalid
		default:
			err = errors.New("AI command RPC " + status.Code(err).String())
		}
		return asynccontrol.Completion{}, nil, err
	}
	bounded, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finish()
	result := coreCompletion(t, outcome)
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
			if previous.InputDigest != digest || previous.ResultID != t.ReceiptID() || previous.EffectKind != t.Kind || previous.TaskID == nil || *previous.TaskID != t.ID {
				return asynccontrol.ErrConflict
			}
			result = coreCompletion(t, previous.Outcome)
			return nil
		}
		return tx.Exec(`INSERT INTO async_commit_receipts(result_id,task_id,semantic_key,input_digest,result_digest,effect_kind,outcome)
 VALUES(?,?,?,?,?,?,?)`, t.ReceiptID(), t.ID, t.SemanticKey, digest, aiprotocol.HashJSON(disposition), t.Kind, result.Outcome).Error
	})
	return result, nil, err
}
