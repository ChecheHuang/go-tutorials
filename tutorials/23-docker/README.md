# 第二十三課：Docker 容器化部署

> **一句話總結**：Docker 把你的程式和所有依賴打包成一個「容器」，做到「在我電腦上可以跑，在任何電腦上都可以跑」。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | **重點**：Docker 是現代後端開發的標配 |
| 🔴 資深工程師 | 多階段建構、映像最佳化、docker-compose 生產配置 |

## 你會學到什麼？

- 什麼是 Docker，為什麼需要它（解決什麼問題）
- Docker 的三個核心概念：Dockerfile、Image（映像）、Container（容器）
- 撰寫多階段建置的 Dockerfile（把映像從 800MB 縮到 15MB！）
- 用 docker-compose 一鍵啟動應用程式
- 常用的 Docker 指令速查

## 前置需求

- 安裝 [Docker Desktop](https://www.docker.com/products/docker-desktop/)（Windows/Mac 都有）

## Docker 基本概念

### 三個核心概念

```
Dockerfile     →  映像（Image）  →  容器（Container）
（食譜）           （蛋糕模具）        （實際的蛋糕）

Dockerfile: 描述如何建置映像的「說明書」
Image:      唯讀的模板，包含應用程式和所有依賴
Container:  Image 的執行實例（可以有多個容器使用同一個 Image）
```

### 為什麼需要 Docker？

沒有 Docker：
```
「在我電腦上可以跑」→ 但在別人電腦/伺服器上不行
原因：Go 版本不同、缺少 SQLite、環境變數不同...
```

有 Docker：
```
把應用程式 + 所有依賴打包成一個容器
→ 在任何安裝了 Docker 的機器上都能跑
```

## Dockerfile 逐行解析

```dockerfile
# === 階段 1：建置（Builder Stage）===
FROM golang:1.26-alpine AS builder
# 使用 Go 1.26 的 Alpine 版本作為基底映像（要跟 go.mod 的 go 版本一致）
# Alpine 是超輕量的 Linux 發行版（~5MB）
# AS builder 是給這個階段取名字

WORKDIR /app
# 設定工作目錄，後續命令都在這個目錄下執行

COPY go.mod go.sum ./
RUN go mod download
# 先只複製 go.mod 和 go.sum，然後下載依賴
# 這是 Docker 的快取優化技巧：
# 只有 go.mod 變化時才重新下載依賴
# 如果只改了程式碼，這一層會使用快取

COPY . .
# 複製所有原始碼

RUN CGO_ENABLED=0 go build -o /app/server ./cmd/server/
# 編譯 Go 程式
# CGO_ENABLED=0：不使用 CGO，產生不依賴 C 函式庫的靜態執行檔
# 專案用的 glebarez/sqlite（底層 modernc.org/sqlite）是純 Go 實作，所以不需要 CGO
# 如果換成 mattn/go-sqlite3 這類包 C 函式庫的驅動，就得改成 CGO_ENABLED=1 並安裝 gcc、musl-dev

# === 階段 2：執行（Runtime Stage）===
FROM alpine:3.19
# 使用乾淨的 Alpine 作為最終映像
# 不需要 Go 編譯器了，只需要執行環境

RUN apk add --no-cache ca-certificates
# apk 是 Alpine 的套件管理器，--no-cache 不保留下載快取，減小映像大小
# ca-certificates：HTTPS 需要的 CA 憑證
# 純 Go 的 SQLite 編進執行檔裡了，不用再裝 sqlite-libs

WORKDIR /app

COPY --from=builder /app/server .
COPY --from=builder /app/config.yaml .
# 從 builder 階段複製編譯好的二進位檔和設定檔
# 不需要原始碼和 Go 工具鏈

RUN mkdir -p /app/data
# 建立資料目錄

ENV SERVER_MODE=release
ENV DATABASE_DSN=/app/data/blog.db
ENV SERVER_PORT=8080
ENV LOG_FORMAT=json
ENV LOG_LEVEL=info
# 設定環境變數，覆蓋 config.yaml 的預設值
# 名稱由設定鍵轉換而來：server.mode → SERVER_MODE、database.dsn → DATABASE_DSN

EXPOSE 8080
# 聲明容器使用的埠號（文件性質，不會自動開放）

CMD ["./server"]
# 容器啟動時執行的命令
```

### 多階段建置的好處

| | 建置階段 | 最終映像 |
|---|---|---|
| 包含 | Go 工具鏈 + 原始碼 + 依賴 | 只有二進位檔 |
| 大小 | ~800MB | ~15MB |

## docker-compose.yml 逐行解析

```yaml
version: "3.8"

services:
  blog-api:                          # 服務名稱
    build: .                          # 使用當前目錄的 Dockerfile 建置
    container_name: blog-api          # 容器名稱
    ports:
      - "8080:8080"                   # 主機埠:容器埠
    environment:                      # 環境變數
      - SERVER_MODE=release
      - DATABASE_DSN=/app/data/blog.db
      - JWT_SECRET=please-change-this-in-production   # release 模式要求至少 32 字元
      - JWT_EXPIRATION=24h
      - SERVER_PORT=8080
    volumes:
      - blog-data:/app/data           # 掛載資料卷（持久化）
    restart: unless-stopped           # 自動重啟策略

volumes:
  blog-data:                          # 定義命名資料卷
```

### Volume（資料卷）

```
沒有 Volume：容器刪除後，SQLite 資料庫也跟著消失
有 Volume：  資料庫儲存在主機上，容器刪除後資料仍在
```

## 常用 Docker 指令

### 映像相關

```bash
# 建置映像
docker build -t blog-api .

# 查看所有映像
docker images

# 刪除映像
docker rmi blog-api
```

### 容器相關

```bash
# 啟動容器
docker run -d -p 8080:8080 --name blog blog-api

# 查看執行中的容器
docker ps

# 查看容器日誌
docker logs blog
docker logs -f blog    # 持續追蹤

# 進入容器（除錯用）
docker exec -it blog sh

# 停止容器
docker stop blog

# 刪除容器
docker rm blog
```

### docker-compose 相關

```bash
# 建置並啟動（背景執行）
docker-compose up -d --build

# 查看日誌
docker-compose logs -f

# 停止
docker-compose down

# 停止並刪除資料卷
docker-compose down -v
```

## 動手做

### 步驟 1：建置映像

```bash
cd /path/to/blog-api
docker build -t blog-api .
```

### 步驟 2：啟動容器

```bash
docker run -d -p 8080:8080 -e JWT_SECRET=my-secret blog-api
```

### 步驟 3：測試

```bash
curl http://localhost:8080/api/v1/articles
```

### 或者用 docker-compose（更簡單）

```bash
docker-compose up -d --build
curl http://localhost:8080/api/v1/articles
docker-compose logs -f
docker-compose down
```

## 在專案中的對應

部落格專案根目錄的 `Dockerfile` 和 `docker-compose.yml` 就是用這一課學到的技術寫成的。

## 對照 TypeScript

| 概念 | Node / TypeScript | Go |
|------|-----------|-----|
| 建置產物 | `tsc` 輸出的 `dist/*.js`，**執行時還需要** Node runtime + `node_modules` | 一個編譯好的**原生執行檔**，執行時不需要 Go |
| 依賴快取層 | 先 `COPY package*.json` → `RUN npm ci` | 先 `COPY go.mod go.sum` → `RUN go mod download` |
| 最終映像基底 | `node:22-alpine` / `node:22-slim`（必須有 node） | `alpine`；純 Go（`CGO_ENABLED=0`）時甚至可以用 `gcr.io/distroless/static` 或 `scratch` |
| 最終映像要帶什麼 | `dist/` + 正式依賴的 `node_modules`（`npm ci --omit=dev`） | 只有執行檔（加上需要的設定檔、CA 憑證） |
| 典型大小 | 常見一兩百 MB 起跳（視依賴而定） | 十幾 MB 甚至更小 |
| 啟動指令 | `CMD ["node", "dist/server.js"]` | `CMD ["./server"]` |
| 跨平台 | JS 本身跨平台，但原生模組（如 `bcrypt`、`sharp`）要在目標平台安裝 | 用 `GOOS` / `GOARCH` 交叉編譯（例如 `GOOS=linux GOARCH=arm64`） |

```dockerfile
# Node + TypeScript：多階段，但最終映像仍要有 node 與 node_modules
FROM node:22-alpine AS builder
WORKDIR /app
COPY package*.json ./
RUN npm ci
COPY . .
RUN npm run build                      # tsc → dist/

FROM node:22-alpine
WORKDIR /app
ENV NODE_ENV=production
COPY package*.json ./
RUN npm ci --omit=dev                  # 正式依賴還是要裝進來
COPY --from=builder /app/dist ./dist
EXPOSE 8080
CMD ["node", "dist/server.js"]
```

```dockerfile
# Go：多階段，最終映像只放一個執行檔
FROM golang:1.26-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /server ./cmd/server/   # 純 Go 依賴時可做成完全靜態

FROM gcr.io/distroless/static-debian12
COPY --from=builder /server /server
EXPOSE 8080
CMD ["/server"]
```

> 本專案的 `Dockerfile` 用 `CGO_ENABLED=0` 搭配 `alpine`（見上方逐行解析）。因為所有依賴（包括 SQLite 驅動）都是純 Go，也可以像上面這樣直接換成 distroless，映像會更小。

**心智轉換**：

- **Go 的多階段建置「丟掉的東西」多得多**。Node 的多階段只能丟掉 TypeScript 編譯器和 devDependencies，runtime 與 `node_modules` 還是得帶著；Go 連語言本身都不用帶，最終映像只剩一個執行檔。
- **`go mod download` ≈ `npm ci`，但沒有「正式依賴另裝一次」這一步**。Go 的依賴在編譯時就已經被編進執行檔，所以 runtime 階段不需要任何套件管理器。
- **小心 CGO**。只要用到 C 函式庫（`CGO_ENABLED=1`），執行檔就會動態連結 libc，最終映像就不能用 `scratch`，而且 builder 和 runtime 的 libc 要相容（alpine 的 musl 對 alpine）。這就像 Node 的原生模組要在相同平台編譯。
- **不需要 `NODE_ENV=production` 這類旗標決定行為**。Go 執行檔沒有「開發 / 正式」兩種 runtime 模式，行為差異都靠你自己的設定（第 20 課的環境變數）控制。

## 常見問題 FAQ

### Q: Docker 容器和虛擬機（VM）有什麼差別？

```
虛擬機（VM）：
  模擬整個電腦（含 CPU、記憶體、作業系統）
  → 很重（幾 GB），啟動慢（幾分鐘）

Docker 容器：
  共用主機的作業系統核心，只隔離應用程式
  → 很輕（幾 MB），啟動快（幾秒）
```

### Q: Dockerfile 中的 `RUN`、`COPY`、`CMD` 差在哪？

| 指令 | 執行時機 | 用途 |
|------|---------|------|
| `RUN` | **建置映像時**（`docker build`） | 安裝套件、執行設定命令 |
| `COPY` | **建置映像時**（`docker build`） | 複製檔案到映像裡 |
| `CMD` | **啟動容器時**（`docker run`） | 容器啟動時執行的命令 |

### Q: 什麼是 Layer（層）？

Dockerfile 的每一行指令都建立一個「層」，Docker 會快取這些層。如果某一層沒有變化，就不需要重新執行，大幅加速建置速度。這就是為什麼先 `COPY go.mod go.sum` 再 `RUN go mod download`，而不是直接 `COPY . .`。

## 練習

1. **查看映像大小**：執行 `docker images`，比較 `golang:1.26-alpine`（建置用）和你建置的映像的大小差異
2. **修改埠號**：把 `docker-compose.yml` 的 `SERVER_PORT` 改為 `3000`，並更新 `ports` 映射為 `"3000:3000"`
3. **進入容器**：用 `docker exec -it blog-api sh` 進入容器，用 `ls /app` 查看裡面有什麼
4. **測試持久化**：用 docker-compose 啟動後，新增一篇文章，然後 `docker-compose down` 再 `docker-compose up -d`，確認文章還在（因為有 Volume）

## 整個教學系列完成！

恭喜你完成了 18 課的 Go 完整教學！

```
你現在掌握了：
  ✅ Go 語言基礎（變數、型別、控制流程、函式、結構體、指標）
  ✅ Go 進階概念（介面、錯誤處理、套件、切片、映射）
  ✅ 架構設計（Clean Architecture、依賴注入）
  ✅ Web 開發（HTTP、Gin、JSON、GORM）
  ✅ 進階功能（中介層、JWT 認證、單元測試、Docker）

下一步：閱讀 TUTORIAL.md，理解完整的部落格 API 專案！
```
