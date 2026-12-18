FROM node:20-alpine AS builder

WORKDIR /app

COPY package.json package-lock.json* ./
RUN npm ci

COPY . .
ARG APP_VERSION=""
RUN APP_VERSION="${APP_VERSION}" npm run build

FROM nginxinc/nginx-unprivileged:alpine-slim

# BUILD_APP_VERSION preserves the version baked at build time so a container run
# without a runtime APP_VERSION still reports the deployed version in /version.json.
ARG APP_VERSION=""
ENV BUILD_APP_VERSION="${APP_VERSION}"

COPY --from=builder --chown=nginx:nginx /app/build /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --chmod=755 40-app-config.sh /docker-entrypoint.d/40-app-config.sh

EXPOSE 8080
