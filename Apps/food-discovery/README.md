# Food discovery in Go

A Go food discovery tool covering Singapore, Kuala Lumpur, Penang and Johor Bahru. It preserves RSS/Atom ingestion, conditional caching, MUIS watchlist searches, evidence imports, restaurant curation, chain exclusions, seasonal products, source health, offline HTML, and JSON exports. Menu dish search, sourced opening-date sorting and Google Maps links are included. No food API keys are required. Paid image OCR is optional and disabled by default.

The database is **Firestore Native**, accessed by the Go server using Application Default Credentials. Cloud Run has zero minimum instances. There is no provisioned SQL server. Cloud Scheduler triggers the refresh job every Sunday at 08:00 Asia/Singapore; no container runs continuously for scheduling. Firestore storage, reads and writes, container image storage, and builds can incur charges. Opening the dashboard can start a cold instance.

The checked-in `seed.json` migrates all saved records from the original SQLite database: 22 article leads, 204 outlet observations, one scoped evidence record, seven source health entries and six cached responses. No SQLite or Python runtime is required. The migrated dashboard has the same 104 restaurant cards before subsequent refreshes.

## Local development

Requires Go 1.26 and Google Cloud CLI. The local `.env` already selects the requested project; it is ignored by Git and excluded from container/build uploads. Copy `.env.example` when setting up another checkout.

```sh
cd food-discovery
source .env
gcloud auth application-default login
go run . import-seed
go run . serve
# Visit http://localhost:8080
```

Alternatively, use the Firestore emulator without touching cloud data:

```sh
# Separate terminal, requires the gcloud Firestore emulator component and Java:
gcloud emulators firestore start --host-port=127.0.0.1:8085
```

```sh
source .env
export FIRESTORE_EMULATOR_HOST=127.0.0.1:8085
export FIRESTORE_DATABASE='(default)'
go run . import-seed
go run . serve
```

The emulator is for testing; its records are not durable. Unset `FIRESTORE_EMULATOR_HOST` before connecting to the cloud.

## Commands

```sh
go run . refresh
go run . refresh-menus
go run . refresh-fast-food
go run . refresh-regional
go run . refresh-ratings
go run . import-catalogue --file=snapshot.json
go run . render --out=output
go run . import-evidence --file=evidence.json
go run . import-seed --file=seed.json
go run . probe
```

`serve` is the default command. It serves `/`, `/index.html`, `/digest.json` and `/health`, listening on `0.0.0.0:$PORT` (8080 by default). The dashboard and JSON export are publicly accessible. The HTTP service exposes no write endpoints. It caches dashboard database reads for up to one minute per instance. `/health` checks process liveness. Open `output/index.html` offline after exporting.

Commands support `--root` for the configuration directory and `--out` for generated files. Refresh accepts `--config`. Imports are repeatable: existing seed records are preserved; exact evidence duplicates, including migrated evidence, are ignored. All evidence records are validated before writes start. Database operations across multiple records are resumable, not one atomic import.

## Cloud Run deployment

```sh
source .env
./scripts/deploy.sh
./scripts/open.sh
# Optional local proxy; the deployed Cloud Run URL is also publicly accessible.
```

The deployment script enables required APIs, creates a separate named Firestore Native database in the configured region, exempts stored JSON fields from indexing, creates an Artifact Registry repository and two runtime service identities, builds a container with Cloud Build, creates the seed/refresh jobs, imports the original records, and deploys a public Cloud Run service. It does not change the existing default database. New databases have deletion protection enabled.

The web identity has `roles/datastore.viewer`; jobs have `roles/datastore.user`. Both role bindings are conditional on this app's named database. The deployer needs permissions to enable APIs, manage Firestore databases and index exemptions, manage Artifact Registry and service identities/IAM bindings, build images, and deploy/invoke Cloud Run resources. The project's Cloud Build identity needs permission to push images to the repository and write build logs. No service-account keys are embedded.

The service has minimum instances 0, maximum 10, request-based CPU, concurrency 40 and 512 MiB memory. Jobs run manually, through the weekly full refresh, through regional discovery at 06:00, or through event/seasonal discovery at 07:00 Asia/Singapore, with one task, no retries and a 10-minute timeout. A Firestore lease prevents overlapping ingestion jobs. Dashboard requests never trigger feed refreshes.

