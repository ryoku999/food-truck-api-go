FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/food-truck ./cmd/api
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 app
COPY --from=build /out/food-truck /usr/local/bin/food-truck
USER app
EXPOSE 8000
ENTRYPOINT ["/usr/local/bin/food-truck"]
