package asyncjobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
	"github.com/google/uuid"
)

func TestPrivateOutputSweepPreservesUnconfirmedGeneration(t *testing.T) {
	ctx := context.Background()
	business := testdb.Business(t)
	store := asynccontrol.New(testdb.Control(t))
	task, err := store.Ensure(ctx, asynccontrol.Spec{Kind: "canonical.ensure", SemanticKey: "private-output", ResourceKey: "object:a",
		ShardKey: "object:a", Input: []byte(`{}`)}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Reserve(ctx, task.Queue); err != nil || !ok {
		t.Fatal(ok, err)
	}
	task, ok, err := store.Claim(ctx, task.Notice())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	key := "objects/compute/" + uuid.NewString()
	if err := recordPrivateOutput(business, task, "bucket", key, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := recordPrivateOutput(business, task, "bucket", key+"-other", time.Hour); !errors.Is(err, asynccontrol.ErrConflict) {
		t.Fatal(err)
	}
	if err := business.Exec("UPDATE async_private_outputs SET safe_after=clock_timestamp()-interval '1 second'").Error; err != nil {
		t.Fatal(err)
	}
	if err := MaintainPrivateOutputs(ctx, business, store, 1); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := business.Table("storage_operations").Count(&count).Error; err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err := store.Complete(ctx, task, asynccontrol.Completion{TaskID: task.ID, InputDigest: task.InputDigest, ContractVersion: task.ContractVersion, Outcome: asynccontrol.Superseded}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := MaintainPrivateOutputs(ctx, business, store, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := business.Table("storage_operations").Where("source_bucket=? AND source_key=?", "bucket", key).Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
