FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /skill .

FROM scratch
COPY --from=build /skill /skill
USER 65534:65534
ENTRYPOINT ["/skill"]
