//go:build integration

package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	api "antifraud/internal/api/riskapi"
	"antifraud/internal/transport"
)

// Reproduce the stand's >2 MiB response without touching its shared history.
func TestLargeAccountHistoryThroughGateway(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-clean")
	_, err := s.Pool.Exec(ctx, `INSERT INTO audit_event(account_id,operation_id,action,details)
		SELECT 'demo-clean','','synthetic-history',jsonb_build_object('padding',repeat('x',4096))
		FROM generate_series(1,800)`)
	if err != nil {
		t.Fatal(err)
	}
	risk := httptest.NewServer(transport.RiskRouter(s))
	defer risk.Close()
	gateway := httptest.NewServer(transport.GatewayRouter(risk.URL))
	defer gateway.Close()
	for _, path := range []string{"/readyz", "/v1/state/demo-clean"} {
		response, err := http.Get(gateway.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d bytes=%d error=%v", path, response.StatusCode, len(body), err)
		}
		if path == "/v1/state/demo-clean" {
			var state api.State
			if err := json.Unmarshal(body, &state); err != nil || state.Target != "disabled" || state.Changes != 0 {
				t.Fatalf("state=%+v error=%v", state, err)
			}
			if len(body) >= 2<<20 {
				t.Fatalf("unbounded state response: %d bytes", len(body))
			}
			t.Logf("history_rows=802 response_bytes=%d", len(body))
		}
	}
}

func TestHistoryPaginationAndCursors(t *testing.T) {
	s := setup(t)
	seed(t, s, "demo-clean")
	for i := 0; i < 43; i++ {
		evaluate(t, s, request("demo-clean"))
	}
	// Timestamp ties must use decision_id as a second key.
	_, err := s.Pool.Exec(ctx, `INSERT INTO risk_decision
		SELECT 'page-tie-'||i,account_id,operation_id,operation_type,parameters_hash,guard_revision,
		policy_version,result,decided_at,valid_until,evidence,NULL
		FROM (SELECT * FROM risk_decision LIMIT 1) d CROSS JOIN generate_series(1,3) i`)
	if err != nil {
		t.Fatal(err)
	}
	risk := httptest.NewServer(transport.RiskRouter(s))
	defer risk.Close()
	gateway := httptest.NewServer(transport.GatewayRouter(risk.URL))
	defer gateway.Close()
	get := func(query string) api.State {
		t.Helper()
		response, err := http.Get(gateway.URL + "/v1/state/demo-clean" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var result api.State
		if response.StatusCode != 200 {
			t.Fatalf("state status %d", response.StatusCode)
		}
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, kind := range []string{"decisions", "audit"} {
		seen := map[string]bool{}
		query := "?limit=7"
		for pages := 0; ; pages++ {
			if pages > 20 {
				t.Fatal("pagination did not terminate")
			}
			page := get(query)
			rows, next, key := page.Decisions, page.DecisionsNextCursor, "decision_id"
			if kind == "audit" {
				rows, next, key = page.Audit, page.AuditNextCursor, "audit_id"
			}
			if len(rows) > 7 || page.Target != "disabled" || page.Changes != 0 {
				t.Fatalf("invalid page: %+v", page)
			}
			for _, row := range rows {
				id, _ := json.Marshal(row[key])
				if seen[string(id)] || row["account_id"] != "demo-clean" {
					t.Fatalf("duplicate or cross-account row: %s", id)
				}
				seen[string(id)] = true
			}
			if next == nil {
				break
			}
			query = "?limit=7&" + kind + "Before=" + url.QueryEscape(*next)
			if pages == 0 && kind == "audit" {
				// Appending during a traversal must not repeat already seen rows.
				if _, err := s.Pool.Exec(ctx, `INSERT INTO audit_event(account_id,operation_id,action,details) VALUES('demo-clean','','appended','{}')`); err != nil {
					t.Fatal(err)
				}
			}
		}
		want := 46
		if kind == "audit" {
			want = 45
		}
		if len(seen) != want {
			t.Fatalf("%s rows %d want %d", kind, len(seen), want)
		}
	}
	page := get("?limit=1")
	queries := []string{"?limit=0", "?limit=101", "?limit=no", "?auditBefore=invalid", "?decisionsBefore=invalid", "?auditBefore="}
	queries = append(queries, "?decisionsBefore="+url.QueryEscape(*page.AuditNextCursor))
	for _, query := range queries {
		response, err := http.Get(gateway.URL + "/v1/state/demo-clean" + query)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 400 {
			t.Fatalf("query %s returned %d", query, response.StatusCode)
		}
	}
	response, err := http.Get(gateway.URL + "/v1/state/demo-legal?auditBefore=" + url.QueryEscape(*page.AuditNextCursor))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatalf("cross-account cursor accepted: %d", response.StatusCode)
	}
}

func TestHistoryPageByteBudget(t *testing.T) {
	s := setup(t)
	_, err := s.Pool.Exec(ctx, `INSERT INTO audit_event(account_id,operation_id,action,details)
		SELECT 'demo-clean','','large-record',jsonb_build_object('padding',repeat('x',200000)) FROM generate_series(1,8)`)
	if err != nil {
		t.Fatal(err)
	}
	risk := httptest.NewServer(transport.RiskRouter(s))
	defer risk.Close()
	gateway := httptest.NewServer(transport.GatewayRouter(risk.URL))
	defer gateway.Close()
	for _, limit := range []int{20, 100} {
		response, err := http.Get(gateway.URL + "/v1/state/demo-clean?limit=" + strconv.Itoa(limit))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		var page api.State
		if err != nil || response.StatusCode != 200 || json.Unmarshal(body, &page) != nil || len(body) >= 2<<20 || page.AuditNextCursor == nil || len(page.Audit) != 2 {
			t.Fatalf("byte budget: status=%d bytes=%d error=%v", response.StatusCode, len(body), err)
		}
	}
}
