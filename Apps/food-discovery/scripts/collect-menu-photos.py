#!/usr/bin/env python3
"""One bounded OCR run. Raw evidence goes to a private, expiring GCS bucket.

Uses the active gcloud identity; credentials never enter files or subprocess args.
This runner does not call Places or change the recurring refresh configuration.
"""
import argparse
import datetime as dt
import hashlib
import json
import math
import mimetypes
import pathlib
import re
import statistics
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request

OCR_RATE = 0.0015  # USD/image, conservatively ignoring the monthly free tier.
OVERHEAD_RESERVE = 1.0
MAX_IMAGES = 1000
MAX_IMAGE_BYTES = 2 * 1024 * 1024
MAX_STAGED_BYTES = 1024 * 1024 * 1024
PRICE = re.compile(r"(?:(?:S\$|SGD\s*|\$)\s*(\d+(?:\.\d{1,2})?)|(?<![\w.])(\d{1,3}\.\d{2})(?![\w.]))")
NON_DISH = re.compile(r"\b(?:gst|subtotal|total|cash|change|balance|payment|minimum|delivery|voucher|discount|telephone|phone|opening|copyright)\b", re.I)


def stamp():
    return dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")


def image_limit(budget):
    if not math.isfinite(budget) or budget <= OVERHEAD_RESERVE or budget > 10:
        raise ValueError("Budget must exceed the $1 reserve and be at most US$10")
    return min(MAX_IMAGES, math.floor((budget - OVERHEAD_RESERVE) / OCR_RATE))


def photo_candidates(pages, live):
    # Restrict spending to currently listed, uncovered outlets. Exact certificate
    # matching avoids assigning another business's menu based on a similar name.
    missing = {r.get("outlet_key") for r in live["restaurants"] if not r.get("menu_items")}
    keys = {}
    for outlet in live["outlets"]:
        if outlet.get("key") in missing:
            keys.setdefault(outlet.get("number"), []).append(outlet)
    result, seen = [], set()
    for page in pages:
        for place in page["places"]:
            matched = keys.get(place.get("halalCert"), [])
            if not matched:
                continue
            for photo in place.get("photos") or []:
                u = urllib.parse.urlparse(photo)
                if u.scheme != "https" or not u.hostname or u.username or photo in seen:
                    continue
                seen.add(photo)
                result.append({"photo": photo, "source": place["url"], "place_id": place["id"],
                               "certificate": place["halalCert"], "outlets": matched})
    return result


def ocr_items(response):
    """Reconstruct same-row text using OCR boxes, without guessing across rows."""
    words = []
    for page in response.get("fullTextAnnotation", {}).get("pages", []):
        for block in page.get("blocks", []):
            for paragraph in block.get("paragraphs", []):
                for word in paragraph.get("words", []):
                    if word.get("confidence", 0) < 0.85:
                        continue
                    text = "".join(s.get("text", "") for s in word.get("symbols", []))
                    vs = word.get("boundingBox", {}).get("vertices", [])
                    if not vs:
                        continue
                    xs, ys = [v.get("x", 0) for v in vs], [v.get("y", 0) for v in vs]
                    words.append((min(xs), (min(ys) + max(ys)) / 2, max(ys) - min(ys), text))
    # Keep pages separate; this runner only accepts single-frame public images.
    height = statistics.median(w[2] for w in words) if words else 0
    rows = []
    for word in sorted(words, key=lambda w: w[1]):
        if rows and abs(word[1] - rows[-1][0]) <= max(2, height * 0.4):
            rows[-1][1].append(word)
        else:
            rows.append((word[1], [word]))
    lines = [" ".join(w[3] for w in sorted(row, key=lambda w: w[0])) for _, row in rows]
    # Retain the original OCR line breaks as a fallback for simple layouts.
    lines += response.get("fullTextAnnotation", {}).get("text", "").splitlines()
    items, seen = [], set()
    for line in lines:
        start = 0
        for match in PRICE.finditer(line):
            name = line[start:match.start()].strip(" .:-|•")
            start = match.end()
            name = re.sub(r"^\d+[.)]\s*", "", name)
            amount = float(match.group(1) or match.group(2))
            if len(name) < 3 or len(name) > 100 or len(re.findall(r"[A-Za-z]", name)) < 3:
                continue
            if NON_DISH.search(name) or not 0 < amount <= 500:
                continue
            key = re.sub(r"\s+", " ", name.lower())
            if key in seen:
                continue
            seen.add(key)
            items.append({"name": name, "price": match.group(0), "currency": "SGD"})
            if len(items) >= 500:
                return items
    return items if len(items) >= 2 else []


