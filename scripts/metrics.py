"""Synthetic session benchmark. Python standard library only."""
import argparse, json, random, subprocess, statistics
from pathlib import Path


def generate(count=1000, prevalence=0.05, seed=42):
    if count < 2 or not 0 <= prevalence <= 1:
        raise ValueError("count >= 2 and prevalence in [0,1] required")
    rng = random.Random(seed)
    labels = [1] * round(count * prevalence) + [0] * (count-round(count*prevalence))
    rng.shuffle(labels)
    rows = []
    # Labels describe the scenario's actor, independently of detector output.
    for i, attack in enumerate(labels):
        kind = rng.choice(['sim_takeover', 'stolen_session', 'masked_device'] if attack else
                          ['ordinary', 'ordinary', 'ordinary', 'replacement', 'travel', 'new_phone', 'missing_signal'])
        events = []
        for j in range(6):
            sim, teleport, device, attestation = False, False, 'known', 'demo-valid'
            if j >= 2:
                sim = kind in ('sim_takeover', 'replacement', 'masked_device')
                teleport = kind in ('sim_takeover', 'travel', 'masked_device')
                device = 'new' if kind in ('sim_takeover', 'new_phone') else 'known'
                if kind == 'missing_signal': sim = None
            events.append(dict(eventId=f'demo-{i}-event-{j}', seconds=j*10,
                               simChanged=sim, teleportation=teleport, device=device,
                               attestation=attestation))
        rows.append(dict(sessionId=f'demo-session-{i:06}', scenario=kind, label=attack,
                         attackStartSeconds=20 if attack else None, events=events))
    return dict(schemaVersion=1, synthetic=True, seed=seed, requestedPrevalence=prevalence, sessions=rows)


def ratio(a,b):
    return a/b if b else None


def summarize(data, predictions, k=100, fp_cost=1, fn_cost=10):
    sessions=data['sessions']
    expected={e['eventId'] for s in sessions for e in s['events']}
    if len(expected)!=sum(len(s['events']) for s in sessions): raise ValueError('duplicate event IDs')
    byid={p['eventId']:p for p in predictions}
    if len(byid)!=len(predictions) or set(byid)!=expected: raise ValueError('predictions must match all event IDs exactly')
    if k<1 or fp_cost<0 or fn_cost<0: raise ValueError('invalid k or costs')
    scores=[]; delays=[]; event_delays=[]; outcomes={x:0 for x in ('allow','step_up','hold')}
    for s in sessions:
        y=s['label']
        if y not in (0,1) or not s['events']: raise ValueError('invalid session')
        relevant=[e for e in s['events'] if not y or e['seconds']>=s['attackStartSeconds']]
        if not relevant: raise ValueError('attack has no observed post-onset events')
        values=[]; first=None
        for index,e in enumerate(relevant):
            decision=byid[e['eventId']]['result']
            if decision not in outcomes: raise ValueError('invalid decision')
            outcomes[decision]+=1
            values.append({'allow':0,'step_up':1,'hold':2}[decision])
            if decision!='allow' and first is None: first=(e['seconds'],index)
        scores.append((max(values), y))
        if y and first is not None:
            delays.append(first[0]-s['attackStartSeconds']); event_delays.append(first[1])
    tp=sum(y==1 and v>0 for v,y in scores); fp=sum(y==0 and v>0 for v,y in scores)
    fn=sum(y==1 and v==0 for v,y in scores); tn=sum(y==0 and v==0 for v,y in scores)
    positives=tp+fn; n=len(scores)
    # Group ties: PR-AUC is non-interpolated average precision.
    ap=0.; cumulative_p=0; cumulative_n=0; previous_recall=0.
    for score in sorted({v for v,y in scores},reverse=True):
        group=[y for v,y in scores if v==score]
        cumulative_p+=sum(group); cumulative_n+=len(group)
        recall=ratio(cumulative_p,positives)
        if recall is not None:
            ap+=(recall-previous_recall)*cumulative_p/cumulative_n; previous_recall=recall
    actual_k=min(k,n); remaining=actual_k; expected_hits=0.
    for score in sorted({v for v,y in scores},reverse=True):
        group=[y for v,y in scores if v==score]; take=min(remaining,len(group))
        expected_hits+=take*sum(group)/len(group); remaining-=take
    return dict(scope='offline policy; synthetic sessions; not end-to-end or real-world accuracy',
        sessions=n, prevalence=ratio(positives,n), confusion=dict(tp=tp,fp=fp,fn=fn,tn=tn),
        precision=ratio(tp,tp+fp), recall=ratio(tp,positives), falseRestrictionRate=ratio(fp,fp+tn),
        prAucAveragePrecision=ap if positives else None,
        precisionAtK=dict(requestedK=k,effectiveK=actual_k,value=ratio(expected_hits,actual_k),ties='expected random ordering within score ties'),
        detection=dict(detected=tp,missed=fn,meanSeconds=statistics.mean(delays) if delays else None,
                       meanEventsAfterOnset=statistics.mean(event_delays) if event_delays else None),
        decisions=outcomes, costs=dict(falsePositive=fp_cost,falseNegative=fn_cost,total=fp*fp_cost+fn*fn_cost,
                                      per10000Sessions=ratio((fp*fp_cost+fn*fn_cost)*10000,n)))


def main():
    parser=argparse.ArgumentParser(description=__doc__); sub=parser.add_subparsers(dest='command',required=True)
    g=sub.add_parser('generate'); g.add_argument('--count',type=int,default=1000); g.add_argument('--prevalence',type=float,default=.05); g.add_argument('--seed',type=int,default=42); g.add_argument('--output',required=True)
    e=sub.add_parser('evaluate'); e.add_argument('--data',required=True); e.add_argument('--predictions',required=True); e.add_argument('--output',required=True); e.add_argument('--k',type=int,default=100); e.add_argument('--fp-cost',type=float,default=1); e.add_argument('--fn-cost',type=float,default=10)
    a=parser.parse_args()
    if a.command=='generate': result=generate(a.count,a.prevalence,a.seed)
    else: result=summarize(json.loads(Path(a.data).read_text()),[json.loads(x) for x in Path(a.predictions).read_text().splitlines() if x.strip()],a.k,a.fp_cost,a.fn_cost)
    target=Path(a.output); target.parent.mkdir(parents=True,exist_ok=True); target.write_text(json.dumps(result,indent=2,allow_nan=False)+'\n')

if __name__=='__main__': main()
