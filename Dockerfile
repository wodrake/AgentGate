FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /binout/ ./cmd/...
FROM alpine:3.20
COPY --from=build /binout/ /usr/local/bin/
COPY config.yaml /config.yaml
USER 65532
CMD ["agentgate","-listen",":8080"]
