package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	api "antifraud/internal/api/riskapi"
	"antifraud/internal/store"
)

var ErrHistoryQuery = errors.New("invalid history cursor or limit")
var ErrHistoryRecord = errors.New("individual history record exceeds page budget")

const historyPageBytes = 512 << 10

type historyCursor struct {
	Account string    `json:"a"`
	Kind    string    `json:"k"`
	Time    time.Time `json:"t,omitempty"`
	ID      string    `json:"d,omitempty"`
	Audit   int64     `json:"i,omitempty"`
}

func parseHistoryCursor(value *string, account, kind string) (historyCursor, error) {
	defaultTime := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	cursor := historyCursor{Account: account, Kind: kind, Time: defaultTime, ID: "~", Audit: math.MaxInt64}
	if value == nil {
		return cursor, nil
	}
	if len(*value) == 0 || len(*value) > 256 {
		return cursor, ErrHistoryQuery
	}
	b, err := base64.RawURLEncoding.DecodeString(*value)
	if err != nil {
		return cursor, ErrHistoryQuery
	}
	cursor = historyCursor{}
	if err := json.Unmarshal(b, &cursor); err != nil || cursor.Account != account || cursor.Kind != kind {
		return cursor, ErrHistoryQuery
	}
	if (kind == "decisions" && (cursor.Time.IsZero() || cursor.ID == "")) || (kind == "audit" && cursor.Audit <= 0) {
		return cursor, ErrHistoryQuery
	}
	return cursor, nil
}

// Select newest rows first, bound both row count and encoded bytes, then retain
// the original chronological order within each page. History itself is untouched.
func historyPage[T any](rows []T, limit int, cursor func(T) historyCursor) ([]map[string]interface{}, *string, error) {
	result := make([]map[string]interface{}, 0, min(len(rows), limit))
	used := 2
	for i, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			return nil, nil, err
		}
		if len(result) == limit || used+len(b)+1 > historyPageBytes {
			if len(result) == 0 {
				return nil, nil, ErrHistoryRecord
			}
			next := base64.RawURLEncoding.EncodeToString(raw(cursor(rows[i-1])))
			slices.Reverse(result)
			return result, &next, nil
		}
		var value map[string]interface{}
		if err := json.Unmarshal(b, &value); err != nil {
			return nil, nil, err
		}
		result = append(result, value)
		used += len(b) + 1
	}
	slices.Reverse(result)
	return result, nil, nil
}

func (s *Service) StatePage(ctx context.Context, account string, params api.StateParams) (api.State, error) {
	limit := 20
	if params.Limit != nil {
		limit = *params.Limit
	}
	if limit < 1 || limit > 100 {
		return api.State{}, ErrHistoryQuery
	}
	dc, err := parseHistoryCursor(params.DecisionsBefore, account, "decisions")
	if err != nil {
		return api.State{}, err
	}
	ac, err := parseHistoryCursor(params.AuditBefore, account, "audit")
	if err != nil {
		return api.State{}, err
	}
	q := store.New(s.Pool)
	v, err := q.GetService(ctx, account)
	if err != nil {
		return api.State{}, err
	}
	ds, err := q.DecisionsPage(ctx, store.DecisionsPageParams{AccountID: account, BeforeTime: ts(dc.Time), BeforeID: dc.ID, PageSize: int32(limit + 1)})
	if err != nil {
		return api.State{}, err
	}
	as, err := q.AuditsPage(ctx, store.AuditsPageParams{AccountID: account, BeforeID: ac.Audit, PageSize: int32(limit + 1)})
	if err != nil {
		return api.State{}, err
	}
	decisions, nextDecision, err := historyPage(ds, limit, func(row store.RiskDecision) historyCursor {
		return historyCursor{Account: account, Kind: "decisions", Time: row.DecidedAt.Time, ID: row.DecisionID}
	})
	if err != nil {
		return api.State{}, err
	}
	audits, nextAudit, err := historyPage(as, limit, func(row store.AuditEvent) historyCursor {
		return historyCursor{Account: account, Kind: "audit", Audit: row.AuditID}
	})
	if err != nil {
		return api.State{}, err
	}
	return api.State{Target: v.Target, Changes: int(v.Changes), Decisions: decisions, Audit: audits, DecisionsNextCursor: nextDecision, AuditNextCursor: nextAudit}, nil
}
