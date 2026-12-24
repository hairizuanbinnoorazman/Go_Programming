import importlib.util
import pathlib
import json
import subprocess
import tempfile
import unittest
from unittest import mock


spec = importlib.util.spec_from_file_location("regional_entrypoint", pathlib.Path(__file__).with_name("regional-entrypoint.py"))
regional = importlib.util.module_from_spec(spec)
spec.loader.exec_module(regional)


class RegionalEntrypointTests(unittest.TestCase):
    def test_monthly_gate_requires_persisted_success(self):
        self.assertTrue(regional.monthly_due({"health": []}, "2027-01"))
        row = {"source": regional.HEALTH_SOURCE, "last_success_month": "2026-12"}
        self.assertTrue(regional.monthly_due({"health": [row]}, "2027-01"))
        self.assertFalse(regional.monthly_due({"health": [row]}, "2026-12"))

    def test_go_budget_includes_readonly_staging_and_cleanup(self):
        with mock.patch.object(regional.time, "monotonic", return_value=150):
            self.assertEqual(regional.remaining_budget(0), 705)
        with mock.patch.object(regional.time, "monotonic", return_value=0):
            self.assertEqual(regional.remaining_budget(0), 840)
        with mock.patch.object(regional.time, "monotonic", return_value=800):
            with self.assertRaises(RuntimeError):
                regional.remaining_budget(0)

    def test_staging_removes_large_files_before_native_handoff(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary) / "stage"
            root.mkdir()

            def run(command, **options):
                if command[1] == "export-collection-input":
                    (root / "collection-input.json").write_text('{"outlets":[],"health":[]}')
                else:
                    work = root / "ranges"
                    work.mkdir()
                    (work / "large.regional.parquet").write_bytes(b"range fixture")
                    (work / "overture-review-only.json").write_text('{"new_candidates":[]}')
                    (root / "approved.json").write_text(json.dumps({"overture_refresh": {"provider": "Overture", "known_only": True}}))

            with mock.patch.object(regional.tempfile, "mkdtemp", return_value=str(root)), mock.patch.object(regional.subprocess, "run", side_effect=run):
                args = regional.prepare_stage("native", ["refresh-regional"], regional.time.monotonic())
            self.assertFalse((root / "ranges").exists())
            self.assertFalse((root / "collection-input.json").exists())
            self.assertTrue((root / "approved.json").exists())
            self.assertTrue((root / "review" / "overture-review-only.json").exists())
            self.assertTrue(any(arg.startswith("--overture-file=") for arg in args))

    def test_failed_monthly_stage_defers_without_an_import_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = pathlib.Path(temporary) / "stage"
            root.mkdir()
            with mock.patch.object(regional.tempfile, "mkdtemp", return_value=str(root)), mock.patch.object(regional.subprocess, "run", side_effect=subprocess.TimeoutExpired("read-only export", 30)):
                args = regional.prepare_stage("native", ["refresh-regional"], regional.time.monotonic())
            self.assertFalse(root.exists())
            self.assertTrue(any(arg.startswith("--overture-error=") for arg in args))
            self.assertFalse(any(arg.startswith("--overture-file=") for arg in args))


if __name__ == "__main__":
    unittest.main()
