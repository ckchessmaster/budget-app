FROM node:20-alpine AS builder

WORKDIR /app

COPY package.json package-lock.json* ./
RUN npm ci

COPY . .
ARG APP_VERSION=""
RUN APP_VERSION="${APP_VERSION}" npm run build

FROM nginxinc/nginx-unprivileged:alpine-slim

COPY --from=builder --chown=nginx:nginx /app/build /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --chmod=755 40-app-config.sh /docker-entrypoint.d/40-app-config.sh

EXPOSE 8080
