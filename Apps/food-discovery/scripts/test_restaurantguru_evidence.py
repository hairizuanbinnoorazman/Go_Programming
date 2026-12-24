import importlib.util
import pathlib
import unittest
from bs4 import BeautifulSoup

spec = importlib.util.spec_from_file_location('rg_evidence', pathlib.Path(__file__).with_name('collect-restaurantguru-evidence.py'))
rg = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rg)

class RestaurantGuruEvidenceTests(unittest.TestCase):
    def test_exact_branch_address_and_conflicting_units(self):
        outlet={'name':'Chops & Sear','city':'Singapore','address':'1 WOODLANDS SQUARE #04-01C 738099'}
        self.assertTrue(rg.name_matches('Chops and Sear Causeway Point',outlet))
        self.assertTrue(rg.address_matches('1 Woodlands Sq #04-01/04, 738099',outlet))
        self.assertFalse(rg.address_matches('1 Woodlands Sq #B1-01, 738099',outlet))
        self.assertFalse(rg.address_matches('2 Woodlands Sq',outlet))
        self.assertFalse(rg.name_matches('Different Kitchen',outlet))
    def test_platforms_and_abbreviated_counts_remain_separate(self):
        soup=BeautifulSoup('<a class="rating_list_right"><div class="left"><p>Google</p><span class="agency-count">(4.1/5)</span></div><span class="comments_count">1,514</span></a><a class="rating_list_right"><div class="left"><p>Foursquare</p><span class="agency-count">(7.7/10)</span></div><span class="comments_count">1.5k</span></a>','html.parser')
        rows=rg.summary_ratings(soup,'https://restaurantguru.com/venue',{'key':'branch'},'2026-12-24T00:00:00Z')
        self.assertEqual(rows[0]['review_count'],1514)
        self.assertEqual(rows[1]['best_rating'],10)
        self.assertEqual(rows[1]['review_count_label'],'1.5k')
        self.assertNotIn('review_count',rows[1])
        self.assertNotEqual(rows[0]['id'],rows[1]['id'])
        self.assertTrue(all('/reviews' not in row['url'] for row in rows))
    def test_only_labelled_menu_photos_are_queue_candidates(self):
        images,dates=rg.menu_images(b'<p>Menu added by users 3 months ago</p><img class="photo-link" alt="Venue menu" data-src="https://menu02.restaurantguru.com/m6/menu.jpg"><img alt="food" src="https://menu02.restaurantguru.com/m6/food.jpg"><img alt="Menu" src="https://example.com/menu.jpg">')
        self.assertEqual(images,['https://menu02.restaurantguru.com/m6/menu.jpg'])
        self.assertEqual(dates,['Menu added by users 3 months ago'])

if __name__=='__main__':unittest.main()
