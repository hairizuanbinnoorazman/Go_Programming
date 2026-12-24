#!/usr/bin/env python3
"""Collect reviewed RestaurantGuru branch menu photos into a private OCR review queue.

Input is a JSON list (or {"candidates": [...]}) of independently reviewed
{url, outlet_key, name, address, city, match_evidence} records. This tool never
imports menus or marks a queued image as coverage. It makes no paid OCR calls.
"""
import argparse
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
from urllib.parse import urlparse, urljoin

from bs4 import BeautifulSoup
from public_sources import Sources, stamp


def candidate_ok(row):
    parsed = urlparse(row.get('url', ''))
    return (parsed.scheme == 'https' and parsed.hostname == 'restaurantguru.com'
            and not parsed.query and not parsed.fragment
            and re.fullmatch(r'/[^/]+/menu', parsed.path) is not None
            and parsed.path.split('/')[1].lower() not in ('ajax', 'image', 'load-menu', 'reviews')
            and all(isinstance(row.get(k), str) and row[k].strip()
                    for k in ('outlet_key', 'name', 'address', 'city', 'match_evidence')))


def menu_photos(html, page_url):
    soup = BeautifulSoup(html, 'html.parser')
    found = []
    for image in soup.select('img.photo-link'):
        # Only the publisher's labelled menu gallery, never food/hero/review photos.
        if not re.search(r'\bmenu\b', image.get('alt', ''), re.I):
            continue
        url = urljoin(page_url, image.get('data-src') or image.get('src') or '')
        parsed = urlparse(url)
        if (parsed.scheme == 'https' and parsed.hostname
                and re.fullmatch(r'menu\d+\.restaurantguru\.com', parsed.hostname)
                and re.fullmatch(r'/m\d+/[^/]+\.(?:jpg|jpeg|png|webp)', parsed.path, re.I)
                and not parsed.query and url not in found):
            found.append(url)
    text = soup.get_text(' ', strip=True)
    ages = list(dict.fromkeys(re.findall(
        r'Menu added by users\s+((?:\d+|a|an)\s+(?:days?|weeks?|months?|years?)\s+ago)', text)))
    # Preserve surrounding source text rather than guessing an absolute photo date.
    start = text.find('Menu versions')
    context = text[start:start + 1200] if start >= 0 else text[:1200]
    return found, {'page_title': soup.title.get_text(strip=True) if soup.title else '',
                   'publisher_date_context': context, 'relative_date_hints': ages}


def ocr_summary(tsv):
    words = []
    for row in csv.DictReader(io.StringIO(tsv), delimiter='\t'):
        try:
            conf = float(row['conf'])
        except (KeyError, ValueError, TypeError):
            continue
        text = row.get('text', '').strip()
        if text and conf >= 0:
            words.append((text, conf))
    high = [text for text, conf in words if conf >= 85 and re.search(r'[A-Za-z]{2,}|\d', text)]
    return {'recognized_words': len(words), 'high_confidence_words': len(high),
            'mean_word_confidence': round(sum(c for _, c in words) / len(words), 1) if words else 0,
            'review_hint': ' '.join(high)[:1600],
            'warning': 'OCR confidence is not verification. Human inspection required for every imported dish and price.'}


