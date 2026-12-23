#!/usr/bin/env python3
"""Stage discovered operator menus and prepare bounded OCR/review inputs."""
import argparse
import hashlib
import importlib.util
import json
import pathlib
import subprocess
import urllib.error
import urllib.parse
import urllib.request

spec = importlib.util.spec_from_file_location("collector", pathlib.Path(__file__).with_name("collect-menu-photos.py"))
collector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(collector)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--project", required=True)
    ap.add_argument("--bucket", required=True)
    ap.add_argument("--manifest", type=pathlib.Path, required=True)
    ap.add_argument("--out", type=pathlib.Path, required=True)
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    cloud = collector.Cloud(args.project, args.bucket)
    discovery = json.loads(args.manifest.read_text())
    cloud.put_json("operator-discovery.json", discovery)
    extra, text_menus, seen = [], [], set()
    for site in discovery:
        outlets = {o["key"]: o for c in site["contexts"] for o in c["outlets"]}
        contexts = site["contexts"]
        if not contexts:
            continue
        base = dict(contexts[0], outlets=list(outlets.values()),
                    scope_note="Shared operator menu; confirm outlet-specific options and prices")
        for table in site["tables"]:
            text = "\n".join(table["rows"])
            items = collector.ocr_items({"fullTextAnnotation": {"text": text}})
            if items:
                text_menus.append(dict(base, source=table["url"], items=items, kind="Official operator menu table"))
        for image in site["images"][:5]:
            if image["url"] in seen:
                continue
            seen.add(image["url"])
            extra.append(dict(base, photo=image["url"], source=image["source"]))
        for url in site["documents"]:
            if url in seen:
                continue
            seen.add(url)
            key = hashlib.sha256(url.encode()).hexdigest()
            try:
                encoded = urllib.parse.quote(url, safe=":/%?&=#@!$'()*+,;[]")
                request = urllib.request.Request(encoded, headers={"User-Agent": "PersonalFoodDiscovery/1.0"})
                with urllib.request.urlopen(request, timeout=20) as response:
                    data = response.read(collector.MAX_IMAGE_BYTES + 1)
                if not data.startswith(b"%PDF") or len(data) > collector.MAX_IMAGE_BYTES:
                    continue
                pdf = args.out / (key + ".pdf")
                pdf.write_bytes(data)
                cloud.put("documents/" + key + ".pdf", data, "application/pdf")
                result = subprocess.run(["pdftotext", "-f", "1", "-l", "5", "-layout", str(pdf), "-"], capture_output=True, timeout=30)
                text = result.stdout.decode(errors="replace")
                cloud.put_json("document-text/" + key + ".json", {"source": url, "text": text})
                items = collector.ocr_items({"fullTextAnnotation": {"text": text}})
                if items:
                    text_menus.append(dict(base, source=url, items=items, kind="Text extracted from official operator PDF"))
                else:
                    prefix = args.out / key
                    subprocess.run(["pdftoppm", "-f", "1", "-l", "2", "-scale-to", "1800", "-jpeg", "-jpegopt", "quality=85", str(pdf), str(prefix)], capture_output=True, timeout=45, check=True)
                    for page, image in enumerate(sorted(args.out.glob(key + "-*.jpg")), 1):
                        extra.append(dict(base, photo=url + "#page=" + str(page), source=url, local_image=str(image.resolve())))
            except (OSError, ValueError, urllib.error.URLError, subprocess.SubprocessError):
                continue
    (args.out / "extra-candidates.json").write_text(json.dumps(extra, indent=2))
    (args.out / "text-menu-candidates.json").write_text(json.dumps(text_menus, indent=2))
    cloud.put_json("review/text-menu-candidates.json", text_menus)
    cloud.put_json("review/operator-photo-candidates.json", extra)
    print("Text-menu candidates:", len(text_menus), "; extra image/page candidates:", len(extra), flush=True)


if __name__ == "__main__":
    main()
