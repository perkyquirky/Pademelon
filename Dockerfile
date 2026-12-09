FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
# The image download from a URL verifies the certificate of the server.
# The scratch image has no CA bundle, so the build stage supplies one.
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/pademelon ./cmd/pademelon

FROM scratch

COPY --from=build /out/pademelon /pademelon
# Go reads this path for the trusted CAs on Linux.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

EXPOSE 8088

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/pademelon", "-healthcheck"]

ENTRYPOINT ["/pademelon"]
