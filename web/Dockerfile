# Web app + nginx (TLS, /api and /ocpp/ proxy, security headers).
# Build from the repository root (the nginx files live in deploy/):
#   docker build -f web/Dockerfile -t enebula-charge-web .
FROM node:22-alpine AS build
RUN corepack enable
WORKDIR /web
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM nginx:1.27-alpine
COPY deploy/nginx.conf /etc/nginx/nginx.conf
COPY deploy/nginx-security-headers.conf /etc/nginx/snippets/security-headers.conf
COPY --from=build /web/dist /usr/share/nginx/html
EXPOSE 80 443
