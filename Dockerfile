# Build on the host's native platform and cross-compile, so multi-arch
# builds don't need QEMU emulation.
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN GOARM="${TARGETVARIANT#v}" CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/dreamdns-updater . \
 && mkdir -p /out/data /out/config

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/dreamdns-updater /dreamdns-updater
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build /out/config /config
USER 65532:65532
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=1m --timeout=5s CMD ["/dreamdns-updater", "-healthcheck"]
ENTRYPOINT ["/dreamdns-updater"]
