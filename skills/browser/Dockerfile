# Shared image for the browser skills (lighthouse, axe). Each skill manifest
# picks its script with `command`.
FROM node:22-bookworm-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends chromium fonts-liberation fonts-noto-color-emoji ca-certificates \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY package.json ./
RUN npm install --omit=dev --no-audit --no-fund && npm cache clean --force
COPY common.mjs lighthouse.mjs axe.mjs render.mjs ./

# Chromium writes its profile under HOME; /tmp is writable for uid 65534.
ENV CHROME_PATH=/usr/bin/chromium HOME=/tmp NODE_ENV=production
USER 65534:65534
ENTRYPOINT ["node"]
CMD ["/app/lighthouse.mjs"]
