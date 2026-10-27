# === 階段 1：建置階段 ===
# 使用 Go 官方映像進行編譯
FROM golang:1.23-alpine AS builder

WORKDIR /app

# 先複製 go.mod 和 go.sum，利用 Docker 快取層加速重複建置
COPY go.mod go.sum ./
RUN go mod download

# 複製所有原始碼
COPY . .

# 編譯為靜態二進位檔
# 專案用的 glebarez/sqlite（底層 modernc.org/sqlite）是純 Go 實作，不需要 CGO
RUN CGO_ENABLED=0 go build -o /app/server ./cmd/server/

# === 階段 2：執行階段 ===
# 使用最小化的 Alpine 映像，減小最終映像大小
FROM alpine:3.19

# 安裝 CA 憑證（HTTPS 需要）；純 Go 的 SQLite 不需要額外的共享函式庫
RUN apk add --no-cache ca-certificates

WORKDIR /app

# 從建置階段複製編譯好的二進位檔和設定檔
COPY --from=builder /app/server .
COPY --from=builder /app/config.yaml .

# 建立資料目錄
RUN mkdir -p /app/data

# 設定環境變數（覆蓋 config.yaml 的預設值）
ENV SERVER_MODE=release
ENV DATABASE_DSN=/app/data/blog.db
ENV SERVER_PORT=8080
ENV LOG_FORMAT=json
ENV LOG_LEVEL=info

# 開放埠號
EXPOSE 8080

# 啟動伺服器
CMD ["./server"]
