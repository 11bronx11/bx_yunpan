// Read-only evidence for the direct protocol; historical v2 receipts stay intact.
import assert from 'node:assert/strict';
import {writeFileSync} from 'node:fs';
import {fixture,rows,quote,snapshot,output} from './final-acceptance.mjs';

export async function directSnapshot(label) {
  const s=await snapshot(label);
  assert.ok(fixture.protocol_since,'fixture.protocol_since required');
  const owners=fixture.users.map(u=>quote(u.id)).join(',');
  const domain=await rows('postgres',`SELECT id FROM upload_sessions WHERE user_id IN (${owners}) UNION SELECT id FROM file_entries WHERE owner_id IN (${owners}) UNION SELECT object_id AS id FROM file_entries WHERE owner_id IN (${owners})`);
  const domainIDs=[...new Set([...fixture.users.map(u=>u.id),...domain.map(x=>x.id)])];
  const identities=domainIDs.map(quote).join(',');
  const predicate=`created_at>=${quote(fixture.protocol_since)}::timestamptz AND (owner_key IN (${identities}) OR resource_key IN (${identities}) OR input::text LIKE ANY(ARRAY[${domainIDs.map(x=>quote('%'+x+'%')).join(',')}]))`;
  const tasks=await rows('async-postgres',`SELECT id,kind,protocol_version,contract_version,input_digest,effect_target,semantic_key,state,outcome,phase,attempts,dispatches,dispatch_generation,receipt_check_claimed,result_id,parent_id,not_before,deadline,last_error,created_at FROM tasks WHERE ${predicate} ORDER BY created_at,id`);
  const ids=tasks.length?tasks.map(t=>quote(t.id)).join(','):"'00000000-0000-0000-0000-000000000000'";
  const core=await rows('postgres',`SELECT task_id,protocol_version,effect_kind,input_digest,result_digest,result_id,outcome FROM async_commit_receipts WHERE protocol_version=3 AND task_id IN (${ids})`);
  const ai=await rows('ai-postgres',`SELECT task_id,protocol_version,effect_kind,contract_version,input_digest,result_digest,outcome,published_refs FROM ai_commit_receipts WHERE protocol_version=3 AND task_id IN (${ids})`);
  const missing=tasks.filter(t=>t.state==='done'&&['core','ai'].includes(t.effect_target)&&!(t.effect_target==='core'?core:ai).some(r=>r.task_id===t.id&&r.input_digest===t.input_digest&&r.effect_kind===t.kind&&r.outcome===t.outcome&&r.protocol_version===3));
  const checks=await rows('async-postgres',`SELECT 'legacy_result_rows' AS check_name,count(*) AS violations FROM results WHERE task_id IN (${ids}) UNION ALL SELECT 'legacy_execution_rows',count(*) FROM executions WHERE task_id IN (${ids}) UNION ALL SELECT 'legacy_delivery_rows',count(*) FROM task_deliveries WHERE task_id IN (${ids}) UNION ALL SELECT 'legacy_continuation_rows',count(*) FROM task_continuations WHERE parent_task_id IN (${ids}) UNION ALL SELECT 'result_pointers',count(*) FROM tasks WHERE id IN (${ids}) AND result_id IS NOT NULL UNION ALL SELECT 'wrong_protocol',count(*) FROM tasks WHERE id IN (${ids}) AND protocol_version<>3`);
  checks.push(...await rows('ai-postgres',`SELECT 'generic_artifact_rows' AS check_name,count(*) AS violations FROM ai_artifact_manifests WHERE task_id IN (${ids})`));
  const links=await rows('async-postgres',`SELECT l.job_id,l.task_id,l.target,l.required,l.completion_refs,t.kind,t.state,t.outcome FROM ai_job_task_links l JOIN tasks t ON t.id=l.task_id WHERE l.task_id IN (${ids}) ORDER BY l.job_id,l.target,l.task_id`);
  const legacyCounts=await rows('async-postgres',`SELECT 'results' AS name,count(*) FROM results UNION ALL SELECT 'executions',count(*) FROM executions UNION ALL SELECT 'deliveries',count(*) FROM task_deliveries UNION ALL SELECT 'continuations',count(*) FROM task_continuations ORDER BY name`);
  s.direct={since:fixture.protocol_since,tasks,core_receipts:core.length,ai_receipts:ai.length,missing_or_conflicting:missing,checks,job_links:links,legacy_counts:legacyCounts};
  writeFileSync(`${output}/db-${label}.json`,JSON.stringify(s,null,2),{mode:0o600});
  return s;
}

export function checkDirect(s) {
  assert.deepEqual(s.direct.missing_or_conflicting,[],'v3 stable domain receipt mismatch');
  for(const c of [...s.business_checks,...s.ai_checks,...s.direct.checks])assert.equal(Number(c.violations),0,c.check_name);
  for(const q of s.quota){assert.equal(Number(q.session_reserved_bytes),0);assert.equal(Number(q.occupied_bytes),Number(q.actual_logical_bytes));}
  assert.deepEqual(s.receipts.missing_or_conflicting,[],'historical v2 receipt mismatch');
}
