package asynccontrol

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	TaskPlanEvent = "task.plan.v1"
	Waiting       = "waiting"
	Skipped       = "skipped"
	MaxPlanNodes  = 128
	maxPlanEdges  = 512
	maxPlanBytes  = 1 << 20
)

var planNodeKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type TaskPlan struct {
	ID       uuid.UUID  `json:"id"`
	Version  int        `json:"version"`
	Deadline time.Time  `json:"deadline"`
	Nodes    []PlanNode `json:"nodes"`
}

type PlanNode struct {
	Key         string          `json:"key"`
	SemanticKey string          `json:"semantic_key,omitempty"`
	Kind        string          `json:"kind"`
	OwnerKey    string          `json:"owner_key,omitempty"`
	ResourceKey string          `json:"resource_key"`
	ShardKey    string          `json:"shard_key"`
	Input       json.RawMessage `json:"input"`
	Requires    []string        `json:"requires,omitempty"`
	NotBefore   time.Time       `json:"not_before,omitempty"`
}

func planSemanticKey(plan uuid.UUID, key string) string {
	return "plan:" + plan.String() + ":" + key
}

func PlanTaskID(plan uuid.UUID, key string) uuid.UUID {
	return taskID(planSemanticKey(plan, key))
}

func singleChainID(semanticKey string) uuid.UUID {
	return uuid.UUID(md5.Sum([]byte("bx/async/chain/v1:" + semanticKey)))
}

func (n PlanNode) spec(plan TaskPlan) Spec {
	key := n.SemanticKey
	if key == "" {
		key = planSemanticKey(plan.ID, n.Key)
	}
	return Spec{Kind: n.Kind, SemanticKey: key, OwnerKey: n.OwnerKey,
		ResourceKey: n.ResourceKey, ShardKey: n.ShardKey, Input: n.Input, NotBefore: n.NotBefore, Deadline: plan.Deadline}
}

func (r Registry) parsePlan(payload []byte, domain string) (TaskPlan, string, error) {
	var plan TaskPlan
	if len(payload) > maxPlanBytes || (domain != EffectCore && domain != EffectAI) {
		return plan, "", ErrInvalid
	}
	digest, body, err := Digest(payload)
	if err != nil || json.Unmarshal(body, &plan) != nil || plan.ID == uuid.Nil || plan.Version != 1 ||
		plan.Deadline.IsZero() || len(plan.Nodes) == 0 || len(plan.Nodes) > MaxPlanNodes {
		return plan, "", ErrInvalid
	}
	incoming := make(map[string]int, len(plan.Nodes))
	successors := make(map[string][]string, len(plan.Nodes))
	var roots []string
	edges := 0
	for _, node := range plan.Nodes {
		def, err := r.Validate(node.spec(plan))
		if err != nil || def.Target() != domain || !validPlanQueue(def.Queue, domain) || !planNodeKey.MatchString(node.Key) ||
			(!node.NotBefore.IsZero() && !node.NotBefore.Before(plan.Deadline)) {
			return plan, "", ErrInvalid
		}
		if (def.Queue == CoreCacheQueue || def.Queue == AICacheQueue) && len(plan.Nodes) != 1 {
			return plan, "", ErrInvalid
		}
		if node.SemanticKey != "" && (len(plan.Nodes) != 1 || len(node.Requires) != 0 ||
			plan.ID != singleChainID(node.SemanticKey) || !validNodeSemanticKey(node)) {
			return plan, "", ErrInvalid
		}
		if _, duplicate := incoming[node.Key]; duplicate {
			return plan, "", ErrInvalid
		}
		incoming[node.Key] = len(node.Requires)
		if len(node.Requires) == 0 {
			roots = append(roots, node.Key)
		}
		edges += len(node.Requires)
		if edges > maxPlanEdges {
			return plan, "", ErrInvalid
		}
		seen := make(map[string]bool, len(node.Requires))
		for _, predecessor := range node.Requires {
			if seen[predecessor] || predecessor == node.Key {
				return plan, "", ErrInvalid
			}
			seen[predecessor] = true
			successors[predecessor] = append(successors[predecessor], node.Key)
		}
	}
	for key := range successors {
		if _, exists := incoming[key]; !exists {
			return plan, "", ErrInvalid
		}
	}
	for i := 0; i < len(roots); i++ {
		for _, key := range successors[roots[i]] {
			incoming[key]--
			if incoming[key] == 0 {
				roots = append(roots, key)
			}
		}
	}
	if len(roots) != len(plan.Nodes) {
		return plan, "", ErrInvalid
	}
	return plan, digest, nil
}

