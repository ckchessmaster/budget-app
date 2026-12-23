FROM node:24-alpine AS builder

WORKDIR /app

COPY package.json package-lock.json* ./
RUN npm ci

COPY . .
ARG APP_VERSION=""
RUN APP_VERSION="${APP_VERSION}" npm run build

FROM nginx/nginx-unprivileged:stable-alpine-slim

# BUILD_APP_VERSION preserves the version baked at build time so a container run
# without a runtime APP_VERSION still reports the deployed version in /version.json.
ARG APP_VERSION=""
ENV BUILD_APP_VERSION="${APP_VERSION}"

COPY --from=builder --chown=nginx:nginx /app/build /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --chmod=755 40-app-config.sh /docker-entrypoint.d/40-app-config.sh

# Explicit numeric USER (nginx, 101:101): static config scanners require an
# instruction of their own, and Kubernetes rejects named users when the pod
# securityContext sets runAsNonRoot: true.
USER 101:101

EXPOSE 8080

# Docker/Compose-only healthcheck (Kubernetes ignores this and uses its own
# probes). /version.json has access_log off in nginx.conf, so periodic probes
# add no log noise while proving nginx is serving the built assets.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/version.json || exit 1