```sh
./scripts/refresh.sh
```

This runs collection on demand. Changes become visible within one minute. To update curated restaurants or manually sourced seasonal seeds, edit their JSON files and redeploy. Dated limited-time food announcements and public event listings also have automatic discovery. Repeated seed jobs never replace newer observations. The weekly full refresh and daily discovery schedulers are installed by the deployment scripts. Calendar subscriptions are available at `/events.ics`; personal notification delivery is not configured.

## Weekly refresh

The enabled Cloud Scheduler job invokes the existing Cloud Run refresh job every Sunday at **08:00 Singapore time** (`0 8 * * 0`, `Asia/Singapore`). The refresh collects feeds, MUIS observations and configured official menus. It does not depend on anyone visiting the website. Manual refresh remains available with `./scripts/refresh.sh`.

```sh
./scripts/schedule-refresh.sh
```

The schedule and timezone come from `REFRESH_SCHEDULE` and `REFRESH_TIMEZONE` in `.env`. The helper creates or updates the schedule. The deploy script reapplies it when `REFRESH_SCHEDULE` is set. Its dedicated identity has permission to invoke only the refresh job and has no database access. The target is Google's Cloud Run jobs API, authenticated using OAuth. No web refresh endpoint is exposed. Scheduler retries are disabled; the existing ingestion lease prevents overlapping jobs. See [Google's scheduling documentation](https://cloud.google.com/run/docs/execute/jobs-on-schedule).

## Menu collection and dish search

`menu-sources.json` maps restaurant names to public operator and attributed publisher menu URLs and CSS extraction rules. The collector fetches their HTML, extracts actual dish names and any published prices, follows bounded same-origin pagination where configured, and stores the result in Firestore. Daily collection has a three-minute budget and rotates least-recently-attempted sources so unavailable pages do not block the remaining sources. This HTML collection uses no paid API.

The collector honors robots.txt, uses the existing 24-hour conditional HTTP cache, pauses between fresh pagination requests and limits each source to five pages and 500 unique dishes. Menu records retain source URLs, currency, retrieval/check dates, completeness and restaurant-name scope. An unavailable site, robots prohibition or parsing failure appears in source health and retains the previous successful menu. A pagination limit marks the result PARTIAL. Old cache chunks are retained as described below.

Menus are shared across records with the same name, ignoring only case and extra whitespace. A source can list explicit aliases in `names` and independently established chain identities in `brands`; it can set `branch` to an exact outlet address to override a shared menu for that branch. Shared snapshots stay shared even when their current outlet keys are saved. Country and currency guards prevent sharing Singapore menus with Malaysian outlets. Menu records do not change halal suitability claims or opening dates. Prices are source observations; options, taxes, service charges and branch availability must be checked at the official menu.

Dish search includes collected menu item names. Cards show searchable dishes, published prices, source links and retrieval dates. “With menus” filters the list to covered restaurants. Coverage is incomplete; most stalls do not yet have a configured official menu source. Image-only menus, PDFs, JavaScript-only menus and private ordering APIs are not extracted by this version. Site markup changes may require updating the configured selectors.

## Sorting and locations

The default sort is newest **known opening date** first. Unknown opening dates follow, sorted by first discovery where available and then by name. The other choices are newest discovery and name A–Z. Article publication dates, menu retrieval dates and directory observations never become opening dates.

Add exact outlet dates in `openings.json` using `name`, `city`, `address`, `opening_date` (YYYY-MM-DD), `opening_url`, and optional `opening_note`. The identity must match the outlet's name, city and address. A curated restaurant may also carry `opening_date` and `opening_url` directly. Dates require an HTTP(S) source URL. The initial record is the reported official opening of WOKE Compass One on 2024-04-01, distinct from its earlier soft launch. Other outlets retain unknown dates.

MUIS supplies outlet addresses, often including mall and unit numbers. Curated places retain their independently sourced location information. Each restaurant has a [Google Maps search URL](https://developers.google.com/maps/documentation/urls/get-started), requiring no API key: name plus full address and city when known, or name plus city when an address is unconfirmed. These are searches, not independently verified Place IDs or live geocoding. An optional curated `maps_place_id` can anchor a known listing. Branch locations remain separate even when their menu is shared.

## Custom domain

For a custom hostname such as `food.example.com`, verify ownership of the base domain and create a Cloud Run mapping. Its DNS configuration uses the following record at the DNS provider:

| Type | Host | Target | TTL |
| --- | --- | --- | --- |
| CNAME | `food` | `ghs.googlehosted.com` | Automatic or 300 seconds |

Use the DNS records returned for your mapping. DNS alone pointing to the `run.app` hostname does not configure custom-hostname routing and HTTPS. After the change propagates, Google provisions and renews the certificate automatically; provisioning usually takes about 15 minutes but can take up to 24 hours.

The hostname is set through `CUSTOM_DOMAIN` in `.env`. Create or inspect the mapping with:

```sh
./scripts/map-domain.sh
```

The script reads project, region, service and hostname from environment variables and refuses to replace a mapping belonging to another service. The mapping survives normal image deployments. Direct Cloud Run domain mappings are available in this deployment's region but remain Preview; Google recommends a global external Application Load Balancer for production. See [Google's custom-domain documentation](https://cloud.google.com/run/docs/mapping-custom-domains).

## Data and behavior

### Expanded directory and the 80% menu target

`directory_snapshot_url` imports eating-establishment records from the attributed community mirror of MUIS. Central kitchens and catering companies are excluded. This is broader than the keyword watchlist, but is not a claim to include every Singapore restaurant or to verify every certificate in real time. Saved source, certificate number, address and observation date stay attached to each outlet.

`public_menu_api` follows the documented public MuslimOwned.sg halal catalogue pagination. Menu records attach by certificate identity rather than similar names. Only explicit dish/price lines count; placeholders such as “No published price list found yet” do not. Third-party prices are labelled and can differ from dine-in prices. Source refreshes retain existing menus when a provider fails.

`go run . refresh-catalogue` imports the broad directory and public menus; the regular `refresh` also includes these steps. Bulk writes preserve first-observation dates and use the existing ingestion lease. Source errors and partial coverage appear in source health. `/digest.json` includes `coverage` with the outlet denominator, menus, percentage, target and remaining outlet count. The target remains **80%**; importing the directory does not imply the target has been met.

The dashboard renders 60 result cards per page while retaining search over all saved records. Menu metadata avoids duplicating the full dish list inside every source reference. Individual menu items remain in each restaurant's `menu_items`; top-level menu records expose `item_count`, with the aggregate in `menu_item_count`.

Optional photo OCR uses Cloud Vision with the runtime identity, without embedded keys. `OCR_IMAGE_LIMIT=0` disables it; a positive value caps new public-photo checks per run at at most 1,000. OCR results are cached by photo URL. Only photos with at least two same-line dish/currency/price pairs produce a partial menu, labelled as machine transcription with the original photo linked. Food photographs without readable menu prices never count. No Google Places photo collection is performed by this adapter.

Vision usage can incur charges. The deployment helper enables Vision and permits the job identity to use APIs when OCR is enabled. Credentials and local account/project configuration remain excluded from Git and build uploads. The public catalogue and OCR cannot guarantee 80% coverage: unavailable menus remain an explicit backlog.

For a one-off paid run, `scripts/collect-menu-photos.py` stages inputs, OCR results, immutable spending checkpoints and review snapshots in a supplied private bucket. It uses the active `gcloud` identity, reserves US$1 for storage/operations, assumes the paid OCR tier without free credits, and limits a run to 1,000 OCR images and a budget of at most US$10. Request reservations are checkpointed before each billable call; resuming the same work directory skips reserved/completed images. Storage retries do not retry OCR calls. Configure the bucket with uniform access, public-access prevention, a seven-day delete lifecycle and soft delete disabled. Bucket names and project settings stay outside Git.

`scripts/discover-menu-documents.py` checks directory-linked operator websites with robots policies and page-size limits. `scripts/prepare-menu-evidence.py` stages PDFs, extracts available text without paid OCR and rasterizes at most two image-only pages per PDF. Raw OCR is a review queue: column collisions, superscript prices and promotional text can be wrong. Publish only a checked snapshot through `go run . import-menus --file=...` (application-default credentials) or `scripts/publish-reviewed-menus.py` (active `gcloud` identity). Both paths verify existing outlet identities and use the ingestion lease. This workflow does not enable recurring paid collection or collect Google Places content.

### Fast-food coverage and source merging

Eatbook's main feed remains configured. Its verified Johor Bahru category feed adds city-specific leads at `https://eatbook.sg/category/johor-bahru/feed/`. Feeds supply research leads; they do not automatically create restaurant cards or establish halal suitability.

`fast-food-sources.json` tracks 20 Singapore and 14 Malaysian chain records, with explicit aliases, official websites and attributed halal references. The **Fast-food chains** list combines each chain's sources and MUIS outlet observations into one record per market. Malaysia's target cities are KL, Penang and Johor Bahru; these are areas to check, not a claim that every chain operates in every city. Pending and historical certification evidence is labelled. Individual outlet certificates still need current verification. This watchlist is not an exhaustive halal register.

The Singapore MUIS watchlist now searches the tracked chain names as well as the original food keywords. The directory can return partial results; returned outlets remain separate within each chain card. Malaysian outlets are not inferred from Singapore certification.

`refresh` checks each chain website, respecting robots.txt, using the existing cache and an eight-second budget per source. It collects text/image-alt announcement links as review leads and combines them with matching publisher feed articles. Failures retain prior links and appear in source health. Access challenges, JavaScript-only pages, image-only advertising, apps and social posts may require manual review. A successful page check does not mean its full menu or all offers were collected. The isolated command is `go run . refresh-fast-food`.

**Seasonal fast food** groups products by chain and market, merging duplicate item reports into multiple references on one product. Different products remain listed inside that single chain card, and the city filter respects each product's scope. `seasonal.json` now includes Singapore's Maple BBQ burgers, KFC's dated Doom menu, and Malaysia's limited-run Choco McGriddles. Unpublished closing dates remain unknown. Generic discounts, merchandise and new permanent menu items do not qualify by themselves. Dated article announcements with explicit limited-time food evidence are collected from feed and chain leads. Ambiguous, app-only and image-only announcements still need review.

Optional read-only live website verification, without Firestore writes:

```sh
FOOD_LIVE_SOURCE_CHECK=1 FOOD_SOURCE_REPORT=/tmp/fast-food-report.json go test -run '^TestLiveFastFoodSources$' -v -count=1
```

These source and template changes take effect in the deployed service after a new deployment; local edits do not update the running container.

- `sources.json`: feed URLs, cities, MUIS keyword watchlist and 24-hour cache TTL.
- `fast-food-sources.json`: chain/market identities, aliases, official websites and attributed halal references.
- `restaurants.json`: explicit restaurant mappings and references; `fast_food` overrides the chain-name heuristic.
- `menu-sources.json`: official menu URLs, exact restaurant names/aliases, extraction selectors and pagination limits.
- `openings.json`: sourced, outlet-specific opening dates.
- `seasonal.json`: explicitly sourced limited-time products. Expired records disappear, upcoming records are labelled, and missing dates require checking. Dates use Singapore time.
- `evidence.json`: scoped manual evidence. Supported kinds: `official_directory`, `operator_statement`, `muslim_owned_claim`, `publisher_recommendation`, `personal_acceptance`. Fields: `name`, `branch`, `city`, `kind`, `claim`, HTTP(S) `url`, and ISO `checked`.
- `template.html`: the original responsive dashboard, with city/search/view filters and attributed references.
- Firestore collections: `food_leads`, `food_outlets`, `food_evidence`, `food_health`, `food_cache`, `food_cache_chunks`, `food_menus`, `food_locks`. Deterministic hashed document IDs deduplicate records and avoid URL/path issues. Row data is stored as unindexed JSON. Cache bodies are content-addressed chunks well below the document size limit. Unreferenced old cache chunks are retained; periodic garbage collection is not implemented.

All original coverage limitations remain: MUIS keyword observations are not a complete directory, truncated results are PARTIAL, missing outlets do not imply revocation, and article titles do not establish suitability or opening dates. Failed sources are shown as ERROR without discarding saved discoveries or last successful checks. Website schema changes may require maintenance. Malaysian discovery uses an independent certificate mirror, rather than a direct JAKIM API. There is no automatic article-to-outlet inference or opening-date extraction. Chain detection and keyword filtering are heuristic. Source labels can include articles outside the configured region. Publisher and operator statements remain distinct from certification.

The dashboard preserves the original full-list filtering behavior. It loads the saved restaurant/outlet dataset rather than paginating it; a much larger catalog would need paginated search. Firestore and Cloud Run can scale independently, while the low-frequency ingestion job remains serialized.

## Verification

```sh
source .env
go test ./...
go vet ./...
node scripts/test-dashboard.cjs
# Optional real Firestore API integration through the local emulator:
FIRESTORE_EMULATOR_HOST=127.0.0.1:8085 go test -run TestFirestoreIntegration -v
```

Tests cover RSS and Atom, URL safety, conditional requests and chunked caching, MUIS cookies/CSRF and partial results, evidence deduplication and validation, seasonal dates, chain filtering, seed migration counts, dashboard escaping, offline output and read-only HTTP routes. The emulator test additionally exercises actual Firestore transactions, migrated cache reconstruction, repeated imports, first-observation preservation and ingestion lease exclusion.

The container was built and pushed by Cloud Build. Both the seed import and the on-demand refresh job completed successfully. Every migrated export record matched the original, including all 104 restaurant cards. Anonymous requests to `/`, `/index.html`, `/digest.json` and `/health` were verified with HTTP 200. The service has zero minimum instances; database access and ingestion jobs remain protected by IAM.

Deployment scripts were checked for hardcoded identifiers, and the live service was verified to belong to the project selected in local `.env`.

Retrieve your deployment URL with `gcloud run services describe "$SERVICE_NAME" --project="$GOOGLE_CLOUD_PROJECT" --region="$GOOGLE_CLOUD_REGION" --format='value(status.url)'`.

Cloud platform references: [Cloud Run container contract](https://cloud.google.com/run/docs/container-contract), [reserved URL paths](https://cloud.google.com/run/docs/known-issues#reserved-url-paths), [Firestore Native overview](https://cloud.google.com/firestore/native/docs/overview), [local emulator](https://cloud.google.com/firestore/native/docs/emulator).

The updated production refresh was invoked through Cloud Scheduler successfully. It collected 183 menu entries: 18 for WOKE Ramen, 92 for The Ramen Stall and 73 from Phat Bee's four menu pages. Shared-name matching covers four restaurant cards. The deployed JSON and rendered dashboard were checked for menu-only search matches, outlet Maps links, sourced opening order and zero minimum instances. Opening-date coverage remains limited to the explicitly sourced outlet record.


### Chain menus, seasonal renewal and occasional events

The **Chains & menus** view merges sources and branches into one chain/market card, with regular dishes, observed price alternatives, source links and branch coverage. A&W Singapore, Swensen’s and More Batter are included. Arnold’s has an attributed publisher menu; Domino’s has official pizza names with local prices left unknown until a store is selected. More Batter’s virtual-brand menu is kept separate from its host restaurant’s menu. Attributed third-party menu guides are labelled; only item/price tables qualify, never category price ranges. Public collection does not guarantee 80% coverage.

`refresh-discovery` checks public food feeds, seasonal announcements and `event-sources.json` every day at 07:00 Singapore time. It excludes bulk menu/directory imports and paid OCR. The weekly full refresh still checks chain websites and menus. `seasonal.json` and stored seasonal observations are merged by chain, market, city, item and source. Confirmed end dates expire automatically. Offers with unknown ends disappear 60 days after their original announcement/start (or original checked date when neither exists); checking the source again never extends availability. New articles must have a publication date, a matching chain lead, explicit market evidence and explicit limited-time food evidence. Publication dates are never asserted as product launch dates. Source failures retain saved observations with health status; source availability cannot establish current outlet stock.

**Bazaars & fairs** lists dated food events from public structured listings, initially Onz’s Singapore night-market and weekend pages, plus reviewed seeds in `events.json`. Pages are bounded and checked against robots policies. Duplicate event names/dates collapse, ended and cancelled listings disappear, and the display covers the next three months. Salam Fest 25–27 December 2026 has an official EXPO calendar reference. Individual vendor halal status is not inferred from an event listing. Missing social-only events and schedule changes remain possible.

Subscribe to `/events.ics` using a calendar app’s **Subscribe from URL** function; importing a downloaded file once will not receive future listings. Calendar refresh intervals and reminders are controlled by that app. No personal ChatGPT/email/push notifications are created by deployment. `event-sources.json`, `events.json`, and `seasonal.json` contain only public event/product references, without private account or project configuration.

### Malaysian discovery, ratings and all-location coverage

`discovery-sources.json` configures CariMakanHalal's public Johor, Kuala Lumpur and Penang indexes. This is an independent mirror of certificate information, not the official JAKIM service. `refresh-regional` checks certificate dates, geographic boundaries, addresses and distinct certificate/address identities. It excludes internal hotel production kitchens and unrelated districts. Johor Bahru includes its surrounding urban district; Penang includes both the island and mainland. Initial collection published 300 distinct outlets in each region. The daily regional job maintains a minimum target of 300, checks saved outlets in rotation, then refreshes ratings and configured menus. Source failures preserve saved observations and remain visible in source health. Inferred cuisine tags and generated food photographs are never treated as menus.

`rating-sources.json` configures publisher-quoted ratings from GoMakan and MoreBetter. `scripts/collect-public-ratings.py` additionally supports cached public Top-Rated.online listings with its ten-second crawl delay. Ratings require an existing outlet matched by name and address; ambiguous branches are skipped. Each observation preserves platform, publisher, source URL and check date. Abbreviated review counts remain labelled as rounded or lower bounds instead of becoming invented exact counts. Review text and reviewer profiles are not published. Different publisher observations are retained separately rather than averaged.

`/digest.json` exposes `all_location_coverage`: distinct stored outlets, including fast food, plus unmatched curated restaurants, with total, menu, rating and target counts by location. Chain profiles and additional sources do not increase this denominator. The menu target is 80% in every location as well as overall; a partial menu counts as menu data and is visibly labelled. Meeting the restaurant-count target does not establish menu completion. Menus from public guides are attributed, retain currency and scope, and do not establish current branch availability or prices.

`import-catalogue` validates an entire snapshot's outlet identities, country/currency scopes and ratings before writing. Imports hold the normal ingestion lease and are resumable rather than transactional across documents. `scripts/admin-import.py --file=/path/to/snapshot.json --binary=/path/to/food-discovery` obtains the active gcloud token in memory without writing credentials; deployed jobs continue using their runtime identities.

### Private S3 OCR run

For the separately authorized US$20 OCR run, `scripts/collect-s3-menu-ocr.py` stores original images, normalized inputs, OCR results and durable spending checkpoints in a private S3 bucket. Bucket/configuration identifiers remain outside Git. The bucket requires blocked public access, enforced bucket ownership, AES256 encryption and a seven-day expiration lifecycle. The run supports Textract or Cloud Vision; Vision sends image bytes directly to the API while image storage remains in S3. The run configuration records the selected regional paid-tier price and verification date. Verify current pricing before a new run.

The optional collection helpers require Python and the packages in `scripts/requirements-collection.txt`; install these in a separate virtual environment. They are not needed by the deployed Go service. Keep downloaded source pages, images, run configuration and snapshots in a temporary directory outside the repository.

The budget subtracts prior OCR spending and a US$2 reserve before calculating new request capacity. Each request is reserved locally and in S3 before billing; uncertain requests are not retried. Existing images and input hashes are deduplicated. A missing remote checkpoint is restored from the local checkpoint; an expired run without either checkpoint stops instead of resetting its allowance. This is a conservative cost estimate rather than a billing statement. Recurring deployment jobs keep `OCR_IMAGE_LIMIT=0`.

Only confidently extracted dish/price pairs become proposed menus. Multi-column or uncertain transcriptions require visual review, and historical menu photos retain that limitation. Access challenges are recorded rather than bypassed. OCR spending alone cannot supply menus for restaurants without accessible menu images; the 80% target remains an explicit backlog when sources are unavailable.
