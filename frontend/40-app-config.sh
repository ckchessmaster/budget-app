#!/bin/sh
set -eu

cat <<EOF > /usr/share/nginx/html/config.js
window.__APP_CONFIG__ = {
  oidcAuthority: "${OIDC_AUTHORITY:-http://localhost:5556/dex}",
  oidcClientId: "${OIDC_CLIENT_ID:-budget-app-client}",
  apiBaseUrl: "${API_BASE_URL:-}",
  appVersion: "${APP_VERSION:-}"
};
EOF

# Emit the update-check manifest. build/version.json ships in the image (owned by
# nginx); this overwrites it in place with the runtime APP_VERSION so open tabs
# detect a redeploy even when only the version changed.
BUILD_VERSION=""
if [ -f /usr/share/nginx/html/_app/version.json ]; then
  BUILD_VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /usr/share/nginx/html/_app/version.json | head -n 1 | tr -d '"\\\r\n')"
fi
RESOLVED_APP_VERSION="$(printf '%s' "${APP_VERSION:-${BUILD_APP_VERSION:-}}" | tr -d '"\\\r\n')"

cat <<EOF > /usr/share/nginx/html/version.json
{"version":"${BUILD_VERSION}","appVersion":"${RESOLVED_APP_VERSION}"}
EOF