def queue_document(records):
    return {'checked': stamp(), 'status': 'unreviewed_evidence_only',
            'paid_ocr_requests': 0, 'coverage_contribution': 0, 'records': records}


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--candidates', required=True)
    p.add_argument('--output', required=True)
    p.add_argument('--s3-config', required=True)
    p.add_argument('--max-pages', type=int, default=30)
    p.add_argument('--max-images', type=int, default=30)
    p.add_argument('--per-page', type=int, default=2)
    p.add_argument('--image-offset', type=int, default=0, help='Skip already reviewed gallery images without fetching them')
    p.add_argument('--tesseract-root', help='Optional extracted /tmp runtime containing usr/bin/tesseract')
    args = p.parse_args()
    if not (1 <= args.max_pages <= 30 and 1 <= args.max_images <= 60 and 1 <= args.per_page <= 3 and 0 <= args.image_offset <= 60):
        p.error('Bounded limits: 1–30 pages, 1–60 images, 1–3 images per page')
    import boto3
    from PIL import Image
    output = Path(args.output)
    output.mkdir(parents=True, exist_ok=True, mode=0o700)
    output.chmod(0o700)
    config = json.loads(Path(args.s3_config).read_text())
    s3 = boto3.client('s3', region_name=config['region'])
    if not all(s3.get_public_access_block(Bucket=config['bucket'])['PublicAccessBlockConfiguration'].values()):
        raise RuntimeError('Private storage controls are incomplete')
    s3.get_bucket_encryption(Bucket=config['bucket'])
    source = Sources(output / 'pages', min_delay=1.1)
    loaded = json.loads(Path(args.candidates).read_text())
    candidates = loaded.get('candidates', []) if isinstance(loaded, dict) else loaded
    queue, seen, image_count = [], set(), 0
    def save():
        (output / 'review-queue.json').write_text(json.dumps(queue_document(queue), indent=2))
    for row in candidates[:args.max_pages]:
        entry = {'candidate': row, 'checked': stamp(), 'status': 'unreviewed', 'photos': []}
        queue.append(entry)
        if not candidate_ok(row):
            entry.update(status='rejected', reason='Missing reviewed branch identity or unsupported ordinary menu URL')
            save()
            continue
        try:
            urls, metadata = menu_photos(source.get(row['url']), row['url'])
            entry.update(metadata)
            for url in urls[args.image_offset:args.image_offset + args.per_page]:
                if image_count >= args.max_images:
                    break
                photo = {'url': url, 'status': 'unreviewed'}
                entry['photos'].append(photo)
                image_count += 1
                try:
                    body = source.get(url)  # CDN has its own robots check; no retries/challenge bypass.
                    digest = hashlib.sha256(body).hexdigest()
                    image = Image.open(io.BytesIO(body))
                    image.verify()
                    photo.update(sha256=digest, bytes=len(body))
                    local = output / (digest + '.image')
                    local.write_bytes(body)
                    key = config['prefix'].rstrip('/') + '/manual-review/originals/' + digest
                    # Store privately before any OCR. No ACL or paid-provider request is made.
                    s3.put_object(Bucket=config['bucket'], Key=key, Body=body, ServerSideEncryption='AES256')
                    photo.update(private_s3_key=key, local_path=str(local), archived_at=stamp())
                    if digest in seen:
                        photo.update(status='duplicate_image_review_required')
                        continue
                    seen.add(digest)
                    if args.tesseract_root:
                        runtime = Path(args.tesseract_root)
                        env = dict(os.environ, LD_LIBRARY_PATH=str(runtime / 'usr/lib/x86_64-linux-gnu'),
                                   TESSDATA_PREFIX=str(runtime / 'usr/share/tesseract-ocr/5/tessdata'), OMP_THREAD_LIMIT='1')
                        prefix = output / digest
                        try:
                            result = subprocess.run([str(runtime / 'usr/bin/tesseract'), str(local), str(prefix),
                                                     '--psm', '11', 'txt', 'tsv'], env=env,
                                                    capture_output=True, timeout=30)
                            if result.returncode == 0:
                                photo['ocr'] = ocr_summary(prefix.with_suffix('.tsv').read_text())
                            else:
                                photo['ocr_error'] = 'Local OCR failed; manual review only'
                        except subprocess.TimeoutExpired:
                            photo['ocr_error'] = 'Local OCR 30-second limit reached; manual review only'
                except Exception as error:
                    photo.update(status='blocked', error=str(error)[:250])
            if not urls:
                entry.update(status='no_labelled_menu_photos')
        except Exception as error:
            entry.update(status='blocked', error=str(error)[:250])
        save()
    save()
    print(json.dumps({'pages': len(queue), 'image_attempts': image_count, 'unique_images': len(seen),
                      'queue': str(output / 'review-queue.json'), 'paid_ocr_requests': 0}))


if __name__ == '__main__':
    main()
