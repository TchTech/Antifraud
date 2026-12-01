-- +goose Up
CREATE INDEX decision_operation_history ON risk_decision(operation_id,decided_at DESC,decision_id DESC);
ALTER TABLE operation ADD COLUMN current_decision_id text REFERENCES risk_decision(decision_id);
UPDATE operation o SET current_decision_id=(SELECT d.decision_id FROM risk_decision d WHERE d.operation_id=o.operation_id ORDER BY d.decided_at DESC,d.decision_id DESC LIMIT 1);
GRANT UPDATE(current_decision_id) ON operation TO antifraud_runtime;
ALTER TABLE operation_confirmation ADD COLUMN decision_id text REFERENCES risk_decision(decision_id);
-- Legacy confirmations cannot prove which decision issued them. They remain in
-- history, but must be reissued by evaluating the operation after this upgrade.
ALTER TABLE execution_outbox DROP CONSTRAINT execution_outbox_operation_id_key;
ALTER TABLE execution_outbox ADD CONSTRAINT outbox_decision_unique UNIQUE(decision_id);
CREATE TABLE operation_execution (
  operation_id text PRIMARY KEY REFERENCES operation(operation_id),
  command_id text NOT NULL UNIQUE REFERENCES execution_result(command_id)
);
INSERT INTO operation_execution(operation_id,command_id)
SELECT o.operation_id,r.command_id FROM execution_result r JOIN execution_outbox o USING(command_id) WHERE r.result='executed';
CREATE TRIGGER immutable_operation_execution BEFORE UPDATE OR DELETE ON operation_execution FOR EACH ROW EXECUTE FUNCTION immutable_history();
GRANT SELECT,INSERT ON operation_execution TO antifraud_runtime;
-- +goose Down
DROP TABLE operation_execution;
ALTER TABLE execution_outbox DROP CONSTRAINT outbox_decision_unique;
-- Down is supported on empty test schemas. A populated candidate with several
-- command attempts per operation requires a forward recovery, not data deletion.
ALTER TABLE execution_outbox ADD CONSTRAINT execution_outbox_operation_id_key UNIQUE(operation_id);
ALTER TABLE operation_confirmation DROP COLUMN decision_id;
REVOKE UPDATE(current_decision_id) ON operation FROM antifraud_runtime;
ALTER TABLE operation DROP COLUMN current_decision_id;
DROP INDEX decision_operation_history;
