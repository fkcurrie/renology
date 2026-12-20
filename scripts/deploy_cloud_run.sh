#!/usr/bin/env bash
# deploy_cloud_run.sh - One-command deployment for Renology Cloud Relay on Google Cloud Run
set -euo pipefail
export CLOUDSDK_CORE_DISABLE_PROMPTS=1

PROJECT_ID="${GCP_PROJECT:-solaria-solar}"
REGION="${GCP_REGION:-us-central1}"
SERVICE_NAME="${SERVICE_NAME:-renology}"
DOMAIN="${CUSTOM_DOMAIN:-solar.sfle.ca}"
DASHBOARD_URL="${DASHBOARD_URL:-https://renology-952659886764.us-central1.run.app}"
BOOTSTRAP=0
if [[ "${1:-}" == "--bootstrap" ]]; then
    BOOTSTRAP=1
fi

REAL_HOME="$(getent passwd "$(id -un)" | cut -d: -f6 || echo "${HOME}")"

# Prefer the non-expiring least-privilege renology-deploy gcloud configuration when present.
if [[ -z "${CLOUDSDK_ACTIVE_CONFIG_NAME:-}" ]]; then
    if gcloud config configurations describe renology-deploy >/dev/null 2>&1; then
        export CLOUDSDK_ACTIVE_CONFIG_NAME="renology-deploy"
    elif [[ -f "${REAL_HOME}/.config/renology/deployer-sa.json" ]]; then
        gcloud config configurations create renology-deploy --no-activate --quiet >/dev/null 2>&1 || true
        gcloud config set project "${PROJECT_ID}" --configuration=renology-deploy --quiet
        gcloud config set run/region "${REGION}" --configuration=renology-deploy --quiet
        gcloud auth activate-service-account --key-file="${REAL_HOME}/.config/renology/deployer-sa.json" --configuration=renology-deploy --quiet
        export CLOUDSDK_ACTIVE_CONFIG_NAME="renology-deploy"
    fi
fi
DEPLOY_ACCOUNT="$(gcloud config get-value account 2>/dev/null || true)"

echo "========================================================"
echo "  Deploying Renology Solar Cloud Relay to Cloud Run"
echo "========================================================"
echo " Project:  ${PROJECT_ID}"
echo " Region:   ${REGION}"
echo " Service:  ${SERVICE_NAME}"
echo " Domain:   ${DOMAIN}"
echo " Account:  ${DEPLOY_ACCOUNT:-default}"
echo "========================================================"

# Resolve persistent sync token (check split-HOME fallback & existing Cloud Run service before generating)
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

PROJECT_NUMBER=$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')

# One-time project bootstrap (APIs, Firestore database creation, project-level IAM).
# Skipped on routine deployer-SA runs; pass --bootstrap with an Owner account for initial setup.
if [[ "${BOOTSTRAP}" == "1" ]]; then
    echo "Running one-time project bootstrap..."
    gcloud services enable run.googleapis.com cloudbuild.googleapis.com artifactregistry.googleapis.com firestore.googleapis.com iap.googleapis.com cloudresourcemanager.googleapis.com --project "${PROJECT_ID}"

    echo "Ensuring Firestore Native database in ${REGION}..."
    if ! gcloud firestore databases list --project "${PROJECT_ID}" --format='value(name)' 2>/dev/null | grep -q '/(default)$'; then
        gcloud firestore databases create \
            --database='(default)' \
            --location="${REGION}" \
            --type=firestore-native \
            --project="${PROJECT_ID}"
    fi

    COMPUTE_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"
    gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
        --member="serviceAccount:${COMPUTE_SA}" \
        --role="roles/datastore.user" \
        --quiet >/dev/null
fi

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
    --memory 256Mi \
    --cpu 1 \
    --no-cpu-boost \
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
