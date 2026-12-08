FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/dnshe-go .

FROM alpine:3.22

RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 app
WORKDIR /app
COPY --from=build /out/dnshe-go /usr/local/bin/dnshe-go
RUN mkdir -p /data && chown -R app:app /app /data
USER app
EXPOSE 9999
# 存活探针只看进程能否响应，同步失败不应导致容器被重启。
# 必须清掉代理变量：busybox 的 wget 不认 NO_PROXY，容器配了 HTTP_PROXY 时
# 会把对 127.0.0.1 的探针也发给代理，导致一直 unhealthy。
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD sh -c 'env -u http_proxy -u HTTP_PROXY -u https_proxy -u HTTPS_PROXY \
    wget -q -O /dev/null "http://127.0.0.1:${PORT:-9999}/healthz"' || exit 1
ENTRYPOINT ["dnshe-go"]
CMD ["-l", "127.0.0.1:9999", "-c", "/data/config.json"]
