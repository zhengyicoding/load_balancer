# One Dockerfile for every binary: docker build --build-arg CMD=lb|backend -f deploy/docker/Dockerfile .
# Build context is the repo root.
FROM golang:1.25-alpine AS build
ARG CMD=lb
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/${CMD}

# alpine (not distroless) so compose healthchecks can use busybox wget.
FROM alpine:3.22
RUN adduser -D -u 10001 app
COPY --from=build /out/app /app
USER app
ENTRYPOINT ["/app"]