func validNodeSemanticKey(node PlanNode) bool {
	prefix := node.Kind
	if node.Kind == "object.authorize_delete" {
		prefix = "object.gc"
	}
	return strings.HasPrefix(node.SemanticKey, prefix+":")
}

func validPlanQueue(queue, domain string) bool {
	switch domain {
	case EffectCore:
		switch queue {
		case "upload", "object", "media", "gc", "core-command", "core-rpc", CoreCacheQueue:
			return true
		}
	case EffectAI:
		switch queue {
		case "ai-content", "ai-embedding", "ai-summary", "ai-project-text", "ai-project-vector", "ai-maintenance", AICacheQueue:
			return true
		}
	}
	return false
}

func (s *Store) acceptPlan(tx *gorm.DB, plan TaskPlan, domain, digest string, e Event) error {
	// The savepoint prevents even an unexpected semantic-key collision from
	// leaving a partial chain when the Relay isolates this event.
	return tx.Transaction(func(tx *gorm.DB) error {
		insert := tx.Exec(`INSERT INTO task_chains(id,domain,version,input_digest,deadline)
 VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, plan.ID, domain, plan.Version, digest, plan.Deadline)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			var existing struct{ Domain, InputDigest string }
			if err := tx.Table("task_chains").Where("id=?", plan.ID).Take(&existing).Error; err != nil {
				return err
			}
			if existing.Domain != domain {
				return ErrConflict
			}
			if existing.InputDigest != digest {
				if len(plan.Nodes) != 1 || plan.Nodes[0].SemanticKey == "" {
					return ErrConflict
				}
				// A repeated request can supply a newer schedule. Preserve the
				// first accepted task and compare the immutable execution identity.
				spec := plan.Nodes[0].spec(plan)
				if _, err := s.ensureTask(tx, spec, "", &plan.ID, false); err != nil {
					return err
				}
			}
		} else {
			for _, node := range plan.Nodes {
				spec := node.spec(plan)
				spec.Trace = json.RawMessage(e.TraceContext)
				if _, err := s.ensureTask(tx, spec, "event:"+e.ID.String(), &plan.ID, len(node.Requires) > 0); err != nil {
					return err
				}
			}
			for _, node := range plan.Nodes {
				for _, predecessor := range node.Requires {
					if err := tx.Exec(`INSERT INTO task_dependencies(chain_id,task_id,predecessor_id) VALUES(?,?,?)`,
						plan.ID, PlanTaskID(plan.ID, node.Key), PlanTaskID(plan.ID, predecessor)).Error; err != nil {
						return err
					}
				}
			}
		}
		if err := tx.Exec(`INSERT INTO task_chain_sources(chain_id,event_id) VALUES(?,?) ON CONFLICT DO NOTHING`, plan.ID, e.ID).Error; err != nil {
			return err
		}
		if insert.RowsAffected == 0 {
			return tx.Exec(`INSERT INTO task_sources(task_id,source_key)
 SELECT id,? FROM tasks WHERE chain_id=? ON CONFLICT DO NOTHING`, "event:"+e.ID.String(), plan.ID).Error
		}
		return nil
	})
}

func lockTaskChain(tx *gorm.DB, id uuid.UUID) error {
	return owned(tx.Exec("SELECT id FROM task_chains WHERE id=? FOR UPDATE", id))
}

// Active tasks are already locked by the execution path. Serialize the join
// on the chain row before reading the other predecessors. Only waiting rows
// are updated under this lock. Waiting expiry takes no locks on active rows.
func finishPlanTask(tx *gorm.DB, t Task, now time.Time) error {
	id := *t.ChainID
	var hasSuccessors bool
	if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM task_dependencies WHERE chain_id=? AND predecessor_id=?)`,
		id, t.ID).Scan(&hasSuccessors).Error; err != nil || !hasSuccessors {
		return err
	}
	if err := lockTaskChain(tx, id); err != nil {
		return err
	}
	if t.Outcome != Succeeded {
		return skipDependents(tx, id, t.ID, t.Outcome, now)
	}
	return tx.Exec(`UPDATE tasks AS next SET state='pending',dispatch_state='pending',
 dispatch_generation=dispatch_generation+1,version=version+1,updated_at=?
 FROM task_dependencies d
 WHERE d.chain_id=? AND d.predecessor_id=? AND next.id=d.task_id AND next.state='waiting'
 AND NOT EXISTS (
     SELECT 1 FROM task_dependencies required JOIN tasks predecessor ON predecessor.id=required.predecessor_id
     WHERE required.chain_id=d.chain_id AND required.task_id=d.task_id
       AND (predecessor.state<>'done' OR predecessor.outcome<>'succeeded')
 )`, now, id, t.ID).Error
}

func skipDependents(tx *gorm.DB, chain, failed uuid.UUID, outcome string, now time.Time) error {
	return tx.Exec(`WITH RECURSIVE blocked(id) AS (
    SELECT task_id FROM task_dependencies WHERE chain_id=? AND predecessor_id=?
    UNION
    SELECT d.task_id FROM task_dependencies d JOIN blocked b ON d.predecessor_id=b.id WHERE d.chain_id=?
 ), skipped AS (
    UPDATE tasks SET state='done',outcome='skipped',dispatch_state='stopped',failure_reason=?,last_error=?,
      stopped_at=?,updated_at=?,version=version+1
    WHERE state='waiting' AND id IN (SELECT id FROM blocked)
    RETURNING id, kind, chain_id, outcome
 )
 INSERT INTO quarantines(identity,task_id,reason,details)
 SELECT 'task:'||id::text,id,?,jsonb_build_object('kind',kind,'chain_id',chain_id,'outcome',outcome,
     'predecessor_id',?::uuid,'predecessor_outcome',?::text)
 FROM skipped ON CONFLICT(identity) DO NOTHING`, chain, failed, chain, PredecessorFailed,
		fmt.Sprintf("predecessor %s: %s", failed, outcome), now, now, PredecessorFailed, failed, outcome).Error
}

func (s *Store) expireWaiting(ctx context.Context, limit int, leader ...uuid.UUID) (int, error) {
	var candidates []struct{ ID, ChainID uuid.UUID }
	if err := s.DB.WithContext(ctx).Table("tasks").Select("id,chain_id").
		Where("state='waiting' AND deadline<=statement_timestamp()").Order("deadline,chain_id,id").
		Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	for _, candidate := range candidates {
		if err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := schedulerFence(tx, leader); err != nil {
				return err
			}
			if err := lockTaskChain(tx, candidate.ChainID); err != nil {
				return err
			}
			var now time.Time
			if err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; err != nil {
				return err
			}
			var task Task
			result := tx.Where("id=? AND state='waiting' AND deadline<=?", candidate.ID, now).Find(&task)
			if result.Error != nil || result.RowsAffected == 0 {
				return result.Error
			}
			return s.stopDirect(tx, &task, DeadlineExceeded, "deadline elapsed while waiting for predecessors", now)
		}); err != nil {
			return 0, err
		}
	}
	return len(candidates), nil
}

