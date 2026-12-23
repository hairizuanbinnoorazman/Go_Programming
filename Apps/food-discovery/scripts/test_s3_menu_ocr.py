import importlib.util,io,json,pathlib,tempfile,unittest
from unittest.mock import Mock
from PIL import Image
spec=importlib.util.spec_from_file_location('s3ocr',pathlib.Path(__file__).with_name('collect-s3-menu-ocr.py'));m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
class OCRTests(unittest.TestCase):
 def test_budget_includes_prior_spending_and_reserve(self):
  n=m.image_ceiling(20,.3585);self.assertLessEqual(n*m.RATE+.3585+m.RESERVE,20)
  for v in [float('nan'),float('inf'),0,21]:
   with self.assertRaises(ValueError):m.image_ceiling(v)
 def test_prices_and_market_evidence(self):
  response={'Blocks':[{'BlockType':'LINE','Confidence':99,'Text':v} for v in ['Chicken Rice RM 12.90','Beef Noodles RM 15.90','TOTAL RM 28.80','Voucher RM 10.00']]}
  self.assertEqual(len(m.textract_items(response,'MYR')),2);self.assertEqual(m.textract_items(response,'SGD'),[])
  response['Blocks'][1]['Confidence']=80;self.assertEqual(m.textract_items(response,'MYR'),[])
 def test_reservation_precedes_paid_call_and_is_not_retried(self):
  with tempfile.TemporaryDirectory() as root:
   r=m.Run.__new__(m.Run);r.root=pathlib.Path(root);r.limit=10;r.prefix='test';r.bucket='private-test';r.state={'attempts':0,'photos':{},'staged_bytes':0};r.put=Mock();r.checkpoint=Mock()
   out=io.BytesIO();Image.new('RGB',(30,30),'white').save(out,'PNG');r.fetch=Mock();r.fetch.get.return_value=out.getvalue();r.ocr=Mock()
   def paid(**kwargs):
    self.assertEqual(r.state['attempts'],1);self.assertEqual(next(iter(r.state['photos'].values()))['status'],'reserved');self.assertTrue(r.checkpoint.called);raise TimeoutError()
   r.ocr.detect_document_text.side_effect=paid
   c={'photo':'https://example.com/menu.png','source':'https://example.com/menu','currency':'MYR','outlets':[{'key':'a','name':'A'}]}
   self.assertIsNone(r.process(c));self.assertIsNone(r.process(c));self.assertEqual(r.ocr.detect_document_text.call_count,1);self.assertEqual(r.state['attempts'],1)
 def test_s3_uploads_request_encryption(self):
  r=m.Run.__new__(m.Run);r.s3=Mock();r.bucket='private-test';r.prefix='run';r.put('image',b'bytes','image/jpeg');self.assertEqual(r.s3.put_object.call_args.kwargs['ServerSideEncryption'],'AES256')
if __name__=='__main__':unittest.main()
