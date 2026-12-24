#!/usr/bin/env python3
"""Bounded monthly read-only staging, followed by one leased native writer.

New/changed Overture identities remain private review material. Only already
reviewed, unchanged GERS identities can reach the native monthly import gate.
"""
import datetime as dt
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time

TASK_SECONDS = 900
EXPORT_SECONDS = 30
STAGING_SECONDS = 120
CLEANUP_MARGIN = 45
HEALTH_SOURCE = "Overture monthly discovery"


def monthly_due(data, month):
    return not any(row.get("source") == HEALTH_SOURCE and row.get("last_success_month") == month
                   for row in data.get("health", []))


def remaining_budget(started):
    remaining = min(840, int(TASK_SECONDS - (time.monotonic() - started) - CLEANUP_MARGIN))
    if remaining < 180:
        raise RuntimeError("Insufficient task time remains for leased collection and publication")
    return remaining


def prepare_stage(binary, args, started):
    root = pathlib.Path(tempfile.mkdtemp(prefix="overture-monthly-"))
    root.chmod(0o700)
    extra = []
    try:
        subprocess.run([binary, "export-collection-input", "--out=" + str(root)],
                       timeout=EXPORT_SECONDS, check=True)
        live = root / "collection-input.json"
        data = json.loads(live.read_text())
        month = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m")
        if not monthly_due(data, month):
            print(json.dumps({"monthly_overture": "already refreshed", "month": month}), flush=True)
            shutil.rmtree(root)
            return args
        del data
        work = root / "ranges"
        approved = root / "approved.json"
        env = os.environ.copy()
        env.update(AWS_EC2_METADATA_DISABLED="true", ARROW_NUM_THREADS="1", OMP_NUM_THREADS="1")
        command = [sys.executable, str(pathlib.Path(__file__).with_name("collect-malaysia.py")),
                   "--overture", "--overture-known-only", "--live=" + str(live),
                   "--workdir=" + str(work), "--out=" + str(approved)]
        subprocess.run(command, env=env, timeout=STAGING_SECONDS, check=True)
        snapshot = json.loads(approved.read_text())
        report = snapshot.get("overture_refresh") or {}
        if report.get("provider") != "Overture" or report.get("known_only") is not True:
            raise RuntimeError("Collector did not produce a known-only monthly snapshot")
        del snapshot
        retained = root / "review"
        retained.mkdir(mode=0o700)
        for name in ("overture-review-only.json", "overture-transfer-audit.json", "overture-vetting-audit.json"):
            source = work / name
            if source.exists():
                shutil.copyfile(source, retained / name)
                (retained / name).chmod(0o600)
        if not (retained / "overture-review-only.json").exists():
            raise RuntimeError("Collector did not retain private pending-review evidence")
        # Cloud Run /tmp consumes task memory. Remove sparse ranges, footers,
        # raw catalogue input and large intermediate JSON before native Go runs.
        shutil.rmtree(work)
        live.unlink()
        extra = ["--overture-file=" + str(approved),
                 "--overture-review=" + str(retained / "overture-review-only.json")]
        print(json.dumps({"monthly_overture": "staged known-only", "report": report,
                          "elapsed_seconds": round(time.monotonic() - started, 1)}), flush=True)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        shutil.rmtree(root, ignore_errors=True)
        detail = "Monthly Overture read-only staging unavailable: " + type(exc).__name__
        print(json.dumps({"monthly_overture": "deferred", "reason": detail}), flush=True)
        extra = ["--overture-error=" + detail]
    return args + extra


def main():
    started = time.monotonic()
    binary = os.environ.get("FOOD_BINARY", "/app/food-discovery")
    args = sys.argv[1:] or ["refresh-regional", "--out=/tmp/output"]
    if args[0] == "refresh-regional" and os.environ.get("FOOD_OVERTURE_MONTHLY", "1") == "1":
        args = prepare_stage(binary, args, started)
    env = os.environ.copy()
    env["FOOD_INGEST_TIMEOUT_SECONDS"] = str(remaining_budget(started))
    print(json.dumps({"native_handoff": args[0], "deadline_seconds": int(env["FOOD_INGEST_TIMEOUT_SECONDS"]),
                      "python_staging_complete": True}), flush=True)
    os.execve(binary, [binary] + args, env)


if __name__ == "__main__":
    main()
