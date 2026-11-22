DROP INDEX tasks_v3_execute_deadline;
DROP INDEX tasks_v3_receipt_deadline;
DROP INDEX tasks_v3_exhausted_budget;
DROP INDEX tasks_v3_publish_due;
CREATE INDEX tasks_v3_publish_due ON tasks(dispatch_not_before,id)
 WHERE protocol_version=3 AND state='pending' AND dispatch_state IN ('pending','publishing');
