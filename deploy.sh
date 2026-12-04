#!/usr/bin/env bash
set -euo pipefail

# Secrets can live in an untracked .env file next to this script.
if [[ -f .env ]]; then
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi

: "${PROJECT_ID:?set PROJECT_ID, e.g. PROJECT_ID=my-project ./deploy.sh}"
REGION="${REGION:-us-central1}"
TOPIC="${TOPIC:-agentdm-events}"

gcloud config set project "$PROJECT_ID"

http_env=()
[[ -n "${TELEGRAM_BOT_TOKEN:-}" ]]    && http_env+=("TELEGRAM_BOT_TOKEN=${TELEGRAM_BOT_TOKEN}")
[[ -n "${TELEGRAM_WEBHOOK_SECRET:-}" ]] && http_env+=("TELEGRAM_WEBHOOK_SECRET=${TELEGRAM_WEBHOOK_SECRET}")
[[ -n "${AGENTDM_ADMIN_TOKEN:-}" ]]   && http_env+=("AGENTDM_ADMIN_TOKEN=${AGENTDM_ADMIN_TOKEN}")
[[ -n "${PUBLIC_BASE_URL:-}" ]]       && http_env+=("PUBLIC_BASE_URL=${PUBLIC_BASE_URL}")
[[ -n "${TELEGRAM_BOT_USERNAME:-}" ]] && http_env+=("TELEGRAM_BOT_USERNAME=${TELEGRAM_BOT_USERNAME}")
[[ -n "${FIRESTORE_DATABASE:-}" ]]   && http_env+=("FIRESTORE_DATABASE=${FIRESTORE_DATABASE}")

http_args=()
if ((${#http_env[@]})); then
  http_args=(--set-env-vars "$(IFS=,; echo "${http_env[*]}")")
else
  echo "warning: no Telegram/admin env vars set; endpoints will fail closed" >&2
fi

gcloud functions deploy agentdm-http \
  --gen2 \
  --region="$REGION" \
  --runtime=go127 \
  --source=./functions/http \
  --entry-point=AgentDMHTTP \
  --trigger-http \
  --allow-unauthenticated \
  --timeout=120s \
  "${http_args[@]}"

pubsub_args=()
if [[ -n "${TELEGRAM_BOT_TOKEN:-}" ]]; then
  pubsub_args=(--set-env-vars "TELEGRAM_BOT_TOKEN=${TELEGRAM_BOT_TOKEN}")
fi

gcloud functions deploy agentdm-pubsub \
  --gen2 \
  --region="$REGION" \
  --runtime=go127 \
  --source=./functions/pubsub \
  --entry-point=AgentDMPubSub \
  --trigger-topic="$TOPIC" \
  "${pubsub_args[@]}"

# Pairings hold a one-time token until claimed. Firestore TTL removes abandoned
# or expired documents even if no device ever polls again.
if ! gcloud firestore fields ttls update expires_at \
  --collection-group=pairings \
  --database="${FIRESTORE_DATABASE:-agentdm}" \
  --project="$PROJECT_ID" \
  --enable-ttl --quiet; then
  echo "warning: could not enable TTL on pairings.expires_at; enable it manually" >&2
fi
