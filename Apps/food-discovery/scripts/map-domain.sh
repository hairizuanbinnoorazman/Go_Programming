#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -f .env ]]; then source .env; fi
: "${GOOGLE_CLOUD_PROJECT:?Set GOOGLE_CLOUD_PROJECT in .env}"
: "${GOOGLE_CLOUD_REGION:?Set GOOGLE_CLOUD_REGION in .env}"
: "${SERVICE_NAME:?Set SERVICE_NAME in .env}"
: "${CUSTOM_DOMAIN:?Set CUSTOM_DOMAIN in .env}"
flags=(--project="$GOOGLE_CLOUD_PROJECT" --region="$GOOGLE_CLOUD_REGION" --domain="$CUSTOM_DOMAIN" --quiet)
if route=$(gcloud beta run domain-mappings describe "${flags[@]}" --format='value(spec.routeName)' 2>/dev/null); then
 if [[ "$route" != "$SERVICE_NAME" ]]; then
  echo 'This hostname is already mapped to another service; refusing to replace it.' >&2
  exit 1
 fi
else
 gcloud beta run domain-mappings create "${flags[@]}" --service="$SERVICE_NAME" --format='json(status.conditions,status.resourceRecords)'
fi
gcloud beta run domain-mappings describe "${flags[@]}" --format='json(status.conditions,status.resourceRecords)'
