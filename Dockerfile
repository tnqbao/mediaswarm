FROM golang:1.25.0-alpine AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o mediaswarm ./cmd/mediaswarm

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata ffmpeg && \
    addgroup -S app && adduser -S -G app app && \
    mkdir -p /var/lib/mediaswarm && chown -R app:app /var/lib/mediaswarm

WORKDIR /app

COPY --from=builder /build/mediaswarm /usr/local/bin/mediaswarm

USER app

VOLUME ["/var/lib/mediaswarm"]
EXPOSE 8080

ENTRYPOINT ["mediaswarm"]
CMD ["serve"]
