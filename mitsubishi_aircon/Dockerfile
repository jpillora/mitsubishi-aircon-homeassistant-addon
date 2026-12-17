FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.2.0
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X main.version=$VERSION" -o /mitsubishi-aircon .

FROM scratch

LABEL org.opencontainers.image.source="https://github.com/jpillora/mitsubishi-aircon-homeassistant-addon" \
      org.opencontainers.image.title="Mitsubishi Electric ECHONET Lite" \
      org.opencontainers.image.licenses="MIT" \
      io.hass.type="addon"

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /mitsubishi-aircon /mitsubishi-aircon
ENTRYPOINT ["/mitsubishi-aircon"]
