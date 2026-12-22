FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /relay ./cmd/relay

FROM alpine:3.23
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates
COPY --from=build /relay /usr/local/bin/relay
USER 65532:65532
EXPOSE 8080 8081
ENTRYPOINT ["relay"]
HEALTHCHECK --interval=15s --timeout=5s --start-period=5s --retries=3 CMD ["relay", "healthcheck"]
