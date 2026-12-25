# syntax=docker/dockerfile:1

# 1. Build the web app.
FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-fund --no-audit
COPY web/ ./
RUN npm run build

# 2. Build the server with the web app embedded.
FROM golang:1.27-alpine AS server
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(cat VERSION)" -o /out/server ./cmd/server \
 && mkdir /out/data

# 3. Ship just the binary. "static" has CA certificates (needed to reach
#    cloud storage) and a non-root user, and nothing else.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=server /out/server /server
COPY --from=server --chown=nonroot:nonroot /out/data /data
ENV DATA_DIR=/data ADDR=:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/server"]
