FROM golang:1.25.0-alpine AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o mswarm ./cmd/mswarm

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata ffmpeg && \
    addgroup -S app && adduser -S -G app app && \
    mkdir -p /var/lib/mediaswarm && chown -R app:app /var/lib/mediaswarm

WORKDIR /app

COPY --from=builder /build/mswarm /usr/local/bin/mswarm

USER app

VOLUME ["/var/lib/mediaswarm"]
EXPOSE 8080

ENTRYPOINT ["mswarm"]
CMD ["serve"]
