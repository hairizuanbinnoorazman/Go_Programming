import importlib.util,pathlib,unittest
from public_sources import address_match
spec=importlib.util.spec_from_file_location('guides',pathlib.Path(__file__).with_name('discover-menu-guides.py'));m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
class MatchingTests(unittest.TestCase):
 def test_brand_is_not_an_arbitrary_substring(self):
  self.assertFalse(m.brand_in_text('andes','Yat Ka Yan Dessert Menu Singapore'))
  self.assertFalse(m.brand_in_text('t cafe','Asian Market Cafe Menu Singapore'))
  self.assertFalse(m.qualified_brand('mamma mia','Mamma Mia Trattoria Menu Singapore'))
  self.assertTrue(m.qualified_brand('zus coffee','ZUS Coffee Menu Malaysia 2026'))
  self.assertTrue(m.qualified_brand('qi ji','Qiji Menu Singapore'))
  self.assertTrue(m.qualified_brand('coffee bean tea leaf','Coffee Bean and Tea Leaf Menu Malaysia'))
 def test_branch_postcodes_cannot_conflict(self):
  self.assertFalse(address_match('4 Example Street Singapore 123456',{'address':'4 Example Street Singapore 654321','city':'Singapore'}))
  self.assertFalse(address_match('4 Jalan Mutiara 50000 Kuala Lumpur',{'address':'4 Jalan Mutiara 14000 Penang','city':'Penang'}))
if __name__=='__main__':unittest.main()
