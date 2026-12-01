-- +goose Up
CREATE INDEX decision_history_page ON risk_decision(account_id,decided_at DESC,decision_id DESC);
CREATE INDEX audit_history_page ON audit_event(account_id,audit_id DESC);
-- +goose Down
DROP INDEX audit_history_page;
DROP INDEX decision_history_page;
