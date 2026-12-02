FROM node:24.11.0-bookworm-slim

WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --no-audit --no-fund \
    && install -d -m 0700 -o node -g node /state \
    && install -m 0600 -o node -g node /dev/null /state/.volume

COPY worker.mjs auth.mjs outbound.mjs ./
ENV NODE_ENV=production
USER node
CMD ["node", "worker.mjs"]
