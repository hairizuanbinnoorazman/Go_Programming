#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -f .env ]]; then source .env; fi
: "${GOOGLE_CLOUD_PROJECT:?Set GOOGLE_CLOUD_PROJECT in .env}"
: "${GOOGLE_CLOUD_REGION:=asia-southeast1}"
: "${FIRESTORE_DATABASE:=food-discovery}"
: "${SERVICE_NAME:=food-discovery}"
: "${ARTIFACT_REPOSITORY:=food-discovery}"
: "${OCR_IMAGE_LIMIT:=0}"
: "${OVERTURE_MONTHLY_REFRESH:=1}"
export CLOUDSDK_CORE_PROJECT="$GOOGLE_CLOUD_PROJECT"
export CLOUDSDK_RUN_REGION="$GOOGLE_CLOUD_REGION"
export CLOUDSDK_CORE_DISABLE_PROMPTS=1
IMAGE="${GOOGLE_CLOUD_REGION}-docker.pkg.dev/${GOOGLE_CLOUD_PROJECT}/${ARTIFACT_REPOSITORY}/${SERVICE_NAME}:$(date -u +%Y%m%d%H%M%S)"
READER="${SERVICE_NAME}-web@${GOOGLE_CLOUD_PROJECT}.iam.gserviceaccount.com"
WRITER="${SERVICE_NAME}-jobs@${GOOGLE_CLOUD_PROJECT}.iam.gserviceaccount.com"

gcloud services enable run.googleapis.com firestore.googleapis.com artifactregistry.googleapis.com cloudbuild.googleapis.com iam.googleapis.com
if (( OCR_IMAGE_LIMIT > 0 )); then
 gcloud services enable vision.googleapis.com
fi
if ! gcloud firestore databases describe --database="$FIRESTORE_DATABASE" >/dev/null 2>&1; then
 gcloud firestore databases create --database="$FIRESTORE_DATABASE" --location="$GOOGLE_CLOUD_REGION" --type=firestore-native --delete-protection
fi
MODE=$(gcloud firestore databases describe --database="$FIRESTORE_DATABASE" --format='value(type)')
[[ "$MODE" == FIRESTORE_NATIVE ]] || { echo 'The selected database must be Firestore Native.' >&2; exit 1; }
for collection in leads outlets evidence health cache cache_chunks menus events seasonal ratings browse_cards public_meta; do
 gcloud firestore indexes fields update json --collection-group="food_${collection}" --database="$FIRESTORE_DATABASE" --disable-indexes --async --quiet
 done
python3 scripts/create-browse-indexes.py --project="$GOOGLE_CLOUD_PROJECT" --database="$FIRESTORE_DATABASE" --wait
if ! gcloud artifacts repositories describe "$ARTIFACT_REPOSITORY" --location="$GOOGLE_CLOUD_REGION" >/dev/null 2>&1; then
 gcloud artifacts repositories create "$ARTIFACT_REPOSITORY" --repository-format=docker --location="$GOOGLE_CLOUD_REGION"
fi
for suffix in web jobs; do
 if ! gcloud iam service-accounts describe "${SERVICE_NAME}-${suffix}@${GOOGLE_CLOUD_PROJECT}.iam.gserviceaccount.com" >/dev/null 2>&1; then
  gcloud iam service-accounts create "${SERVICE_NAME}-${suffix}" --display-name="Food discovery ${suffix}"
 fi
done
# IAM is scoped to this app's named database.
DB_RESOURCE="projects/${GOOGLE_CLOUD_PROJECT}/databases/${FIRESTORE_DATABASE}"
for binding in "${READER}|roles/datastore.viewer" "${WRITER}|roles/datastore.user"; do
 account="${binding%%|*}"; role="${binding#*|}"
 gcloud projects add-iam-policy-binding "$GOOGLE_CLOUD_PROJECT" --member="serviceAccount:${account}" --role="$role" \
  --condition="expression=resource.name == '${DB_RESOURCE}',title=food-discovery-database" --quiet >/dev/null
done
if (( OCR_IMAGE_LIMIT > 0 )); then
 gcloud projects add-iam-policy-binding "$GOOGLE_CLOUD_PROJECT" --member="serviceAccount:${WRITER}" \
  --role=roles/serviceusage.serviceUsageConsumer --condition=None --quiet >/dev/null
fi
# Uses the project's configured Cloud Build identity; it needs Artifact Registry Writer.
gcloud builds submit --config=cloudbuild.yaml --substitutions="_IMAGE=${IMAGE}" .
REGIONAL_IMAGE="$IMAGE"
if [[ "$OVERTURE_MONTHLY_REFRESH" == 1 ]]; then
 APP_DIGEST=$(gcloud artifacts docker images describe "$IMAGE" --format='value(image_summary.digest)')
 [[ "$APP_DIGEST" == sha256:* ]] || { echo 'Could not resolve the native application image digest.' >&2; exit 1; }
 REGIONAL_IMAGE="${IMAGE}-regional"
 gcloud builds submit --config=cloudbuild.regional.yaml --substitutions="_APP_IMAGE=${IMAGE%:*}@${APP_DIGEST},_REGIONAL_IMAGE=${REGIONAL_IMAGE}" .
fi
ENV_VARS="GOOGLE_CLOUD_PROJECT=${GOOGLE_CLOUD_PROJECT},FIRESTORE_DATABASE=${FIRESTORE_DATABASE},OCR_IMAGE_LIMIT=${OCR_IMAGE_LIMIT}"
for task in seed refresh discovery regional; do
 TASK_IMAGE="$IMAGE"
 [[ "$task" == regional ]] && TASK_IMAGE="$REGIONAL_IMAGE"
 command=refresh; [[ "$task" == seed ]] && command=import-seed
 [[ "$task" == discovery ]] && command=refresh-discovery
 [[ "$task" == regional ]] && command=refresh-regional
 gcloud run jobs deploy "${SERVICE_NAME}-${task}" --image="$TASK_IMAGE" --region="$GOOGLE_CLOUD_REGION" \
  --service-account="$WRITER" --set-env-vars="${ENV_VARS},GOMEMLIMIT=768MiB,FOOD_BUILD_OFFLINE_EXPORT=0" --args="$command,--out=/tmp/output" \
  --tasks=1 --parallelism=1 --max-retries=0 --task-timeout=900s --memory=1Gi --cpu=1
 done
gcloud run jobs execute "${SERVICE_NAME}-seed" --region="$GOOGLE_CLOUD_REGION" --wait
# Public read-only dashboard; database writes remain limited to jobs.
gcloud run deploy "$SERVICE_NAME" --image="$IMAGE" --region="$GOOGLE_CLOUD_REGION" \
 --service-account="$READER" --set-env-vars="${ENV_VARS},GOMEMLIMIT=384MiB" --no-invoker-iam-check \
 --min=0 --min-instances=0 --max=10 --max-instances=10 --concurrency=40 --cpu=1 --memory=512Mi \
 --timeout=60s --port=8080 --cpu-throttling
if [[ -n "${REFRESH_SCHEDULE:-}" ]]; then ./scripts/schedule-refresh.sh; fi
printf 'Deployment complete. Open with: ./scripts/open.sh\n'
