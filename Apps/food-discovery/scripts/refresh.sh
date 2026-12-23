#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
source .env
exec gcloud run jobs execute "${SERVICE_NAME}-refresh" --project="$GOOGLE_CLOUD_PROJECT" --region="$GOOGLE_CLOUD_REGION" --wait
