# PR #8：Dockerfile：開啟 CGO 以支援 SQLite

**作者**：@ray　**檔案**：`Dockerfile`　**難度**：⭐

## PR 描述

> SQLite 是 C 寫的，Go 要用 SQLite 一定要開 CGO（網路上的教學都這樣寫）。
> 現在的 Dockerfile 用預設值編譯，我怕在某些環境會有問題，所以明確開啟 CGO，並裝好編譯器和 runtime 需要的共享函式庫。
>
> - builder：`apk add gcc musl-dev`，`CGO_ENABLED=1`
> - runtime：加裝 `sqlite-libs`
> - `docker build` 成功、容器可以正常啟動 ✅

## Diff

```diff
 # === 階段 1：建置階段 ===
 # 使用 Go 官方映像進行編譯
 FROM golang:1.23-alpine AS builder
 
+# 安裝 CGO 所需的 C 編譯器（SQLite 需要）
+RUN apk add --no-cache gcc musl-dev
+
 WORKDIR /app
 
 # 先複製 go.mod 和 go.sum，利用 Docker 快取層加速重複建置
 COPY go.mod go.sum ./
 RUN go mod download
 
 # 複製所有原始碼
 COPY . .
 
 # 編譯為靜態二進位檔
-RUN go build -o /app/server ./cmd/server/
+RUN CGO_ENABLED=1 go build -o /app/server ./cmd/server/
 
 # === 階段 2：執行階段 ===
 # 使用最小化的 Alpine 映像，減小最終映像大小
 FROM alpine:3.19
 
-# 安裝 CA 憑證（HTTPS 需要）
-RUN apk add --no-cache ca-certificates
+# 安裝 SQLite 執行時所需的共享函式庫與 CA 憑證
+RUN apk add --no-cache ca-certificates sqlite-libs
```

（`golang:*-alpine` 映像沒有 gcc，`go build` 在沒有 C 編譯器時會自動停用 CGO——所以原本的 binary 其實已經是 `CGO_ENABLED=0` 編出來的。）

## 你的 review

1. 這個專案用的是哪一個 SQLite 驅動？（提示：`go.mod`、`tutorials/14-gorm-database/main.go` 的 import 註解）它需要 CGO 嗎？
2. 這個 PR 合併之後，**會壞掉嗎**？如果不會，它的成本是什麼？
3. 註解寫「編譯為靜態二進位檔」，`CGO_ENABLED=1` 之後還是靜態的嗎？
4. 你要怎麼用一兩個指令**證明**不需要 CGO？
5. 這是 blocking 還是 non-blocking？你的 comment 語氣要怎麼拿捏？

<details><summary>參考 review</summary>

### 問題

這個 PR **不會讓任何東西壞掉**——容器照樣能跑。它的問題是「沒必要的成本」，而且理由是錯的：

- 專案用的是 `github.com/glebarez/sqlite`，底層是 `modernc.org/sqlite`——把 SQLite 的 C 程式碼**轉譯成純 Go**，不需要 CGO。需要 CGO 的是 `gorm.io/driver/sqlite`（底層 `mattn/go-sqlite3`），網路教學大多是那一套。
- `CGO_ENABLED=1` 的成本：builder 要裝 gcc / musl-dev（建置變慢、快取層變大）、runtime 要裝 `sqlite-libs`（其實用不到）、binary 變成**動態連結 musl**——換成 `distroless/static` 或 `scratch` 這類 base image 就跑不起來；跨平台編譯（例如在 amd64 上編 arm64）也要另外準備 C 交叉編譯器。
- 「編譯為靜態二進位檔」的註解跟實際行為不符了。

### 重現方式

這個 PR 沒有錯誤的執行結果可以重現，要「證明不需要」：

```bash
# 在 repo 根目錄
CGO_ENABLED=0 go build -o /dev/null ./cmd/server   # 編得過 → 不需要 CGO
go list -deps ./cmd/server | grep -i sqlite         # 看實際用到的 SQLite 套件
```

實際輸出：

```
modernc.org/sqlite/lib
github.com/glebarez/go-sqlite
github.com/glebarez/sqlite
```

沒有 `mattn/go-sqlite3`，也沒有任何需要 C 編譯器的套件。

```bash
go run ./tutorials/52-code-review -pr 8   # 印出這個 PR 的成本分析
```

### 建議修法

維持 `CGO_ENABLED=0`，並把理由寫進註解，避免下一個人再改：

```dockerfile
# 編譯為靜態二進位檔
# 專案用的 glebarez/sqlite（底層 modernc.org/sqlite）是純 Go 實作，不需要 CGO
RUN CGO_ENABLED=0 go build -o /app/server ./cmd/server/

FROM alpine:3.19
# 安裝 CA 憑證（HTTPS 需要）；純 Go 的 SQLite 不需要額外的共享函式庫
RUN apk add --no-cache ca-certificates
```

### 好的 review comment 範例

> **[non-blocking / 建議]** 謝謝注意到 SQLite 的相依！不過我們用的是 `glebarez/sqlite`（底層 `modernc.org/sqlite`，純 Go），不需要 CGO——需要 CGO 的是 `mattn/go-sqlite3`，網路教學多半是那套。
>
> 驗證方式：`CGO_ENABLED=0 go build -o /dev/null ./cmd/server` 可以編過；`go list -deps ./cmd/server | grep -i sqlite` 只會看到 `modernc.org/sqlite`、`glebarez/*`。
>
> 開 CGO 的代價是：builder 多裝 gcc、runtime 多裝 sqlite-libs、binary 改成動態連結 musl（之後想換 distroless/static 會跑不起來），而且「編譯為靜態二進位檔」那行註解就不對了。如果你同意，建議改成明確寫 `CGO_ENABLED=0`，我可以幫忙在註解補上原因。
>
> **[question，另開 issue]** 順手發現：builder 是 `golang:1.23-alpine`，但 `go.mod` 寫的是 `go 1.26.1`。官方 golang 映像預設 `GOTOOLCHAIN=local`，照理 `go mod download` 會因為版本不足而失敗——你那邊 `docker build` 成功是用哪個 base image？如果是本機有快取或改過，我們可能需要一起把 builder 升到 1.26。

### 嚴重度

🟢 **Non-blocking**（或 🟡 視團隊對映像大小 / 供應鏈的要求）。

這一題的重點是**分級**：

- 不會壞、但有成本 → non-blocking，說清楚成本、附驗證方式，**讓作者決定**。
- 如果團隊有「正式映像必須是 static binary」的規範，它就變成 blocking——要引用規範，而不是「我覺得」。
- 語氣：先肯定動機（他在擔心相容性，這是好事），再給事實。這種 PR 最容易被寫成「你錯了」的 comment，讓作者下次不敢動 Dockerfile。

</details>
