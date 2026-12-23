import importlib.util
import pathlib
import unittest
from unittest import mock
import urllib.error

spec = importlib.util.spec_from_file_location("collector", pathlib.Path(__file__).with_name("collect-menu-photos.py"))
collector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(collector)


class CollectionTests(unittest.TestCase):
    def test_storage_retry_does_not_retry_billable_ocr(self):
        cloud = object.__new__(collector.Cloud)
        cloud.bucket = "example-private-bucket"
        limited = urllib.error.HTTPError("https://storage.googleapis.com", 429, "rate limited", {}, None)
        cloud.request = mock.Mock(side_effect=[limited, {}])
        with mock.patch.object(collector.time, "sleep"):
            cloud.put("ledger/one.json", b"{}")
        self.assertEqual(cloud.request.call_count, 2)
        cloud.request = mock.Mock(side_effect=limited)
        with self.assertRaises(urllib.error.HTTPError):
            cloud.annotate("images/one")
        self.assertEqual(cloud.request.call_count, 1)

    def test_budget_is_bounded_without_free_tier_assumption(self):
        self.assertEqual(collector.image_limit(10), 1000)
        self.assertLessEqual(collector.image_limit(2) * collector.OCR_RATE + collector.OVERHEAD_RESERVE, 2)
        for value in [0, 1, 11, float("nan"), float("inf")]:
            with self.assertRaises(ValueError):
                collector.image_limit(value)

    def test_only_uncovered_certificate_matches_and_unique_public_photos(self):
        live = {"restaurants": [{"outlet_key": "one", "menu_items": []}, {"outlet_key": "two", "menu_items": [{"name": "Rice"}]}],
                "outlets": [{"key": "one", "number": "CERT1"}, {"key": "two", "number": "CERT2"}]}
        base = {"id": "place", "url": "https://example.com/place", "halalCert": "CERT1", "photos": ["https://example.com/photo", "https://example.com/photo", "file:///private"]}
        pages = [{"places": [base, dict(base, halalCert="CERT2"), dict(base, halalCert="OTHER")]}]
        self.assertEqual(len(collector.photo_candidates(pages, live)), 1)

    def test_no_menu_from_receipt_totals_or_one_ambiguous_pair(self):
        self.assertEqual(collector.ocr_items({"fullTextAnnotation": {"text": "Cash $20\nTotal $18\nChange $2"}}), [])
        self.assertEqual(collector.ocr_items({"fullTextAnnotation": {"text": "Chicken Rice $5.50"}}), [])
        items = collector.ocr_items({"fullTextAnnotation": {"text": "Chicken Rice $5.50\nFish Soup $6.00\nGST $1.03\nChicken Rice $5.50"}})
        self.assertEqual([r["name"] for r in items], ["Chicken Rice", "Fish Soup"])
        bare = collector.ocr_items({"fullTextAnnotation": {"text": "Chicken Rice 5.50\nFish Soup 6.00\nCaptured 2026.12.23"}})
        self.assertEqual([r["name"] for r in bare], ["Chicken Rice", "Fish Soup"])

    def test_separate_rows_are_not_combined_into_price_pairs(self):
        words = []
        for x, y, text in [(0, 0, "Chicken"), (80, 0, "Rice"), (200, 30, "$5.50")]:
            words.append({"confidence": .99, "symbols": [{"text": text}], "boundingBox": {"vertices": [{"x": x, "y": y}, {"x": x+40, "y": y+10}]}})
        result = {"fullTextAnnotation": {"pages": [{"blocks": [{"paragraphs": [{"words": words}]}]}]}}
        self.assertEqual(collector.ocr_items(result), [])


if __name__ == "__main__":
    unittest.main()
