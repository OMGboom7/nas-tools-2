FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend
WORKDIR /build/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS builder
WORKDIR /build/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
WORKDIR /build
COPY VERSION ./
COPY backend/cmd backend/cmd
COPY backend/internal backend/internal
COPY package/build-standalone.sh package/
COPY web/backend/user.sites.bin web/backend/
COPY config/default-category.yaml config/
COPY scripts/sqls scripts/sqls
COPY --from=frontend /build/frontend/dist frontend/dist
ARG TARGETOS
ARG TARGETARCH
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" sh package/build-standalone.sh /out/nas-tools

FROM scratch
COPY --from=builder /out/nas-tools /nas-tools
