FROM alpine:3.22

ARG TARGETARCH
ARG TOOL
RUN apk add --no-cache curl ca-certificates && \
    case "$TOOL" in \
      minio) release=RELEASE.2025-04-22T22-12-26Z ;; \
      mc)    release=RELEASE.2025-04-16T18-13-26Z ;; \
      *) exit 1 ;; \
    esac && \
    case "$TOOL/$TARGETARCH" in \
      minio/amd64) sha=53e2a2cb16c5366ea6fbbc479c19ddb4c6a0948273e752f740fb1fbf27bb817c ;; \
      minio/arm64) sha=6c2f3142c94240206123177f4ba1e360daa5d1e0a4962e90757ef4f92c3ab57c ;; \
      mc/amd64)    sha=ac90da87a35641be5a0ac75d49de5161ddb47d629b5ba01261b0ae9e00aea15f ;; \
      mc/arm64)    sha=61bb88e7435919834478ddd4d405a6de6d2c227079da5e8ee9655147398819a0 ;; \
      *) echo "Unsupported tool/architecture: $TOOL/$TARGETARCH" >&2; exit 1 ;; \
    esac && \
    cd /usr/local/bin && \
    curl --proto '=https' --fail --location --silent --show-error --retry 3 \
      "https://github.com/minio/$TOOL/releases/download/$release/$TOOL.linux-$TARGETARCH.$release" -o "$TOOL" && \
    echo "$sha  $TOOL" | sha256sum -c - && chmod 0755 "$TOOL"
