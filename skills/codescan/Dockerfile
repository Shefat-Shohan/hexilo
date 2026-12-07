# One image for the three code-security tools, wrapped so each speaks the
# skill contract (/in/cell.json in, /out/findings.json out).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /codescan .

FROM zricethezav/gitleaks:v8.21.2 AS gitleaks
FROM ghcr.io/google/osv-scanner:v1.9.2 AS osv

FROM semgrep/semgrep:1.99.0
COPY --from=gitleaks /usr/bin/gitleaks /usr/local/bin/gitleaks
COPY --from=osv /osv-scanner /usr/local/bin/osv-scanner
COPY --from=build /codescan /usr/local/bin/codescan
COPY rules /rules
ENV HOME=/tmp SEMGREP_SEND_METRICS=off SEMGREP_ENABLE_VERSION_CHECK=0
USER 65534:65534
ENTRYPOINT ["/usr/local/bin/codescan"]
