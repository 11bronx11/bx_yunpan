// Reconcile every domain object owned by the fixture, including persisted v2 data.
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
process.env.FINAL_HELPER='1';process.env.FINAL_RESULT_NAME='v3-reconciliation.json';
const {fixture,report,output,until,group,rows,quote,save}=await import('./final-acceptance.mjs');
const {directSnapshot,checkDirect}=await import('./v3-snapshot.mjs');
Object.assign(fixture,JSON.parse(readFileSync(`${output}/private-fixture.json`)));
const baseline=JSON.parse(readFileSync(`${output}/db-baseline.json`));
await group('all-owned-v3-effects-receipts-and-future-only-tasks',async()=>{
 const s=await until(()=>directSnapshot('post-soak'),s=>s.missing_inbox.length===0&&s.tasks.every(t=>Number(t.actionable)===0),180000);
 checkDirect(s);assert.deepEqual(s.task_errors,[]);
 assert.deepEqual(s.direct.legacy_counts,baseline.direct.legacy_counts,'v3 grew legacy control tables');
 assert.ok(s.direct.core_receipts>0&&s.direct.ai_receipts>0);
 const kinds=new Set(s.direct.tasks.map(t=>t.kind));
 for(const k of ['ai.source.prepare','ai.text.build','ai.embedding.generate','ai.summary.generate','ai.project.text','ai.project.vector','ai.job.finish'])assert.ok(kinds.has(k),'missing '+k);
 const owners=fixture.users.map(u=>quote(u.id)).join(',');
 const unfinished=await rows('postgres',`SELECT o.id,o.state,o.operation_type FROM storage_operations o JOIN upload_sessions s ON s.id=o.upload_session_id WHERE s.user_id IN (${owners}) AND s.status IN ('completed','failed','aborted','expired') AND o.operation_type IN ('canonical.ensure','multipart.create','multipart.complete') AND o.state IN ('pending','running')`);
 assert.deepEqual(unfinished,[]);
 for(const c of s.containers){const old=baseline.containers.find(x=>x.name===c.name);assert.equal(c.started_at,old?.started_at);assert.equal(c.restart_count,old?.restart_count);assert.equal(c.oom,false);assert.equal(c.health,'healthy');}
 assert.deepEqual(s.global,baseline.global);
 const jobLinks=s.direct.job_links.filter(l=>l.kind==='ai.summary.generate'&&l.state==='done'&&l.outcome==='succeeded');
 assert.ok(jobLinks.length>0&&jobLinks.every(l=>Object.keys(l.completion_refs).length>0),'missing summary completion refs');
 return {events:s.events,quota:s.quota,core_receipts:s.direct.core_receipts,ai_receipts:s.direct.ai_receipts,legacy_receipts:s.receipts,checks:s.direct.checks,legacy_counts:s.direct.legacy_counts,job_links:s.direct.job_links,future_tasks:s.future_tasks,unfinished_intents:unfinished};
});
report.status=report.groups.every(g=>g.status==='PASS')?'PASS':'FAIL';report.finished_at=new Date().toISOString();save();
console.log(JSON.stringify({status:report.status,groups:report.groups.map(g=>({name:g.name,status:g.status,error:g.error}))}));
if(report.status!=='PASS')process.exitCode=1;
