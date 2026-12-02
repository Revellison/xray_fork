# Builds this fork. Upstream's images are in .github/docker.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o /xray ./main

FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata && mkdir -p /usr/local/share/xray
# Needed by geoip: and geosite: rules
ADD --chmod=644 https://github.com/XTLS/Xray-rules-dat/releases/latest/download/geoip-full.dat /usr/local/share/xray/geoip.dat
ADD --chmod=644 https://github.com/XTLS/Xray-rules-dat/releases/latest/download/geosite-expand.dat /usr/local/share/xray/geosite.dat
COPY --from=build /xray /usr/local/bin/xray
ENTRYPOINT ["/usr/local/bin/xray"]
CMD ["run", "-c", "/usr/local/etc/xray/config.json"]
