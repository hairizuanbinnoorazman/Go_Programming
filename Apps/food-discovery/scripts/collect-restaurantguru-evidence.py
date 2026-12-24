#!/usr/bin/env python3
"""Bounded ordinary-page RestaurantGuru evidence for existing public SG branches.

Discovers labelled menu-photo references without fetching images. The separate
private photo/OCR workflow must review actual dishes before any menu import.
Only visible per-platform rating summaries are extracted; no review routes,
reviewer profiles or review prose are collected.
"""
import argparse
import datetime as dt
import html
import json
import pathlib
import re
import urllib.parse

from bs4 import BeautifulSoup
from public_sources import Sources, aliases, brand, digest, jsonld, normalize


def venue_name(value):
    return ' '.join(word for word in brand(value).split() if word != 'and')


def name_matches(value, row):
    name = venue_name(value)
    return any(name == other or len(other) >= 6 and
               (name.startswith(other + ' ') or other.startswith(name + ' '))
               for other in (venue_name(v) for v in aliases(row)))


def address_words(value):
    value = html.unescape(value).lower()
    for short, full in (('rd', 'road'), ('st', 'street'), ('ave', 'avenue'),
                        ('sq', 'square'), ('dr', 'drive'), ('jln', 'jalan'),
                        ('ctrl', 'central'), ('ctr', 'centre')):
        value = re.sub(r'\b' + short + r'\b', full, value)
    return normalize(value)


def unit(value):
    found = re.search(r'#\s*(B?\d{1,2})[- ]([A-Z]?\d{1,3}[A-Z]?)', value.upper())
    if not found:
        return None
    return found[1], re.sub('[A-Z]', '', found[2]).lstrip('0') or '0'


def address_matches(address, row):
    left_unit, right_unit = unit(address), unit(row['address'])
    if left_unit and right_unit and left_unit != right_unit:
        return False
    left, right = address_words(address), address_words(row['address'])
    post_left = set(re.findall(r'\b\d{6}\b', left))
    post_right = set(re.findall(r'\b\d{6}\b', right))
    if post_left and post_right:
        return bool(post_left & post_right)
    # Exact street-number/address prefix; a broad district label cannot pass.
    left_street = address_words(address.split('#', 1)[0])
    right_street = address_words(row['address'].split('#', 1)[0])
    for shorter, longer in ((left_street, right_street), (right_street, left_street)):
        words = shorter.split()
        if len(words) >= 3 and words[0][0].isdigit() and (longer == shorter or longer.startswith(shorter + ' ')):
            return True
    return False


def source_venue(body):
    soup = BeautifulSoup(body, 'html.parser')
    nodes = [r for r in jsonld(soup) if r.get('@type') == 'Restaurant' or
             isinstance(r.get('@type'), list) and 'Restaurant' in r['@type']]
    if len(nodes) != 1:
        raise ValueError('Expected one explicit Restaurant identity')
    node = nodes[0]
    address = node.get('address') or {}
    text = ' '.join(str(address.get(k, '')) for k in ('streetAddress', 'postalCode'))
    beginning = soup.get_text(' ', strip=True)[:1800]
    closed = bool(re.search(r'permanently closed|temporarily closed|may be permanently closed', beginning, re.I))
    return soup, node.get('name', ''), html.unescape(text).strip(), closed


def summary_ratings(soup, page_url, outlet, checked):
    rows = []
    # This reads the summary already present on the ordinary venue page. It
    # never follows the anchor's /reviews/... URL.
    for node in soup.select('.rating_list_right'):
        label = node.select_one('.left p')
        value = node.select_one('.agency-count')
        count = node.select_one('.comments_count')
        if not label or not value or not count:
            continue
        hit = re.fullmatch(r'\(?\s*(\d+(?:\.\d+)?)\s*/\s*(\d+(?:\.\d+)?)\s*\)?', value.get_text(' ', strip=True))
        if not hit:
            continue
        score, best = map(float, hit.groups())
        if not 0 < score <= best:
            continue
        platform = label.get_text(' ', strip=True)
        text = count.get_text(' ', strip=True)
        if not text or text == '0':
            continue
        row = dict(id='rating-' + digest(page_url + '|' + platform + '|' + outlet['key']),
                   outlet_keys=[outlet['key']], city='Singapore', platform=platform,
                   reported_by='Restaurant Guru', rating=score, best_rating=best,
                   url=page_url, checked=checked, checked_at=checked,
                   observation_note='Platform-specific summary quoted by Restaurant Guru; no review text collected. Different platforms are not averaged.')
        if re.fullmatch(r'\d[\d,\s]*', text):
            row['review_count'] = int(re.sub(r'[,\s]', '', text))
        else:
            row['review_count_label'] = text
            row['review_count_note'] = 'Publisher display label; abbreviated values are not exact counts.'
        rows.append(row)
    return rows


