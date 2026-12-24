import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('photos', Path(__file__).with_name('collect-public-menu-photos.py'))
photos = importlib.util.module_from_spec(spec)
spec.loader.exec_module(photos)


class PublicPhotoTests(unittest.TestCase):
    def test_requires_reviewed_branch_and_normal_menu_page(self):
        row = dict(url='https://restaurantguru.com/Exact-Branch/menu', outlet_key='eligible-key',
                   name='Exact Branch', address='1 Published Street', city='Singapore', match_evidence='Reviewed identity')
        self.assertTrue(photos.candidate_ok(row))
        for url in ('https://restaurantguru.com/ajax/menu', 'https://restaurantguru.com/Branch/load-menu',
                    'https://restaurantguru.com/Branch/menu?token=x', 'https://other.example/Branch/menu'):
            self.assertFalse(photos.candidate_ok(dict(row, url=url)))
        self.assertFalse(photos.candidate_ok(dict(row, match_evidence='')))

    def test_excludes_food_heroes_and_non_gallery_images(self):
        html = '''<title>Branch menu</title>Menu added by users 3 months ago
        <img class="photo-link" alt="Branch menu" data-src="https://menu02.restaurantguru.com/m1/menu.jpg">
        <img class="photo-link" alt="Burger photo" data-src="https://menu02.restaurantguru.com/m1/food.jpg">
        <img alt="Branch menu" src="https://menu02.restaurantguru.com/m1/hero.jpg">
        <img class="photo-link" alt="Branch menu" src="https://restaurantguru.com/image/id">
        <img class="photo-link" alt="Branch menu" src="https://other.example/m1/menu.jpg">'''
        urls, meta = photos.menu_photos(html, 'https://restaurantguru.com/Branch/menu')
        self.assertEqual(urls, ['https://menu02.restaurantguru.com/m1/menu.jpg'])
        self.assertEqual(meta['relative_date_hints'], ['3 months ago'])

    def test_low_confidence_is_not_high_confidence_hint(self):
        data = 'conf\ttext\n95\tChicken\n23\tgarbled\n-1\t\n88\tRice\n'
        summary = photos.ocr_summary(data)
        self.assertEqual(summary['recognized_words'], 3)
        self.assertEqual(summary['review_hint'], 'Chicken Rice')
        self.assertIn('Human inspection required', summary['warning'])

    def test_high_confidence_certificate_cover_story_never_automatically_become_menus(self):
        records = []
        for text in ('Halal Certificate', 'Culinary Treasures of Singapore', 'OUR STORY fishing village'):
            tsv = 'conf\ttext\n' + '\n'.join('99\t' + word for word in text.split()) + '\n'
            records.append({'status': 'unreviewed', 'ocr': photos.ocr_summary(tsv)})
        queue = photos.queue_document(records)
        self.assertEqual(queue['coverage_contribution'], 0)
        self.assertEqual(queue['status'], 'unreviewed_evidence_only')
        self.assertNotIn('menus', queue)
        self.assertTrue(all(r['status'] == 'unreviewed' and r['ocr']['mean_word_confidence'] == 99
                            for r in queue['records']))


if __name__ == '__main__':
    unittest.main()
