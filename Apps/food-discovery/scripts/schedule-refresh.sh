#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -f .env ]]; then source .env; fi
: "${GOOGLE_CLOUD_PROJECT:?Set GOOGLE_CLOUD_PROJECT in .env}"
: "${GOOGLE_CLOUD_REGION:=asia-southeast1}"
: "${SERVICE_NAME:=food-discovery}"
: "${REFRESH_SCHEDULE:=0 8 * * 0}"
: "${REFRESH_TIMEZONE:=Asia/Singapore}"
SCHEDULER_ID="${SERVICE_NAME}-schedule"
SCHEDULER_ACCOUNT="${SCHEDULER_ID}@${GOOGLE_CLOUD_PROJECT}.iam.gserviceaccount.com"
common=(--project="$GOOGLE_CLOUD_PROJECT" --quiet)
gcloud services enable cloudscheduler.googleapis.com "${common[@]}"
if ! gcloud iam service-accounts describe "$SCHEDULER_ACCOUNT" "${common[@]}" >/dev/null 2>&1; then
 gcloud iam service-accounts create "$SCHEDULER_ID" --display-name='Food discovery refresh trigger' "${common[@]}"
fi
# The scheduler can invoke only the refresh job; it has no Firestore permissions.
gcloud run jobs add-iam-policy-binding "${SERVICE_NAME}-refresh" --region="$GOOGLE_CLOUD_REGION" \
 --member="serviceAccount:${SCHEDULER_ACCOUNT}" --role=roles/run.invoker "${common[@]}" >/dev/null
URI="https://run.googleapis.com/v2/projects/${GOOGLE_CLOUD_PROJECT}/locations/${GOOGLE_CLOUD_REGION}/jobs/${SERVICE_NAME}-refresh:run"
operation=create
if gcloud scheduler jobs describe "${SERVICE_NAME}-weekly-refresh" --location="$GOOGLE_CLOUD_REGION" "${common[@]}" >/dev/null 2>&1; then operation=update; fi
headers=(--headers='Content-Type=application/json')
if [[ "$operation" == update ]]; then headers=(--update-headers='Content-Type=application/json'); fi
gcloud scheduler jobs "$operation" http "${SERVICE_NAME}-weekly-refresh" \
 --location="$GOOGLE_CLOUD_REGION" --schedule="$REFRESH_SCHEDULE" --time-zone="$REFRESH_TIMEZONE" \
 --uri="$URI" --http-method=POST "${headers[@]}" --message-body='{}' \
 --oauth-service-account-email="$SCHEDULER_ACCOUNT" --oauth-token-scope=https://www.googleapis.com/auth/cloud-platform \
 --attempt-deadline=60s --max-retry-attempts=0 "${common[@]}" \
 --format='json(schedule,timeZone,state,scheduleTime)'

# Daily public-source discovery excludes bulk directory/menu imports and paid OCR.
gcloud run jobs add-iam-policy-binding "${SERVICE_NAME}-discovery" --region="$GOOGLE_CLOUD_REGION" \
 --member="serviceAccount:${SCHEDULER_ACCOUNT}" --role=roles/run.invoker "${common[@]}" >/dev/null
DISCOVERY_URI="https://run.googleapis.com/v2/projects/${GOOGLE_CLOUD_PROJECT}/locations/${GOOGLE_CLOUD_REGION}/jobs/${SERVICE_NAME}-discovery:run"
operation=create
if gcloud scheduler jobs describe "${SERVICE_NAME}-daily-discovery" --location="$GOOGLE_CLOUD_REGION" "${common[@]}" >/dev/null 2>&1; then operation=update; fi
headers=(--headers='Content-Type=application/json')
if [[ "$operation" == update ]]; then headers=(--update-headers='Content-Type=application/json'); fi
gcloud scheduler jobs "$operation" http "${SERVICE_NAME}-daily-discovery" \
 --location="$GOOGLE_CLOUD_REGION" --schedule='0 7 * * *' --time-zone="$REFRESH_TIMEZONE" \
 --uri="$DISCOVERY_URI" --http-method=POST "${headers[@]}" --message-body='{}' \
 --oauth-service-account-email="$SCHEDULER_ACCOUNT" --oauth-token-scope=https://www.googleapis.com/auth/cloud-platform \
 --attempt-deadline=60s --max-retry-attempts=0 "${common[@]}" \
 --format='json(schedule,timeZone,state)'

# Regional discovery has its own time budget and cannot overlap the 07:00 digest.
gcloud run jobs add-iam-policy-binding "${SERVICE_NAME}-regional" --region="$GOOGLE_CLOUD_REGION" \
 --member="serviceAccount:${SCHEDULER_ACCOUNT}" --role=roles/run.invoker "${common[@]}" >/dev/null
REGIONAL_URI="https://run.googleapis.com/v2/projects/${GOOGLE_CLOUD_PROJECT}/locations/${GOOGLE_CLOUD_REGION}/jobs/${SERVICE_NAME}-regional:run"
operation=create
if gcloud scheduler jobs describe "${SERVICE_NAME}-daily-regional" --location="$GOOGLE_CLOUD_REGION" "${common[@]}" >/dev/null 2>&1; then operation=update; fi
headers=(--headers='Content-Type=application/json')
if [[ "$operation" == update ]]; then headers=(--update-headers='Content-Type=application/json'); fi
gcloud scheduler jobs "$operation" http "${SERVICE_NAME}-daily-regional" \
 --location="$GOOGLE_CLOUD_REGION" --schedule='0 6 * * *' --time-zone="$REFRESH_TIMEZONE" \
 --uri="$REGIONAL_URI" --http-method=POST "${headers[@]}" --message-body='{}' \
 --oauth-service-account-email="$SCHEDULER_ACCOUNT" --oauth-token-scope=https://www.googleapis.com/auth/cloud-platform \
 --attempt-deadline=60s --max-retry-attempts=0 "${common[@]}" \
 --format='json(schedule,timeZone,state)'
