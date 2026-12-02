# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-build
WORKDIR /src/frontend

COPY frontend/package.json frontend/pnpm-lock.yaml ./
RUN corepack enable && pnpm install --frozen-lockfile

COPY frontend/ ./
COPY docs/examples/image-conversion-cases.json /src/docs/examples/
COPY docs/examples/image-ir-client.json /src/docs/examples/
COPY docs/examples/image-ir-provider.json /src/docs/examples/
COPY docs/examples/image-ir-edit-client.json /src/docs/examples/
COPY docs/examples/image-ir-edit-provider.json /src/docs/examples/
COPY sdk/imagecontract/image.schema.json /src/sdk/imagecontract/
COPY sdk/imagecontract/geometry-rules.json /src/sdk/imagecontract/
COPY internal/protocol/previewassets/fixtures.json /src/internal/protocol/previewassets/
COPY internal/protocol/imagepreview/response-preview-fixtures.json /src/internal/protocol/imagepreview/
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine AS build
WORKDIR /src

ARG TARGETOS
ARG TARGETARCH

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY plugins ./plugins
COPY sdk ./sdk
COPY VERSION ./VERSION

FROM build AS app-build
COPY --from=frontend-build /src/frontend/dist ./internal/web/dist

RUN BUILD_VERSION="$(tr -d '\r\n' < ./VERSION)"; \
    test -n "${BUILD_VERSION}"; \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${BUILD_VERSION}" \
    -o /out/media2api ./cmd/media2api
RUN mkdir -p -m 0770 /out/data

FROM scratch AS release-binary
COPY --from=app-build /out/media2api /media2api

FROM build AS fake-build
RUN BUILD_VERSION="$(tr -d '\r\n' < ./VERSION)"; \
    test -n "${BUILD_VERSION}"; \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${BUILD_VERSION}" \
    -o /out/media2api-fake-provider ./cmd/media2api-fake-provider

FROM alpine:3.22 AS certificates
RUN apk add --no-cache ca-certificates
RUN mkdir -p -m 1777 /tmp

FROM scratch AS runtime
COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=certificates /tmp /tmp
USER 65532:65532

FROM runtime AS fake-provider
COPY --from=fake-build /out/media2api-fake-provider /media2api-fake-provider
EXPOSE 8090
ENTRYPOINT ["/media2api-fake-provider"]

FROM runtime AS media2api
COPY --from=app-build /out/media2api /media2api
COPY --from=app-build --chown=65532:65532 /out/data /data
ENV MEDIA2API_SELF_UPDATE_DIR=/data/updates
EXPOSE 8080
ENTRYPOINT ["/media2api"]
