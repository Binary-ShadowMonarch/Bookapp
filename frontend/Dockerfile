# syntax=docker/dockerfile:1.7

# ---- Dependencies Stage ----
FROM --platform=$BUILDPLATFORM node:22.12.0-alpine3.22 AS deps
WORKDIR /app
RUN corepack enable && corepack prepare pnpm@9.15.4 --activate
COPY package.json pnpm-lock.yaml .npmrc ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
	pnpm install --frozen-lockfile

# ---- Builder Stage ----
FROM --platform=$BUILDPLATFORM node:22.12.0-alpine3.22 AS builder
WORKDIR /app
RUN corepack enable && corepack prepare pnpm@9.15.4 --activate
COPY --from=deps /app/node_modules ./node_modules
COPY . .
RUN pnpm build

# ---- Final Stage ----
FROM node:22.12.0-alpine3.22 AS final
WORKDIR /app
ENV NODE_ENV=production

# Run as non-root user (node user exists in base image)
USER node

RUN corepack enable && corepack prepare pnpm@9.15.4 --activate
COPY --from=builder --chown=node:node /app/build ./build
COPY --from=builder --chown=node:node /app/package.json ./package.json
COPY --from=builder --chown=node:node /app/pnpm-lock.yaml ./pnpm-lock.yaml
COPY --from=builder --chown=node:node /app/.npmrc ./.npmrc
RUN --mount=type=cache,target=/home/node/.local/share/pnpm/store \
	pnpm install --prod --frozen-lockfile --ignore-scripts

# Healthcheck
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://localhost:3000/ >/dev/null || exit 1

EXPOSE 3000
CMD ["node", "build/index.js"]