class Cloud:
    def __init__(self, project, bucket):
        self.project, self.bucket = project, bucket
        self.token = subprocess.check_output(["gcloud", "auth", "print-access-token"], text=True).strip()

    def request(self, url, data, content_type="application/json", method="POST"):
        request = urllib.request.Request(url, data=data, method=method, headers={
            "Authorization": "Bearer " + self.token, "Content-Type": content_type,
            "X-Goog-User-Project": self.project})
        with urllib.request.urlopen(request, timeout=90) as response:
            return json.load(response)

    def put(self, name, data, content_type="application/json"):
        target = "https://storage.googleapis.com/upload/storage/v1/b/" + urllib.parse.quote(self.bucket, safe="")
        target += "/o?uploadType=media&name=" + urllib.parse.quote(name, safe="")
        for attempt in range(4):
            try:
                return self.request(target, data, content_type)
            except urllib.error.HTTPError as error:
                if error.code not in (429, 500, 503) or attempt == 3:
                    raise
                time.sleep(2 ** attempt)

    def put_json(self, name, data):
        return self.put(name, json.dumps(data, ensure_ascii=False).encode())

    def annotate(self, name):
        payload = {"requests": [{"image": {"source": {"imageUri": "gs://" + self.bucket + "/" + name}},
                                "features": [{"type": "DOCUMENT_TEXT_DETECTION"}]}]}
        return self.request("https://vision.googleapis.com/v1/images:annotate", json.dumps(payload).encode())


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--project", required=True)
    ap.add_argument("--bucket", required=True)
    ap.add_argument("--pages", type=pathlib.Path, required=True)
    ap.add_argument("--live", type=pathlib.Path, required=True)
    ap.add_argument("--workdir", type=pathlib.Path, required=True)
    ap.add_argument("--budget-usd", type=float, default=10)
    ap.add_argument("--extra-candidates", type=pathlib.Path)
    args = ap.parse_args()
    limit = image_limit(args.budget_usd)
    args.workdir.mkdir(parents=True, exist_ok=True)
    state_path = args.workdir / "run.json"
    if state_path.exists():
        state = json.loads(state_path.read_text())
        if state["budget_usd"] != args.budget_usd or state["bucket"] != args.bucket:
            raise ValueError("Resume must use the same bucket and budget")
    else:
        state = {"started": stamp(), "budget_usd": args.budget_usd, "bucket": args.bucket,
                 "overhead_reserved_usd": OVERHEAD_RESERVE, "ocr_rate_usd": OCR_RATE,
                 "requests_attempted": 0, "staged_bytes": 0, "photos": {}}
    cloud = Cloud(args.project, args.bucket)
    live = json.loads(args.live.read_text())
    pages = [json.loads(p.read_text()) for p in sorted(args.pages.glob("*.json"))]
    candidates = photo_candidates(pages, live)
    if args.extra_candidates:
        candidates += json.loads(args.extra_candidates.read_text())
    cloud.put_json("inputs/catalogue-baseline.json", live)
    cloud.put_json("inputs/photo-manifest.json", candidates)

    def checkpoint():
        state["updated"] = stamp()
        state["checkpoints"] = state.get("checkpoints", 0) + 1
        state["ocr_paid_tier_estimate_usd"] = round(state["requests_attempted"] * OCR_RATE, 6)
        state_path.write_text(json.dumps(state, indent=2))
        # Immutable checkpoints avoid GCS's per-object overwrite rate limit.
        cloud.put_json("ledger/%06d.json" % state["checkpoints"], state)

    checkpoint()
    print("Eligible public photos:", len(candidates), "; request ceiling:", limit, flush=True)
    for candidate in candidates:
        key = hashlib.sha256(candidate["photo"].encode()).hexdigest()
        if key in state["photos"]:
            continue  # A reserved request is never automatically billed twice.
        if state["requests_attempted"] >= limit:
            break
        entry = {"source": candidate["source"], "photo": candidate["photo"], "status": "downloading"}
        state["photos"][key] = entry
        try:
            if candidate.get("local_image"):
                local = pathlib.Path(candidate["local_image"]).resolve()
                if not args.extra_candidates or not local.is_relative_to(args.extra_candidates.parent.resolve()):
                    raise ValueError("Raster evidence must stay inside the supplied evidence directory")
                image = local.read_bytes()
                content_type = mimetypes.guess_type(local.name)[0] or "application/octet-stream"
            else:
                encoded = urllib.parse.quote(candidate["photo"], safe=":/%?&=#@!$'()*+,;[]")
                req = urllib.request.Request(encoded, headers={"User-Agent": "PersonalFoodDiscovery/1.0"})
                with urllib.request.urlopen(req, timeout=30) as response:
                    content_type = response.headers.get_content_type()
                    image = response.read(MAX_IMAGE_BYTES + 1)
            if not content_type.startswith("image/") or len(image) > MAX_IMAGE_BYTES:
                entry["status"] = "skipped_size_or_type"
                checkpoint()
                continue
            if state["staged_bytes"] + len(image) > MAX_STAGED_BYTES:
                entry["status"] = "staging_limit"
                checkpoint()
                break
            name = "images/" + key
            cloud.put(name, image, content_type)
            state["staged_bytes"] += len(image)
            state["requests_attempted"] += 1
            entry["status"] = "reserved"
            checkpoint()  # Reserve against the cap before the potentially billable call.
            result = cloud.annotate(name)
            cloud.put_json("ocr/" + key + ".json", result)
            local = args.workdir / (key + ".json")
            local.write_text(json.dumps({"candidate": candidate, "response": result}))
            responses = result.get("responses", [])
            first = responses[0] if responses else {}
            entry["items"] = ocr_items(first)
            entry["status"] = "ocr_error" if first.get("error") else ("menu_candidate" if entry["items"] else "no_priced_menu")
        except (urllib.error.URLError, TimeoutError) as error:
            was_reserved = entry["status"] == "reserved"
            entry["status"] = "request_failed"
            entry["error_type"] = type(error).__name__
            if isinstance(error, urllib.error.HTTPError):
                entry["http_status"] = error.code
                if error.code in (401, 403) and was_reserved:
                    checkpoint()
                    raise RuntimeError("Cloud request denied; stopped before further paid requests") from None
        checkpoint()
        if state["requests_attempted"] % 20 == 0:
            found = sum(p.get("status") == "menu_candidate" for p in state["photos"].values())
            print("OCR requests:", state["requests_attempted"], "; menu candidates:", found, flush=True)
        time.sleep(0.15)
    checkpoint()
    cloud.put_json("run.json", state)
    found = sum(p.get("status") == "menu_candidate" for p in state["photos"].values())
    print("Run complete. Requests:", state["requests_attempted"], "; menu candidates:", found,
          "; OCR paid-tier estimate USD:", state["ocr_paid_tier_estimate_usd"], flush=True)


if __name__ == "__main__":
    main()
