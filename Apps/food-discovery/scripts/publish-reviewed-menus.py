#!/usr/bin/env python3
"""Publish a reviewed snapshot using the active gcloud identity and ingestion lease."""
import argparse
import datetime as dt
import hashlib
import importlib.util
import json
import pathlib
import secrets
import urllib.parse
import urllib.request

spec = importlib.util.spec_from_file_location("collector", pathlib.Path(__file__).with_name("collect-menu-photos.py"))
collector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(collector)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--project", required=True)
    ap.add_argument("--database", required=True)
    ap.add_argument("--file", type=pathlib.Path, required=True)
    args = ap.parse_args()
    rows = json.loads(args.file.read_text())
    if not rows:
        raise ValueError("No reviewed menus supplied")
    cloud = collector.Cloud(args.project, "")
    root = "projects/" + args.project + "/databases/" + args.database + "/documents"
    base = "https://firestore.googleapis.com/v1/" + root
    keys, ids = set(), set()
    for row in rows:
        if not row.get("id") or row["id"] in ids or not row.get("reviewed_at") or not row.get("names"):
            raise ValueError("Missing review identity or duplicate menu")
        ids.add(row["id"])
        if not row.get("outlet_keys") or not 2 <= len(row.get("items", [])) <= 500 or row.get("partial") is not True:
            raise ValueError("Reviewed source must be a scoped partial menu with at least two dishes")
        for field in ("url", "photo_url"):
            if urllib.parse.urlparse(row.get(field, "")).scheme != "https":
                raise ValueError("Reviewed menu needs HTTPS evidence")
        for item in row["items"]:
            if not item.get("name") or len(item["name"]) > 200 or item.get("currency") != "SGD" or not item.get("price"):
                raise ValueError("Invalid reviewed dish")
        keys.update(row["outlet_keys"])
    for key in keys:
        target = base + "/food_outlets/" + hashlib.sha256(key.encode()).hexdigest()
        doc = cloud.request(target, None, method="GET")
        if json.loads(doc["fields"]["json"]["stringValue"]).get("key") != key:
            raise ValueError("An outlet identity no longer matches")

    # Same lock document and schema as FireStore.acquireLease. Create fails if
    # another ingestion holds it; never replace another run's lease.
    owner = secrets.token_hex(16)
    until = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(minutes=10)).isoformat()
    lease = cloud.request(base + "/food_locks?documentId=ingestion", json.dumps({"fields": {
        "owner": {"stringValue": owner}, "until": {"timestampValue": until}}}).encode())
    try:
        writes = []
        for row in rows:
            name = root + "/food_menus/" + hashlib.sha256(row["id"].encode()).hexdigest()
            writes.append({"update": {"name": name, "fields": {"json": {"stringValue": json.dumps(row, ensure_ascii=False)}}}})
        now = collector.stamp()
        health = {"source": "Reviewed menu evidence import", "checked": now, "success": now, "status": "PARTIAL",
                  "detail": str(len(rows)) + " visually checked menu sources imported for " + str(len(keys)) + " existing outlets. Source dates, taxes and current availability require checking."}
        name = root + "/food_health/" + hashlib.sha256(health["source"].encode()).hexdigest()
        writes.append({"update": {"name": name, "fields": {"json": {"stringValue": json.dumps(health)}}}})
        cloud.request(base + ":commit", json.dumps({"writes": writes}).encode())
        print("Published", len(rows), "reviewed menu sources for", len(keys), "existing outlets")
    finally:
        query = urllib.parse.urlencode({"currentDocument.updateTime": lease["updateTime"]})
        # Firestore DELETE has an empty body; don't attempt to decode it as JSON.
        req = urllib.request.Request(base + "/food_locks/ingestion?" + query, method="DELETE",
                                     headers={"Authorization": "Bearer " + cloud.token})
        with urllib.request.urlopen(req, timeout=30):
            pass


if __name__ == "__main__":
    main()
