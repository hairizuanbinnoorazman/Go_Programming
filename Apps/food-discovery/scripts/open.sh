#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
source .env
exec gcloud run services proxy "$SERVICE_NAME" --project="$GOOGLE_CLOUD_PROJECT" --region="$GOOGLE_CLOUD_REGION" --port=8080
