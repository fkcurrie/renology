#!/usr/bin/env bash
# deploy_cloud_run.sh - One-command deployment for Renology Cloud Relay on Google Cloud Run
set -euo pipefail
export CLOUDSDK_CORE_DISABLE_PROMPTS=1

PROJECT_ID="${GCP_PROJECT:-solaria-solar}"
REGION="${GCP_REGION:-us-central1}"
SERVICE_NAME="${SERVICE_NAME:-renology}"
DOMAIN="${CUSTOM_DOMAIN:-solar.sfle.ca}"
DASHBOARD_URL="${DASHBOARD_URL:-https://renology-952659886764.us-central1.run.app}"

echo "========================================================"
echo "  Deploying Renology Solar Cloud Relay to Cloud Run"
echo "========================================================"
echo " Project:  ${PROJECT_ID}"
echo " Region:   ${REGION}"
echo " Service:  ${SERVICE_NAME}"
echo " Domain:   ${DOMAIN}"
echo "========================================================"

# Resolve persistent sync token (check split-HOME fallback & existing Cloud Run service before generating)
REAL_HOME="$(getent passwd "$(id -un)" | cut -d: -f6 || echo "${HOME}")"
TOKEN_FILE="${RENOLOGY_TOKEN_FILE:-${HOME}/.config/renology/cloud_token.txt}"
if [[ ! -f "${TOKEN_FILE}" && -f "${REAL_HOME}/.config/renology/cloud_token.txt" ]]; then
    TOKEN_FILE="${REAL_HOME}/.config/renology/cloud_token.txt"
fi
mkdir -p "$(dirname "${TOKEN_FILE}")"
if [[ -f "${TOKEN_FILE}" ]]; then
    SYNC_TOKEN="$(tr -d '\r\n' < "${TOKEN_FILE}")"
else
    SYNC_TOKEN="$(gcloud run services describe "${SERVICE_NAME}" --project "${PROJECT_ID}" --region "${REGION}" \
        --format="value(spec.template.spec.containers[0].env.filter(name:RENOLOGY_CLOUD_TOKEN).value)" </dev/null 2>/dev/null | tr -d '\r\n' || true)"
    if [[ -z "${SYNC_TOKEN}" ]]; then
        SYNC_TOKEN="$(head -c 32 /dev/urandom | base64 | tr -dc 'a-zA-Z0-9' | head -c 24)"
        echo "Generated new sync token and saved to ${TOKEN_FILE}"
    fi
    printf '%s' "${SYNC_TOKEN}" > "${TOKEN_FILE}"
    chmod 600 "${TOKEN_FILE}"
fi

# Ensure project exists and is active
if ! gcloud projects describe "${PROJECT_ID}" &>/dev/null; then
    echo "Creating Google Cloud project: ${PROJECT_ID}..."
    gcloud projects create "${PROJECT_ID}" --name="Renology Solar Monitoring"
fi
gcloud config set project "${PROJECT_ID}"

# Enable necessary Google Cloud APIs
echo "Enabling Cloud Run, Cloud Build, Artifact Registry, Firestore, and IAP APIs..."
gcloud services enable run.googleapis.com cloudbuild.googleapis.com artifactregistry.googleapis.com firestore.googleapis.com iap.googleapis.com --project "${PROJECT_ID}"

# Ensure Firestore Native database exists for persistent Web Push subscriptions & alert history
echo "Ensuring Firestore Native database in ${REGION}..."
if ! gcloud firestore databases list --project "${PROJECT_ID}" --format='value(name)' 2>/dev/null | grep -q '/(default)$'; then
    gcloud firestore databases create \
        --database='(default)' \
        --location="${REGION}" \
        --type=firestore-native \
        --project="${PROJECT_ID}"
fi

# Grant the Cloud Run runtime service account Firestore access
PROJECT_NUMBER=$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')
COMPUTE_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${COMPUTE_SA}" \
    --role="roles/datastore.user" \
    --quiet >/dev/null

# Build container image with Cloud Build and Dockerfile
IMAGE_NAME="${REGION}-docker.pkg.dev/${PROJECT_ID}/cloud-run-source-deploy/${SERVICE_NAME}:latest"
echo "Submitting build to Google Cloud Build using Dockerfile..."
gcloud builds submit --tag "${IMAGE_NAME}" . --project "${PROJECT_ID}"

# Deploy container image to Cloud Run with native Google Cloud IAP enforced
echo "Deploying to Google Cloud Run (IAP enforced)..."
gcloud beta run deploy "${SERVICE_NAME}" \
    --image "${IMAGE_NAME}" \
    --project "${PROJECT_ID}" \
    --region "${REGION}" \
    --iap \
    --no-allow-unauthenticated \
    --use-http2 \
    --set-env-vars "RENOLOGY_CLOUD_TOKEN=${SYNC_TOKEN},GOOGLE_CLOUD_PROJECT=${PROJECT_ID},RENOLOGY_DASHBOARD_URL=${DASHBOARD_URL}" \
    --memory 512Mi \
    --cpu 1 \
    --min-instances 0 \
    --max-instances 2

# Ensure only the Google-managed IAP service agent can invoke the Cloud Run container
IAP_SA="service-${PROJECT_NUMBER}@gcp-sa-iap.iam.gserviceaccount.com"
gcloud run services add-iam-policy-binding "${SERVICE_NAME}" \
    --project "${PROJECT_ID}" \
    --region "${REGION}" \
    --member="serviceAccount:${IAP_SA}" \
    --role="roles/run.invoker" \
    --quiet >/dev/null

# Grant IAP web access to sfle.ca users + the cottage edge pusher service account
EDGE_SA="renology-edge-sa@${PROJECT_ID}.iam.gserviceaccount.com"
for member in "domain:sfle.ca" "user:frank@sfle.ca" "serviceAccount:${EDGE_SA}"; do
    gcloud iap web add-iam-policy-binding \
        --project "${PROJECT_ID}" \
        --region "${REGION}" \
        --resource-type=cloud-run \
        --service="${SERVICE_NAME}" \
        --member="${member}" \
        --role="roles/iap.httpsResourceAccessor" \
        --quiet >/dev/null || true
done

# Retrieve deployed Service URL
CLOUD_RUN_URL=$(gcloud run services describe "${SERVICE_NAME}" --region "${REGION}" --format='value(status.url)')
echo ""
echo "========================================================"
echo "  Cloud Run Deployment Successful!"
echo "  Default URL: ${CLOUD_RUN_URL}"
echo "========================================================"

# Attempt custom domain mapping
echo ""
echo "Mapping custom domain: ${DOMAIN}..."
if gcloud beta run domain-mappings create --service "${SERVICE_NAME}" --domain "${DOMAIN}" --region "${REGION}" 2>/dev/null; then
    echo "Custom domain mapped successfully!"
else
    echo "Domain mapping already exists or requires DNS verification."
    echo "Run 'gcloud beta run domain-mappings describe --domain ${DOMAIN} --region ${REGION}' for DNS records."
fi

echo ""
echo "========================================================"
echo "  Edge Configuration (on the physical Surface Go 2):"
echo "========================================================"
echo "Add the following flags to your renology systemd service or command line:"
echo "  -cloud-url ${CLOUD_RUN_URL}"
echo "  -cloud-token <token from ${TOKEN_FILE}>"
echo ""
echo "Or configure your custom domain once DNS resolves:"
echo "  -cloud-url https://${DOMAIN}"
echo "========================================================"
