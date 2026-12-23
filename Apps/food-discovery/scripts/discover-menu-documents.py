#!/usr/bin/env python3
"""Find public menu pages/images/PDFs on directory-linked operator websites.

No paid APIs. Respect robots.txt, cap page sizes, and follow at most two menu
pages per linked website. This produces review evidence, not published menus.
"""
import argparse
import concurrent.futures
import hashlib
import html.parser
import json
import pathlib
import re
import urllib.error
import urllib.parse
import urllib.request
import urllib.robotparser

MAX_BYTES = 2 * 1024 * 1024
UA = "PersonalFoodDiscovery/1.0"
MENU = re.compile(r"menu|price", re.I)


class Page(html.parser.HTMLParser):
    def __init__(self):
        super().__init__()
        self.links, self.images, self.rows = [], [], []
        self.row = None
        self.link = None

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "a" and a.get("href"):
            self.link = [a["href"], ""]
        if tag == "img":
            src = a.get("data-src") or a.get("src", "")
            if src:
                self.images.append((src, a.get("alt", "")))
        if tag == "tr":
            self.row = []

    def handle_data(self, data):
        if self.link is not None:
            self.link[1] += data
        if self.row is not None:
            self.row.append(data.strip())

    def handle_endtag(self, tag):
        if tag == "a" and self.link is not None:
            self.links.append(self.link)
            self.link = None
        if tag == "tr" and self.row is not None:
            self.rows.append(" ".join(x for x in self.row if x))
            self.row = None


def fetch(url):
    if urllib.parse.urlparse(url).scheme != "https":
        raise ValueError("Only HTTPS sources are collected")
    request = urllib.request.Request(url, headers={"User-Agent": UA})
    with urllib.request.urlopen(request, timeout=15) as response:
        data = response.read(MAX_BYTES + 1)
        if len(data) > MAX_BYTES:
            raise ValueError("Source exceeds the size bound")
        return data, response.headers.get_content_type(), response.url


def discover(website, contexts):
    result = {"website": website, "contexts": contexts, "images": [], "documents": [], "tables": [], "errors": []}
    rules = {}

    def allowed(url):
        parsed = urllib.parse.urlparse(url)
        origin = parsed.scheme + "://" + parsed.netloc
        if origin not in rules:
            try:
                body, _, _ = fetch(origin + "/robots.txt")
                robot = urllib.robotparser.RobotFileParser()
                robot.parse(body.decode(errors="replace").splitlines())
                rules[origin] = robot
            except urllib.error.HTTPError as error:
                if error.code != 404:
                    raise
                rules[origin] = None
        robot = rules[origin]
        return robot is None or robot.can_fetch(UA, url)

    try:
        queue, seen = [website], set()
        while queue and len(seen) < 3:
            url = queue.pop(0)
            if url in seen:
                continue
            seen.add(url)
            if not allowed(url):
                result["errors"].append("robots disallows a menu page")
                continue
            body, mime, final = fetch(url)
            if mime == "application/pdf" or body.startswith(b"%PDF"):
                result["documents"].append(final)
                continue
            if "html" not in mime:
                continue
            page = Page()
            page.feed(body.decode(errors="replace"))
            if page.rows:
                result["tables"].append({"url": final, "rows": page.rows})
            origin = urllib.parse.urlparse(final).netloc
            for href, label in page.links:
                target = urllib.parse.urljoin(final, href).split("#")[0]
                parsed = urllib.parse.urlparse(target)
                if parsed.scheme != "https" or not MENU.search(href + " " + label):
                    continue
                if parsed.path.lower().endswith(".pdf"):
                    if allowed(target):
                        result["documents"].append(target)
                elif parsed.netloc == origin and target not in seen:
                    queue.append(target)
            for src, alt in page.images:
                target = urllib.parse.urljoin(final, src)
                if not MENU.search(src + " " + alt) or re.search(r"logo|icon|\.svg", src + " " + alt, re.I):
                    continue
                if target.startswith("https://") and allowed(target):
                    result["images"].append({"url": target, "source": final})
    except Exception as error:
        result["errors"].append(type(error).__name__)
    result["documents"] = list(dict.fromkeys(result["documents"]))[:5]
    return result


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--pages", type=pathlib.Path, required=True)
    ap.add_argument("--live", type=pathlib.Path, required=True)
    ap.add_argument("--out", type=pathlib.Path, required=True)
    args = ap.parse_args()
    live = json.loads(args.live.read_text())
    missing = {r.get("outlet_key") for r in live["restaurants"] if not r.get("menu_items")}
    by_cert = {}
    for outlet in live["outlets"]:
        if outlet.get("key") in missing:
            by_cert.setdefault(outlet["number"], []).append(outlet)
    websites = {}
    for path in sorted(args.pages.glob("*.json")):
        for place in json.loads(path.read_text())["places"]:
            site = place.get("website")
            matched = by_cert.get(place.get("halalCert"), [])
            if site and site.startswith("https://") and matched:
                contexts = websites.setdefault(site, {})
                contexts[place["halalCert"]] = {"certificate": place["halalCert"], "source": place["url"], "place_id": place["id"], "outlets": matched}
    args.out.mkdir(parents=True, exist_ok=True)
    print("Checking", len(websites), "linked operator websites", flush=True)
    results = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        futures = [pool.submit(discover, website, list(contexts.values())) for website, contexts in websites.items()]
        for future in concurrent.futures.as_completed(futures):
            result = future.result()
            results.append(result)
            key = hashlib.sha256(result["website"].encode()).hexdigest()
            (args.out / (key + ".json")).write_text(json.dumps(result))
            if len(results) % 10 == 0:
                print("Websites checked:", len(results), flush=True)
    (args.out / "manifest.json").write_text(json.dumps(results, indent=2))
    print("Discovery complete; images:", sum(len(r["images"]) for r in results),
          "PDFs:", sum(len(r["documents"]) for r in results), flush=True)


if __name__ == "__main__":
    main()
