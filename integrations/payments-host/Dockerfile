# Dockerfile builds the private GetTok payment host from the locked dependency
# graph and the exact vendored Payments SDK archives (see vendor/source.json).
# Build context is this directory:
#   docker build --tag gettok-payments-host integrations/payments-host
# The image holds no configuration or credentials. The deployment supplies
# GETTOK_PAYMENTS_CONFIG and the secret environment described in README.md.
# `serve` (default) runs the host; `migrate` installs the SDK schemas with the
# separate migration database role.

# The base is pinned by its multi-platform index digest, so a published image
# can be rebuilt from the same commit with the same base.
ARG NODE_IMAGE=node:26.12.1-alpine@sha256:40cd011b55415bc894e45b02fdd5a5dfde056921b7d23a64c74f80497af48797

FROM ${NODE_IMAGE} AS toolchain
WORKDIR /app
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY vendor/ ./vendor/
RUN npm install --global "$(node -p 'require("./package.json").packageManager')"

FROM toolchain AS build
RUN pnpm install --frozen-lockfile
COPY tsconfig.json tsconfig.tools.json ./
COPY src/ ./src/
COPY tools/ ./tools/
# Compiled tests are not part of the runtime image.
RUN pnpm build && rm -rf dist/test

# Production dependencies come from a separate clean install, so no build or
# development package reaches the runtime image.
FROM toolchain AS runtime-dependencies
RUN pnpm install --frozen-lockfile --prod --ignore-scripts

FROM ${NODE_IMAGE}
ENV NODE_ENV=production
WORKDIR /app
COPY package.json ./
COPY --from=runtime-dependencies /app/node_modules ./node_modules
COPY --from=build /app/dist ./dist
USER node
ENTRYPOINT ["node", "dist/main.js"]
CMD ["serve"]
