# Build context is the repo root (see docker-compose.yml).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY engine ./engine
COPY api ./api
COPY connectors ./connectors
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/engine ./engine/cmd/engine

FROM alpine:3.22
# docker-cli: the engine starts container skills through the host's Docker daemon.
# git: repo runs clone the repository and push fix branches back to it.
# libwebp-tools: cwebp, for the WebP copies in website fix packs.
RUN apk add --no-cache ca-certificates wget docker-cli git libwebp-tools && adduser -D -u 10001 swarm && mkdir -p /data && chown swarm /data
WORKDIR /app
COPY --from=build /out/engine /app/engine
COPY skills /app/skills
COPY missions /app/missions
USER swarm
ENV SWARM_DATA_DIR=/data SWARM_HTTP_ADDR=:8080 SWARM_SKILLS_DIR=/app/skills SWARM_MISSIONS_DIR=/app/missions
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s CMD wget -qO- http://localhost:8080/healthz || exit 1
ENTRYPOINT ["/app/engine"]
