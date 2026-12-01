-- Replay the original synthetic pair with fresh event times via collector -file.
-- A first event left by an interrupted refresh also selects its account.
SET ROLE antifraud_runtime;
WITH candidates AS (
  SELECT account_id, date_trunc('hour', CURRENT_TIMESTAMP) AS anchor
  FROM subscriber_profile
  WHERE account_id IN ('demo-fraud','demo-legal','demo-clean')
    AND ((snapshot->>'occurredAt')::timestamptz < now() - interval '23 hours'
         OR snapshot->>'eventId' LIKE 'stand-refresh:%:1')
), pairs AS (
  SELECT c.*, r.*, row_number() OVER (PARTITION BY c.account_id ORDER BY r.event_time, r.event_id) AS n,
         max(r.event_time) OVER (PARTITION BY c.account_id) AS latest
  FROM candidates c CROSS JOIN LATERAL (
    SELECT sim_id,cell_id,lat,lon,event_time,event_id FROM sim_registration
    WHERE account_id=c.account_id ORDER BY event_time,event_id LIMIT 2
  ) r
)
SELECT coalesce(json_agg(json_build_object(
  'id',format('stand-refresh:%s:%s:%s',account_id,extract(epoch FROM anchor)::bigint,n),
  'account',account_id,'source','synthetic-network','schemaVersion',1,'sim',sim_id,
  'cell',cell_id,'lat',lat,'lon',lon,'occurredAt',anchor-(latest-event_time)
) ORDER BY account_id,n),'[]'::json) FROM pairs;
