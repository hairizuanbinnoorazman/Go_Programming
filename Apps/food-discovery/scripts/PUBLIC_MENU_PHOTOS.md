Public menu-photo evidence queue
===============================

`collect-public-menu-photos.py` collects a bounded sample of ordinary public
RestaurantGuru `/menu` pages for independently reviewed, already eligible
restaurant branches. The source provides user-added menu photos, rather than
an operator guarantee of current availability. Preserve the page URL, exact
branch identity, publisher's relative photo-age text and image hash when
reviewing or importing its evidence.

The output is **an unreviewed evidence queue, not menu coverage**. The tool does
not import dishes, produce a native menu snapshot, infer halal eligibility,
share photos across branches, or change the paid OCR budget ledger. Queued
records explicitly have `coverage_contribution: 0`. A person must inspect the
actual image and verify every imported dish and price. Omit unreadable text;
label partial, historical and daily-special menus accurately. A page about a
food court does not establish a menu for its individual stalls.

Input is a JSON array (or an object with `candidates`) containing `url`,
`outlet_key`, `name`, `address`, `city`, and `match_evidence`. The latter records
the independent exact branch check. The collector accepts only normal menu
pages and explicitly labelled menu-gallery images on static menu CDNs. It
uses `public_sources.Sources` for robots checks and a minimum 1.1-second delay;
403, access challenges, robots exclusions and other errors become blockers,
without retries or alternate endpoints. It never requests `/ajax`, `/image`,
`/load-menu` or `/reviews`.

All fetched image originals are archived with AES256 encryption under the
existing private S3 evidence prefix before local OCR. The bucket must retain
all public-access blocks and encryption. The S3 config stays outside git;
never add credentials or bucket details to this document. Image hashes allow
deduplication. The collector writes only private local evidence/queue files.

Optional OCR uses a locally available Tesseract binary. The initial proof used
Ubuntu Tesseract 5.3.4 and English data extracted into `/tmp`, with no system
package changes. There are **zero paid OCR requests**. OCR has a 30-second
per-image limit and one execution thread. Confidence statistics and high
confidence word hints support inspection; they do not verify dishes. Small,
angled text and handwriting can remain poor even after local OCR. Native
imports must come from a separately reviewed snapshot, never the raw queue.
The existing cumulative paid OCR cap remains US$20 (with its existing reserve
and durable ledger); this local-only tool neither spends that budget nor resets
or bypasses the ledger. A prior paid-provider access denial must not trigger
automatic paid retries through this collector.

Example (paths to private inputs are illustrative):

```sh
PYTHONPATH=/tmp/food-expansion-python:scripts python3 scripts/collect-public-menu-photos.py \
  --candidates /tmp/reviewed-branch-candidates.json \
  --output /tmp/menu-photo-review \
  --s3-config /tmp/food-expansion/s3-config.json \
  --max-pages 30 --max-images 30 --per-page 1 \
  --tesseract-root /tmp/food-local-ocr/runtime
```

These are explicit invocation bounds, not a recurring job. Recheck the live
eligible outlet set before approving any import. Confirm changes through native
per-location coverage after import; image counts and dish associations do not
equal newly covered outlets.
