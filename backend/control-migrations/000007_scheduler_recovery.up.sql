-- Recovery categories use their own ordered, bounded scans. Existing v3
-- running leases already have an index from migration 6.
CREATE INDEX tasks_v3_execute_deadline ON tasks(deadline,id)
 WHERE protocol_version=3 AND state='pending' AND phase='execute';
CREATE INDEX tasks_v3_receipt_deadline ON tasks(receipt_check_deadline,id)
 WHERE protocol_version=3 AND state='pending' AND phase='reconcile';
CREATE INDEX tasks_v3_exhausted_budget ON tasks(id)
 WHERE protocol_version=3 AND state='pending' AND
 ((phase='execute' AND attempts>=max_attempts)
 OR (dispatch_state IN ('pending','publishing') AND dispatches>=max_dispatches));

-- Publication filters by queue before ordering due tasks.
DROP INDEX tasks_v3_publish_due;
CREATE INDEX tasks_v3_publish_due ON tasks(queue,dispatch_not_before,id)
 WHERE protocol_version=3 AND state='pending' AND dispatch_state IN ('pending','publishing');
