# syntax=docker/dockerfile:1.7

# ---- Dependencies Stage ----
FROM --platform=$BUILDPLATFORM node:22.12.0-alpine3.21 AS deps
WORKDIR /app
RUN npm install -g pnpm@10.15.0 && npm cache clean --force
COPY package.json pnpm-lock.yaml .npmrc ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
	pnpm install --frozen-lockfile

# ---- Builder Stage ----
FROM --platform=$BUILDPLATFORM node:22.12.0-alpine3.21 AS builder
WORKDIR /app
RUN npm install -g pnpm@10.15.0 && npm cache clean --force
COPY --from=deps /app/node_modules ./node_modules
COPY . .
RUN pnpm build

# ---- Final Stage ----
FROM node:22.12.0-alpine3.21 AS final
ENV NODE_ENV=production

# Install pnpm globally before dropping privileges. The node user can then
# run it without needing write access to /usr/local.
RUN npm install -g pnpm@10.15.0 && npm cache clean --force

WORKDIR /app
COPY --from=builder --chown=node:node /app/build ./build
COPY --from=builder --chown=node:node /app/package.json ./package.json
COPY --from=builder --chown=node:node /app/pnpm-lock.yaml ./pnpm-lock.yaml
COPY --from=builder --chown=node:node /app/.npmrc ./.npmrc

# Run as non-root user (node user exists in base image)
RUN chown -R node:node /app
USER node

RUN --mount=type=cache,target=/home/node/.local/share/pnpm/store,uid=1000,gid=1000 \
	pnpm install --prod --frozen-lockfile --ignore-scripts

# Healthcheck
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://localhost:3000/ >/dev/null || exit 1

EXPOSE 3000
CMD ["node", "build/index.js"]