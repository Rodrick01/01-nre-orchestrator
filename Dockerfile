FROM golang:1.26-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o aico-agent ./cmd/aico
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o reconciler-agent ./cmd/reconciler

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 agent
USER agent
WORKDIR /home/agent
COPY --from=builder /app/aico-agent /app/reconciler-agent ./

# docker-compose.yml picks the agent to run.
CMD ["./reconciler-agent"]
