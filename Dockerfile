# Build every binary, then run them from a small base image.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/api      ./cmd/api \
 && CGO_ENABLED=0 go build -o /out/worker   ./cmd/worker \
 && CGO_ENABLED=0 go build -o /out/reconcile ./cmd/reconcile

FROM alpine:3.20
RUN adduser -D -u 10001 app
COPY --from=build /out/ /usr/local/bin/
COPY migrations /migrations
USER app
ENV MIGRATIONS_DIR=/migrations
EXPOSE 8080
ENTRYPOINT ["api"]
