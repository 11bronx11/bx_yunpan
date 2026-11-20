// Focus on the deployed v2 -> v3 transition and direct execution path.
import assert from 'node:assert/strict';
import {createHash,randomBytes,randomUUID} from 'node:crypto';
import {readFileSync,writeFileSync} from 'node:fs';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {setTimeout as sleep} from 'node:timers/promises';
process.env.FINAL_HELPER='1';process.env.FINAL_RESULT_NAME='v3-e2e.json';
const exec=promisify(execFile);
const {fixture,report,request,group,until,register,png,create,parts,finish,upload,download,rows,quote,save,output}=await import('./final-acceptance.mjs');
const {directSnapshot,checkDirect}=await import('./v3-snapshot.mjs');
const hash=b=>createHash('sha256').update(b).digest('hex');
const persist=()=>writeFileSync(`${output}/private-fixture.json`,JSON.stringify(fixture,null,2),{mode:0o600});
const external=(data,context)=>{
 const code=data?.error?.code||'';assert.match(code,/^ai\.(quota_exhausted|provider|model|upstream|timeout|unavailable|rate_limit|embedding|ask_failed)/);
 report.external_failures.push({context,code});
};
fixture.protocol_since=new Date().toISOString();
const owner=await register('v3_owner'),peer=await register('v3_peer');persist();
let doc;
await group('old-files-and-ai-remain-readable-after-handover',async()=>{
 const old=JSON.parse(readFileSync(process.env.V3_LEGACY_FIXTURE||'artifacts/final-acceptance-20261120-live/private-fixture.json'));
 const user=old.users[0],login=await request(null,'/auth/login',{method:'POST',body:{login:user.username,password:user.password}});
 user.token=login.data.access_token;fixture.users.push(user);
 const file=old.files.find(f=>f.name==='final-policy.txt');assert.ok(file);
 const url=(await request(user,`/files/${file.id}/download-url`)).data.url;
 const response=await fetch(url);assert.equal(response.status,200);assert.equal(hash(Buffer.from(await response.arrayBuffer())),file.sha256);
 const overview=(await request(user,`/files/${file.id}/ai`)).data;assert.ok(overview.capabilities?.askable);
 const search=await request(user,'/search',{method:'POST',body:{query:'ORCHID731',mode:'fulltext'}});assert.ok(JSON.stringify(search.data).includes(file.id));
 fixture.files.push(file);persist();return {legacy_file:file.id,sha256:file.sha256,askable:true};
});
await group('v3-core-upload-media-and-ai-source-chain',async()=>{
 doc=await upload(owner,Buffer.from(`v3 交接验收 ${randomUUID()}。回滚口令 V3MIG731，先核对版本和回执，再执行恢复。\n`.repeat(15)),'final-policy.txt','text/plain');
 const picture=await upload(owner,png(),'v3-thumbnail.png','image/png');
 await until(async()=>(await request(owner,`/files/${picture.id}/preview`)).data,x=>x.kind==='image');
 await until(async()=>request(owner,'/search',{method:'POST',body:{query:'V3MIG731',mode:'fulltext'}}),r=>JSON.stringify(r.data).includes(doc.id),180000);
 persist();return {doc:doc.id,picture:picture.id};
});
await group('v3-hash-abort-and-losing-canonical-intents-converge',async()=>{
 const bytes=randomBytes(4096),bad=await create(owner,bytes,'v3-hash-mismatch.bin',undefined,{sha256:hash(randomBytes(4096))});
 const failed=await finish(owner,bad.upload,bytes);assert.equal(failed.status,'failed');assert.match(failed.error_code,/hash|sha|checksum/);
 const abort=await create(owner,randomBytes(1024),'v3-aborted.bin');
 await request(owner,`/uploads/${abort.upload.id}`,{method:'DELETE',expected:[204]});
 const rounds=[];
 for(let round=0;round<2;round++){
  const data=randomBytes(32768),starts=await Promise.all(Array.from({length:4},(_,i)=>create(owner,data,`v3-race-${round}-${i}.bin`)));
  await Promise.all(starts.map(async x=>{const sent=await parts(owner,x.upload,data);await request(owner,`/uploads/${x.upload.id}/parts/confirm?view=delta`,{method:'POST',body:{parts:sent.confirmed}});}));
  await Promise.all(starts.map(x=>request(owner,`/uploads/${x.upload.id}/complete`,{method:'POST',expected:[202]})));
  const terminal=await Promise.all(starts.map(x=>until(async()=>(await request(owner,`/uploads/${x.upload.id}`)).data,s=>['completed','failed'].includes(s.status))));
  assert.equal(terminal.filter(s=>s.status==='completed').length,1);assert.equal(terminal.filter(s=>s.status==='failed').length,3);
  assert.ok(terminal.filter(s=>s.status==='failed').every(s=>s.error_code==='upload.commit_precondition_failed'));
  await download(owner,terminal.find(s=>s.status==='completed').completed_entry_id,data);rounds.push(terminal.map(s=>({id:s.id,status:s.status,error_code:s.error_code})));
 }
 const failedCopies=await rows('postgres',`SELECT o.id,o.state,o.last_error,o.completed_at,s.reserved_bytes FROM storage_operations o JOIN upload_sessions s ON s.id=o.upload_session_id WHERE s.user_id=${quote(owner.id)} AND o.operation_type='canonical.ensure' AND s.status='failed'`);
 assert.ok(failedCopies.length>=3);assert.ok(failedCopies.every(o=>o.state==='failed'&&o.completed_at&&o.reserved_bytes===0&&o.last_error==='upload.commit_precondition_failed'));
 persist();return {rounds,failed_canonical_intents:failedCopies.length};
});
await group('v3-worker-stop-start-duplicate-and-old-protocol-notices',async()=>{
 const starts=[];let stopped=false;
 try{
  await exec('docker',['stop','--time','20','bx-yunpan-upload-worker-1'],{timeout:30000});stopped=true;
  for(let i=0;i<4;i++){const bytes=randomBytes(16384);starts.push({bytes,initial:await create(owner,bytes,`v3-replay-${i}.bin`)});}
  const ids=starts.map(s=>quote(s.initial.upload.id)).join(',');
  await until(()=>rows('async-postgres',`SELECT id,dispatches FROM tasks WHERE kind='multipart.create' AND input->>'session_id' IN (${ids})`),xs=>xs.length===4&&xs.every(t=>t.dispatches>=1));
  const result=await exec('python3',['deploy/tests/v3-broker-probe.py',output,JSON.stringify(starts.map(s=>s.initial.upload.id))],{timeout:30000});
  await exec('docker',['start','bx-yunpan-upload-worker-1']);stopped=false;
  for(const s of starts){const done=await finish(owner,s.initial.upload,s.bytes);assert.equal(done.status,'completed');await download(owner,done.completed_entry_id,s.bytes);}
  const tasks=await rows('async-postgres',`SELECT id,attempts,state,outcome FROM tasks WHERE kind='multipart.create' AND input->>'session_id' IN (${ids})`);
  assert.ok(tasks.every(t=>t.attempts===1&&t.state==='done'&&t.outcome==='succeeded'));
  const quarantines=await rows('async-postgres',`SELECT reason,count(*) FROM quarantines WHERE created_at>=${quote(fixture.protocol_since)}::timestamptz AND reason='invalid v3 notice' GROUP BY reason`);
  assert.equal(Number(quarantines[0]?.count),4);persist();return {notifications:JSON.parse(result.stdout),tasks,quarantines};
 }finally{if(stopped)await exec('docker',['start','bx-yunpan-upload-worker-1']);}
});
await group('v3-ai-summary-nodes-job-refs-and-search',async()=>{
 assert.ok(doc);
 const overview=await until(async()=>(await request(owner,`/files/${doc.id}/ai`)).data,x=>x.capabilities?.askable||['failed','stopped'].includes(x.status),180000);
 for(const mode of ['fulltext','semantic','hybrid']){
  const r=await request(owner,'/search',{method:'POST',body:{query:'V3MIG731',mode},expected:[200,429,502,503,504]});
  if(r.status===200&&mode==='fulltext')assert.ok(JSON.stringify(r.data).includes(doc.id));else if(r.status!==200){assert.notEqual(mode,'fulltext');external(r.data,'search-'+mode);}
 }
 const answer=await request(owner,'/ai/ask',{method:'POST',body:{question:'回滚口令是什么？请引用文件。',scope:{mode:'selected',file_ids:[doc.id]}},expected:[200,429,502,503,504]});
 if(answer.status===200){assert.ok(answer.data.citations?.length);assert.ok(answer.data.citations.every(c=>c.file_id===doc.id&&c.source_version_id&&c.content_version_id&&c.parent_id&&c.child_id));}else external(answer.data,'ask');
 const key=randomUUID(),path=`/files/${doc.id}/ai/reprocess`,job=(await request(owner,path,{method:'POST',headers:{'Idempotency-Key':key},body:{targets:['summary']},expected:[202]})).data;
 const replay=(await request(owner,path,{method:'POST',headers:{'Idempotency-Key':key},body:{targets:['summary']},expected:[202]})).data;assert.equal(job.job_id,replay.job_id);
 await request(peer,`/ai/jobs/${job.job_id}`,{expected:[404]});
 const terminal=await until(async()=>(await request(owner,`/ai/jobs/${job.job_id}`)).data,j=>['succeeded','failed','partial','partially_succeeded','stopped'].includes(j.status),240000);
 fixture.job=job;persist();
 if(terminal.status!=='succeeded')report.external_failures.push({context:'summary-job',terminal});
 const nodes=await rows('ai-postgres',`SELECT node_id,task_id,input_digest,data_hash,octet_length(data::text) AS bytes FROM ai_summary_nodes WHERE object_id=${quote(doc.object)} ORDER BY created_at`);
 if(terminal.status==='succeeded')assert.ok(nodes.length>0);
 return {overview,job:terminal,nodes,external_failures:report.external_failures};
});
await group('v3-small-read-spike-and-4-concurrent-uploads',async()=>{
 let controlled=0;
 await Promise.all(Array.from({length:16},async()=>{for(let n=0;n<5;n++){const r=await request(owner,'/users/me/quota',{expected:[200,503]});if(r.status===503){assert.equal(r.data.error.code,'service.overloaded');assert.equal(r.retry_after,'1');controlled++;}}}));
 await sleep(1100);for(let i=0;i<5;i++)await request(owner,'/users/me/quota');
 const files=await Promise.all(Array.from({length:4},(_,i)=>upload(owner,randomBytes(16384),`v3-spike-${i}.bin`)));persist();return {requests:80,controlled_503:controlled,uploads:files.length};
});
await group('v3-direct-receipts-and-no-v2-intermediate-writes',async()=>{
 const s=await until(()=>directSnapshot('baseline'),s=>s.missing_inbox.length===0&&s.tasks.every(t=>Number(t.actionable)===0),180000);
 checkDirect(s);assert.deepEqual(s.task_errors,[]);
 assert.ok(s.direct.core_receipts>0&&s.direct.ai_receipts>0);
 const kinds=new Set(s.direct.tasks.map(t=>t.kind));
 for(const kind of ['ai.source.prepare','ai.text.build','ai.embedding.generate','ai.summary.generate','ai.project.text','ai.project.vector'])assert.ok(kinds.has(kind),kind+' missing from direct audit');
 return {core_receipts:s.direct.core_receipts,ai_receipts:s.direct.ai_receipts,checks:s.direct.checks,job_links:s.direct.job_links};
});
persist();report.finished_at=new Date().toISOString();report.status=report.groups.every(g=>g.status==='PASS')?'PASS':'FAIL';save();
console.log(JSON.stringify({status:report.status,requests:report.requests.length,groups:report.groups.map(g=>({name:g.name,status:g.status,error:g.error}))}));
if(report.status!=='PASS')process.exitCode=1;
