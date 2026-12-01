//go:build integration

package tests

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	api "antifraud/internal/api/riskapi"
	"antifraud/internal/core"
	"antifraud/internal/store"
)

func TestSupersededPermitAndCurrentConfirmation(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-clean")
	r := request("demo-clean")
	old := evaluate(t, s, r)
	if old.Result != api.Allow {
		t.Fatal(old)
	}
	oldCommand := command(t, s)
	r.Device = api.New
	current := evaluate(t, s, r)
	if current.Result != api.StepUp {
		t.Fatal(current)
	}
	if err := s.Deliver(ctx, oldCommand); err != nil {
		t.Fatal(err)
	}
	if v := state(t, s, "demo-clean"); v.Target != "disabled" || v.Changes != 0 {
		t.Fatalf("superseded permit changed service: %+v", v)
	}
	result, err := store.New(s.Pool).GetExecution(ctx, oldCommand)
	if err != nil || result.Result != "rejected" {
		t.Fatalf("old execution %+v error=%v", result, err)
	}
	if _, err := s.Confirm(ctx, confirm(r, current)); err != nil {
		t.Fatal(err)
	}
	if err := s.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Deliver(ctx, oldCommand); err != nil {
		t.Fatal(err)
	}
	v := state(t, s, "demo-clean")
	if v.Target != "sink-a" || v.Changes != 1 {
		t.Fatalf("current confirmation did not produce exactly one effect: %+v", v)
	}
	executed, rejected := 0, 0
	for _, entry := range v.Audit {
		if entry["action"] != "execution" {
			continue
		}
		details := entry["details"].(map[string]interface{})
		if details["result"] == "executed" {
			executed++
		} else if details["result"] == "rejected" {
			rejected++
		}
	}
	if executed != 1 || rejected != 1 {
		t.Fatalf("execution audit executed=%d rejected=%d", executed, rejected)
	}
}

