import unittest
from metrics import summarize, generate
class MetricsTest(unittest.TestCase):
 def test_hand_calculated(self):
  data={'sessions':[{'label':y,'attackStartSeconds':0 if y else None,'events':[{'eventId':str(i),'seconds':0}]} for i,y in enumerate([1,0,1,0])]}
  pred=[{'eventId':str(i),'result':v} for i,v in enumerate(['hold','step_up','allow','allow'])]
  r=summarize(data,pred,k=3)
  self.assertEqual(r['confusion'],dict(tp=1,fp=1,fn=1,tn=1))
  self.assertEqual(r['precision'],.5);self.assertEqual(r['recall'],.5)
  self.assertEqual(r['prAucAveragePrecision'],.75)
  self.assertAlmostEqual(r['precisionAtK']['value'],.5)
  self.assertEqual(r['costs']['total'],11)
 def test_detection_delay(self):
  d={'sessions':[{'label':1,'attackStartSeconds':20,'events':[{'eventId':'a','seconds':10},{'eventId':'b','seconds':20},{'eventId':'c','seconds':40}]}]}
  p=[dict(eventId=i,result=r) for i,r in [('a','hold'),('b','allow'),('c','step_up')]]
  r=summarize(d,p)
  self.assertEqual(r['detection']['meanSeconds'],20)
  self.assertEqual(r['detection']['meanEventsAfterOnset'],1)
 def test_missing_predictions(self):
  with self.assertRaises(ValueError): summarize(generate(2),[])
 def test_deterministic(self): self.assertEqual(generate(),generate())
 def test_no_positives(self):
  d=generate(10,0);p=[dict(eventId=e['eventId'],result='allow') for s in d['sessions'] for e in s['events']]
  r=summarize(d,p);self.assertIsNone(r['recall']);self.assertIsNone(r['precision']);self.assertIsNone(r['detection']['meanSeconds'])
if __name__=='__main__': unittest.main()
