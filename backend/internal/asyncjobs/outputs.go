package asyncjobs

import (
	"context"
	"fmt"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/storageops"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type privateOutput struct {
	TaskID            uuid.UUID
	Generation        int64
	Bucket, ObjectKey string
	SafeAfter         time.Time
}

func (privateOutput) TableName() string { return "async_private_outputs" }

func recordPrivateOutput(db *gorm.DB, t asynccontrol.Task, bucket, key string, safety time.Duration) error {
	if t.Token == nil || t.Generation < 1 || bucket == "" || key == "" {
		return asynccontrol.ErrInvalid
	}
	// The deadline bounds DNS, retries and the MinIO write independently of
	// the recovery loop. The record covers a crash even before the write starts.
	q := db.Exec(`INSERT INTO async_private_outputs(task_id,generation,bucket,object_key,safe_after)
 VALUES(?,?,?,?,?) ON CONFLICT(task_id,generation) DO UPDATE SET safe_after=GREATEST(async_private_outputs.safe_after,EXCLUDED.safe_after)
 WHERE async_private_outputs.bucket=EXCLUDED.bucket AND async_private_outputs.object_key=EXCLUDED.object_key
 AND async_private_outputs.handled_at IS NULL`, t.ID, t.Generation, bucket, key, t.Deadline.Add(safety))
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return asynccontrol.ErrConflict
	}
	return nil
}

func MaintainPrivateOutputs(ctx context.Context, db *gorm.DB, control *asynccontrol.Store, limit int) error {
	var rows []privateOutput
	if err := db.WithContext(ctx).Where("handled_at IS NULL AND safe_after<=statement_timestamp()").
		Order("safe_after,task_id,generation").Limit(limit).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var current asynccontrol.Task
		q := control.DB.WithContext(ctx).Select("id,generation,state").Where("id=?", row.TaskID).Find(&current)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 || (!asynccontrol.Terminal(current.State) && current.Generation <= row.Generation) {
			continue
		}
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			q := tx.Model(&privateOutput{}).Where("task_id=? AND generation=? AND handled_at IS NULL", row.TaskID, row.Generation).
				Update("handled_at", gorm.Expr("clock_timestamp()"))
			if q.Error != nil || q.RowsAffected == 0 {
				return q.Error
			}
			// The delete handler rechecks current business use before external I/O.
			_, err := storageops.Enqueue(tx, storageops.Input{OperationType: storageops.StagingDelete,
				IdempotencyKey: fmt.Sprintf("private-output:%s:%d", row.TaskID, row.Generation),
				SourceBucket:   row.Bucket, SourceKey: row.ObjectKey})
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