func TestConfirmationAuditFailureRollsBack(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-legal")
	r := request("demo-legal")
	d := evaluate(t, s, r)
	_, err := s.Pool.Exec(ctx, `ALTER TABLE audit_event ADD CONSTRAINT reject_confirmation_audit CHECK(action <> 'decision') NOT VALID`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(ctx, confirm(r, d)); err == nil {
		t.Fatal("confirmation committed without mandatory audit")
	}
	var untouched bool
	if err := s.Pool.QueryRow(ctx, `SELECT consumed_at IS NULL FROM operation_confirmation WHERE confirmation_id=$1`, *d.ConfirmationId).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("confirmation was consumed after rollback: %v", err)
	}
	op, err := store.New(s.Pool).GetOperation(ctx, r.OperationId.String())
	if err != nil || op.CurrentDecisionID.String != d.DecisionId {
		t.Fatalf("current decision did not roll back: %+v %v", op, err)
	}
	if _, err := s.Pool.Exec(ctx, `ALTER TABLE audit_event DROP CONSTRAINT reject_confirmation_audit`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(ctx, confirm(r, d)); err != nil {
		t.Fatal(err)
	}
	if err := s.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v := state(t, s, "demo-legal"); v.Target != "sink-a" || v.Changes != 1 {
		t.Fatal(v)
	}
}

func TestAuthorizationUpgradePreservesHistory(t *testing.T) {
	s := setup(t)
	db := stdlib.OpenDB(*s.Pool.Config().ConnConfig)
	defer db.Close()
	if err := goose.DownTo(db, "../db/migrations", 3); err != nil {
		t.Fatal(err)
	}
	_, err := s.Pool.Exec(ctx, `
	INSERT INTO operation(operation_id,account_id,operation_type,parameters_hash,request)
	VALUES ('legacy-done','demo-clean','protect-call-forwarding','synthetic','{}'),('legacy-step','demo-legal','protect-call-forwarding','synthetic','{}');
	INSERT INTO risk_decision(decision_id,account_id,operation_id,operation_type,parameters_hash,guard_revision,policy_version,result,decided_at,valid_until,evidence)
	VALUES ('legacy-allow','demo-clean','legacy-done','protect-call-forwarding','synthetic',0,'demo-v1','allow',clock_timestamp(),clock_timestamp()+interval '2 minutes','{}'),
	('legacy-step-up','demo-legal','legacy-step','protect-call-forwarding','synthetic',0,'demo-v1','step_up',clock_timestamp(),clock_timestamp()+interval '2 minutes','{}');
	INSERT INTO operation_confirmation(confirmation_id,account_id,operation_id,operation_type,parameters_hash,guard_revision,expires_at)
	VALUES ('legacy-confirmation','demo-legal','legacy-step','protect-call-forwarding','synthetic',0,clock_timestamp()+interval '2 minutes');
	INSERT INTO execution_outbox(command_id,operation_id,account_id,decision_id) VALUES('legacy-command','legacy-done','demo-clean','legacy-allow');
	INSERT INTO execution_result(command_id,result) VALUES('legacy-command','executed');
	INSERT INTO audit_event(account_id,operation_id,action,details) VALUES('demo-clean','legacy-done','execution','{"synthetic":true}');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(db, "../db/migrations"); err != nil {
		t.Fatal(err)
	}
	q := store.New(s.Pool)
	op, err := q.GetOperation(ctx, "legacy-step")
	if err != nil || op.CurrentDecisionID.String != "legacy-step-up" {
		t.Fatalf("legacy current decision: %+v %v", op, err)
	}
	executed, err := q.OperationExecuted(ctx, "legacy-done")
	if err != nil || !executed {
		t.Fatalf("legacy effect lost: %v", err)
	}
	var unbound bool
	if err := s.Pool.QueryRow(ctx, `SELECT decision_id IS NULL AND consumed_at IS NULL FROM operation_confirmation WHERE confirmation_id='legacy-confirmation'`).Scan(&unbound); err != nil || !unbound {
		t.Fatalf("legacy confirmation was rebound or consumed: %v", err)
	}
	for _, query := range []string{`UPDATE execution_result SET result='rejected'`, `DELETE FROM operation_execution`} {
		if _, err := s.Pool.Exec(ctx, query); err == nil {
			t.Fatalf("upgraded history is mutable: %s", query)
		}
	}
	var count int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE operation_id='legacy-done'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("legacy audit lost: count=%d error=%v", count, err)
	}
}

func TestOnlyCurrentConfirmationCanBeConsumed(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-legal")
	r := request("demo-legal")
	old := evaluate(t, s, r)
	current := evaluate(t, s, r)
	if _, err := s.Confirm(ctx, confirm(r, old)); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("superseded confirmation accepted: %v", err)
	}
	if _, err := s.Confirm(ctx, confirm(r, current)); err != nil {
		t.Fatal(err)
	}
	if err := s.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v := state(t, s, "demo-legal"); v.Changes != 1 {
		t.Fatal(v)
	}
}

func TestIndependentOperationsAndRepeatedAllow(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-legal")
	first, second := request("demo-legal"), request("demo-legal")
	a := evaluate(t, s, first)
	b := evaluate(t, s, second)
	for _, pair := range []struct {
		r api.Evaluation
		d api.Decision
	}{{first, a}, {second, b}} {
		if _, err := s.Confirm(ctx, confirm(pair.r, pair.d)); err != nil {
			t.Fatalf("another operation invalidated confirmation: %v", err)
		}
	}
	if err := s.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v := state(t, s, "demo-legal"); v.Changes != 2 {
		t.Fatal(v)
	}
	// An already executed operation cannot acquire another effect after reevaluation.
	newDecision := evaluate(t, s, first)
	if _, err := s.Confirm(ctx, confirm(first, newDecision)); err != nil {
		t.Fatal(err)
	}
	if err := s.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if v := state(t, s, "demo-legal"); v.Changes != 2 {
		t.Fatalf("reevaluation executed an operation twice: %+v", v)
	}
}