def menu_images(body):
    soup = BeautifulSoup(body, 'html.parser')
    images = []
    for node in soup.select('img'):
        if 'photo-link' not in node.get('class', []) or 'menu' not in (node.get('alt', '') + ' ' + node.get('title', '')).lower():
            continue
        url = node.get('data-src') or node.get('data-original') or node.get('src', '')
        parsed = urllib.parse.urlsplit(url)
        if parsed.scheme == 'https' and re.fullmatch(r'menu\d*\.restaurantguru\.com', parsed.hostname or '') and url not in images:
            images.append(url)
    dates = re.findall(r'Menu added by users\s+((?:\d+|an?)\s+(?:minutes?|hours?|days?|weeks?|months?|years?)\s+ago|today|yesterday)', soup.get_text(' ', strip=True), re.I)
    return images[:3], ['Menu added by users ' + d[:100].strip() for d in dates[:3]]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--live', required=True)
    parser.add_argument('--urls', required=True)
    parser.add_argument('--workdir', required=True)
    parser.add_argument('--out', required=True)
    parser.add_argument('--ratings-out', required=True)
    parser.add_argument('--limit', type=int, default=30)
    args = parser.parse_args()
    if not 1 <= args.limit <= 30:
        raise ValueError('Existing-branch sample limit must be between 1 and 30')
    data = json.loads(pathlib.Path(args.live).read_text())
    targets = [r for r in data['outlets'] if r['city'] == 'Singapore' and not r.get('duplicate_of') and not r.get('excluded_reason')]
    covered = {r.get('outlet_key') for r in data.get('restaurants', []) if r.get('menu_items')}
    for chain in data.get('fast_food', []):
        covered.update(r.get('outlet_key') for r in chain.get('outlets', []) if r.get('menu_item_count'))
    fetcher = Sources(args.workdir, min_delay=1)
    candidates, ratings, held, seen, matched = [], {}, [], set(), set()
    urls = list(dict.fromkeys(json.loads(pathlib.Path(args.urls).read_text())))
    if len(urls) > 80:
        raise ValueError('URL discovery sample exceeds 80 ordinary pages')
    for page_url in urls:
        parsed = urllib.parse.urlsplit(page_url)
        if parsed.scheme != 'https' or parsed.netloc != 'restaurantguru.com' or parsed.query or parsed.fragment or any(x in parsed.path for x in ('/amp/', '/ajax/', '/image/', '/reviews', '/load-menu', '/search')):
            held.append(dict(url=page_url, reason='Not a permitted ordinary venue URL'))
            continue
        page_url = page_url.removesuffix('/menu')
        try:
            body = fetcher.get(page_url)
            soup, name, address, closed = source_venue(body)
            if closed:
                held.append(dict(url=page_url, reason='Publisher explicitly reports temporary/permanent closure'))
                continue
            matches = [r for r in targets if name_matches(name, r) and address_matches(address, r)]
            if len(matches) != 1:
                held.append(dict(url=page_url, name=name, address=address, reason='No unique compatible existing name and exact street/postal identity', matches=len(matches)))
                continue
            outlet = matches[0]
            if outlet['key'] not in matched and len(matched) >= args.limit:
                break
            matched.add(outlet['key'])
            checked = dt.datetime.fromtimestamp(fetcher.path(page_url).stat().st_mtime, dt.timezone.utc).isoformat(timespec='seconds')
            for row in summary_ratings(soup, page_url, outlet, checked):
                ratings[row['id']] = row
            if outlet['key'] in seen or outlet['key'] in covered:
                continue
            if len(candidates) >= args.limit:
                break
            menu_url = page_url + '/menu'
            if not any(a.get('href') == menu_url for a in soup.select('a[href]')):
                held.append(dict(url=page_url, reason='No ordinary public menu link exposed'))
                continue
            menu_body = fetcher.get(menu_url)
            photos, dates = menu_images(menu_body)
            if not photos:
                held.append(dict(url=menu_url, reason='No explicitly labelled static menu photo in ordinary HTML'))
                continue
            seen.add(outlet['key'])
            candidates.append(dict(outlet_key=outlet['key'], name=outlet['name'], address=outlet['address'], city='Singapore',
                                   page_url=page_url, menu_url=menu_url, image_urls=photos, menu_cache=str(fetcher.path(menu_url)),
                                   source_date_note=dates, checked_at=checked,
                                   branch_evidence=dict(publisher_name=name, publisher_address=address,
                                                        method='Unique existing name plus compatible street/postal identity; explicit unit conflicts rejected'),
                                   review_status='Unreviewed photo candidate; never menu coverage until readable dishes are reviewed'))
        except Exception as exc:
            held.append(dict(url=page_url, reason=str(exc)))
            # A denial stops the host rather than trying another path/identity.
            if getattr(exc, 'code', None) in (401, 403, 429, 500, 502, 503, 504):
                break
    pathlib.Path(args.out).write_text(json.dumps(candidates, indent=2, ensure_ascii=False))
    pathlib.Path(args.out).with_suffix('.report.json').write_text(json.dumps(dict(candidates=len(candidates), rating_observations=len(ratings), held=held), indent=2))
    pathlib.Path(args.ratings_out).write_text(json.dumps(dict(outlets=[], menus=[], ratings=list(ratings.values())), indent=2, ensure_ascii=False))
    print(json.dumps(dict(candidate_branches=len(candidates), rating_observations=len(ratings), held=len(held))))


if __name__ == '__main__':
    main()
