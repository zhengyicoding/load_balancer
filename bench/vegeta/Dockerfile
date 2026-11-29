# vegeta as a container on the compose network (bench/load.sh, M8). The version
# is pinned by the VEGETA_VERSION build arg (Makefile default); it is never in
# go.mod.
FROM golang:1.25-alpine AS build
ARG VEGETA_VERSION=v12.12.0
RUN CGO_ENABLED=0 GOBIN=/out go install -trimpath "github.com/tsenart/vegeta/v12@${VEGETA_VERSION}"

FROM alpine:3.22
COPY --from=build /out/vegeta /usr/local/bin/vegeta
ENTRYPOINT ["vegeta"]
