# syntax=docker/dockerfile:1

# Floorproof: the Rust comparator, the Go service and the built UI on a slim
# Debian runtime. The three build stages are independent, so BuildKit runs
# them in parallel.

# 1. Rust comparator (floorproof-compare). Its tests run in CI.
FROM rust:1.95.0-slim-trixie AS compare
WORKDIR /src/compare
COPY compare/ ./
RUN cargo build --release --locked

# 2. Go service (floorproof): run the tests, then build a static binary.
#    modernc.org/sqlite is pure Go, so cgo stays off for the tests and the build.
FROM golang:1.27.4-trixie AS server
ENV CGO_ENABLED=0
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN go test ./... \
 && go build -trimpath -ldflags "-s -w" -o /out/floorproof .

# 3. Web UI (Vite build into dist/).
FROM node:24.22.3-trixie-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 4. Runtime: two binaries and static files. Nothing makes outbound TLS calls,
#    so no extra packages are installed.
FROM debian:trixie-20261123-slim
# The service runs as app (uid and gid 10001). /data holds the SQLite database;
# docker-entrypoint.sh re-owns it when a root-owned volume is mounted there.
RUN groupadd --system --gid 10001 app \
 && useradd --system --uid 10001 --gid app --no-create-home --home-dir /nonexistent app \
 && mkdir /data \
 && chown app:app /data
COPY --from=compare /src/compare/target/release/floorproof-compare /usr/local/bin/floorproof-compare
COPY --from=server /out/floorproof /usr/local/bin/floorproof
COPY --from=web /src/web/dist /app/web
# --chmod keeps the script executable even when the checkout lost the mode bit
# (for example on Windows).
COPY --chmod=0755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV PORT=8080 \
    FLOORPROOF_DB=/data/floorproof.db \
    STATIC_DIR=/app/web \
    FLOORPROOF_COMPARE_BIN=/usr/local/bin/floorproof-compare
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["floorproof", "healthcheck"]
ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["floorproof", "serve"]
