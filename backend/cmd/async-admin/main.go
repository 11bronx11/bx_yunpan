package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/11bronx11/bx_yunpan/backend/internal/aisystem"
	"github.com/11bronx11/bx_yunpan/backend/internal/asynccontrol"
	"github.com/11bronx11/bx_yunpan/backend/internal/asyncjobs"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/config"
	"github.com/11bronx11/bx_yunpan/backend/internal/platform/dependencies"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: async-admin inspect <session/operation/object/task/chain UUID> | redo <task UUID> <reason>")
		os.Exit(2)
	}
	cfg, err := config.LoadForRole("async-admin")
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	deps, err := dependencies.OpenAsync(ctx, cfg, "async-admin")
	must(err)
	defer deps.Close()
	s := asynccontrol.New(deps.Control)
	aisystem.Register(s.Registry)
	id, err := uuid.Parse(os.Args[2])
	must(err)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	switch os.Args[1] {
	case "inspect":
		var rows []map[string]any
		query := `SELECT t.*,(SELECT jsonb_agg(source_key) FROM task_sources WHERE task_id=t.id) AS sources FROM tasks t WHERE t.id=? OR t.chain_id=? OR t.resource_key IN ? OR t.resource_key LIKE ? ORDER BY t.created_at LIMIT 100`
		must(s.DB.WithContext(ctx).Raw(query, id, id, []string{"session:" + id.String(), "operation:" + id.String(), "object:" + id.String()}, "object:"+id.String()+":%").Scan(&rows).Error)
		var keys []string
		for _, row := range rows {
			if key, ok := row["semantic_key"].(string); ok {
				keys = append(keys, key)
			}
		}
		var receipts, events, quarantines, intents, chains, dependencies []map[string]any
		must(s.DB.WithContext(ctx).Raw(`SELECT c.*,CASE
 WHEN EXISTS(SELECT 1 FROM tasks t WHERE t.chain_id=c.id AND t.outcome='needs_attention') THEN 'needs_attention'
 WHEN EXISTS(SELECT 1 FROM tasks t WHERE t.chain_id=c.id AND t.state IN ('pending','waiting','running')) THEN 'running'
 WHEN EXISTS(SELECT 1 FROM tasks t WHERE t.chain_id=c.id AND t.outcome<>'succeeded') THEN 'failed'
 ELSE 'succeeded' END AS state FROM task_chains c WHERE c.id=?`, id).Scan(&chains).Error)
		must(s.DB.WithContext(ctx).Table("task_dependencies").Where("chain_id=?", id).
			Order("task_id,predecessor_id").Find(&dependencies).Error)
		if len(keys) > 0 {
			must(deps.Read.WithContext(ctx).Table("async_commit_receipts").Where("semantic_key IN ?", keys).Find(&receipts).Error)
			must(s.DB.WithContext(ctx).Raw(`SELECT id,event_type,aggregate_id,status,reason,source_xid::text,source_seq FROM event_inbox WHERE 'event:'||id::text IN (SELECT source_key FROM task_sources WHERE task_id IN (SELECT id FROM tasks WHERE semantic_key IN ?)) LIMIT 100`, keys).Scan(&events).Error)
		}
		must(s.DB.WithContext(ctx).Table("quarantines").Where("task_id=? OR task_id IN (SELECT id FROM tasks WHERE resource_key IN ? OR resource_key LIKE ?)", id, []string{"session:" + id.String(), "operation:" + id.String(), "object:" + id.String()}, "object:"+id.String()+":%").Limit(100).Find(&quarantines).Error)
		must(deps.Read.WithContext(ctx).Table("storage_operations").Select("id,operation_type,upload_session_id,object_id,state,source_bucket,source_key,target_bucket,target_key").Where("id=? OR upload_session_id=? OR object_id=?", id, id, id).Limit(100).Find(&intents).Error)
		must(encoder.Encode(map[string]any{"tasks": rows, "chains": chains, "dependencies": dependencies, "events": events, "business_receipts": receipts, "quarantines": quarantines, "storage_intents": intents}))
	case "redo":
		if len(os.Args) != 4 {
			must(fmt.Errorf("redo requires one quoted reason"))
		}
		planner := &asyncjobs.Planner{Read: deps.Read}
		task, err := planner.Redo(ctx, s, id, os.Args[3])
		must(err)
		must(encoder.Encode(map[string]any{"id": task.ID, "semantic_key": task.SemanticKey, "state": task.State}))
	default:
		must(fmt.Errorf("unknown action"))
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