type ChainTask struct {
	ID, ChainID              uuid.UUID
	Kind, State, Outcome     string
	LastError, FailureReason string
	Attempts, Dispatches     int
	Deadline                 time.Time
}

// ChainTasks reads a bounded set of plans and includes waiting and terminal tasks.
func (s *Store) ChainTasks(ctx context.Context, domain string, chains []uuid.UUID) ([]ChainTask, error) {
	if len(chains) == 0 {
		return nil, nil
	}
	if len(chains) > MaxPlanNodes || (domain != EffectCore && domain != EffectAI) {
		return nil, ErrInvalid
	}
	var tasks []ChainTask
	err := s.DB.WithContext(ctx).Table("tasks").Select("tasks.id,tasks.chain_id,kind,state,outcome,last_error,failure_reason,attempts,dispatches,tasks.deadline").
		Joins("JOIN task_chains c ON c.id=tasks.chain_id").Where("c.domain=? AND tasks.chain_id IN ?", domain, chains).
		Order("tasks.chain_id,tasks.id").Scan(&tasks).Error
	return tasks, err
}

func (s *Store) ChainTask(ctx context.Context, domain string, chain uuid.UUID, key string) (Task, error) {
	var t Task
	err := s.DB.WithContext(ctx).Table("tasks").Select("tasks.*").
		Joins("JOIN task_chains c ON c.id=tasks.chain_id").
		Where("c.domain=? AND c.id=? AND tasks.id=?", domain, chain, PlanTaskID(chain, key)).Take(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return t, ErrInvalid
	}
	return t, err
}
