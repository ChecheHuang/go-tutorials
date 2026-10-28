# Go + Docker 雙修學習路線

> 目標：**Go 和 Docker 都熟練**——能用 Go 寫出後端服務，也能自己把它容器化、跑起整套依賴、透過 CI 發佈上線。
> 本路線把 go-tutorials（52 課）和 [docker-tutorials](https://github.com/ChecheHuang/docker-tutorials)（25 章）交錯排成 7 個階段。

## 為什麼要交錯學

兩套教學互相依賴，整套學完一個再學另一個都會卡住：

- **Go 需要 Docker**：第 15 課 PostgreSQL 用 `docker run postgres` 起資料庫，第 26 課 Redis 用 `docker-compose`，第 34 課以後的 CI/CD、Prometheus、K8s 全都建立在 Docker 上。在 Windows 上原生裝 Postgres、Redis 很麻煩，用 Docker 起最快。
- **Docker 需要 Go**：docker-tutorials 從第 06 章開始，範例都是 Go 寫的短網址服務 **shorty**，會用到 `go mod`、`CGO_ENABLED=0`、`-ldflags`。沒學過 Go，只能照抄指令，不知道為什麼要這樣寫。

所以做法是：**Go 先跑一段，Docker 補到剛好夠用，再回來 Go**，兩邊輪流往前推。

> 用 Windows 學：先照 docker-tutorials 的 [WINDOWS.md](https://github.com/ChecheHuang/docker-tutorials/blob/master/WINDOWS.md) 把 WSL2 + Docker 設定好。兩套 repo 都建議 clone 在 WSL2 的 `~/tutorials/` 底下。

## 總覽

```
階段 1   Go 01–14        語法、HTTP、Gin、GORM（SQLite）
           │
階段 2   Docker 01–05    基礎概念：image、container、指令        ← 只用現成 image
           │
階段 3   Go 15–22        PostgreSQL、錯誤包裝、中介層、JWT、測試、設定、日誌、benchmark
           │                                                     ← 第 15 課用 Docker 起 Postgres
階段 4   Docker 06–20    Dockerfile、執行期、Compose             ← 看得懂 shorty 了
           │              （Go 第 23 課可快速看過）
階段 5   Go 24–33        泛型、goroutine、Redis、WebSocket、DB 進階、架構進階、gRPC、Wire、MQ、CQRS
           │
階段 6   Docker 21–25    安全、registry、多平台、GitHub Actions、事故演練
           │
階段 7   Go 34–52        CI/CD、可觀測性、K8s、韌性、Go 底層、事故演練、Code Review
```

## 各階段細節

每個階段最後都有「**過關檢查**」：全部做得到再往下走。做不到就回頭補，或用 quiz skill（`go-chapter-quiz`／`docker-chapter-quiz`）測一下哪裡不熟。

### 階段 1：Go 01–14（語法與 Web 基礎）

| 課程 | 內容 |
|------|------|
| Go 01–09 | 變數、控制流程、函式、struct、指標、介面、錯誤、套件、slice／map |
| Go 10–14 | Clean Architecture、`net/http`、Gin、JSON 綁定、GORM |

- 不需要 Docker，第 14 課的 GORM 用 SQLite 就能跑。
- 搭配部落格 API 專案（[GUIDE-BLOG.md](GUIDE-BLOG.md)）一起看。

**過關檢查**
- [ ] 不看教材，用 Gin 寫出一個有 CRUD 的小 API（含 JSON 綁定與驗證）
- [ ] 說得出 value receiver 和 pointer receiver 的差別、什麼時候用哪個
- [ ] 看得懂部落格 API 的 `domain → repository → usecase → handler` 分層，知道請求怎麼一路走下去
- [ ] 會用 `go mod tidy`、`go run`、`go build`

### 階段 2：Docker 01–05（基礎概念）

| 章節 | 內容 |
|------|------|
| Docker 01 | container 是什麼、跟 VM 差在哪 |
| Docker 02 | 安裝、第一個 container |
| Docker 03 | image、container、registry 的關係 |
| Docker 04 | 常用指令與 container 生命週期 |
| Docker 05 | `exec`、`logs`、`inspect` |

- 只用 nginx、postgres、alpine 這些現成的 image，**完全不需要懂 Go**。
- 份量不大，一兩天就能學完。學這段是為了下一階段能用 Docker 起 Postgres。

**過關檢查**
- [ ] 用一行 `docker run` 起一個 Postgres，從本機連進去建表
- [ ] 說得出 image 和 container 的差別，以及 container 刪掉後資料為什麼會不見
- [ ] 會用 `docker ps -a`、`logs -f`、`exec -it`、`rm`、`rmi` 管理 container
- [ ] 知道 `-p 5432:5432` 前後兩個數字各代表什麼

### 階段 3：Go 15–22（資料庫與工程品質）

| 課程 | 內容 |
|------|------|
| Go 15 | PostgreSQL、Schema、Index（**用階段 2 學的 `docker run` 起 Postgres**） |
| Go 16–18 | Error Wrapping、中介層、JWT 認證 |
| Go 19–22 | 單元測試、Config 管理、結構化日誌、Benchmark |

- 第 20 課（設定走環境變數）、第 21 課（JSON 日誌寫 stdout）都是後面容器化的基礎，會在 Docker 第 05、14 章再遇到。

**過關檢查**
- [ ] 部落格 API 接上 Docker 裡的 Postgres 正常運作
- [ ] 會用 `fmt.Errorf("%w")` 包錯誤，用 `errors.Is`／`errors.As` 判斷
- [ ] 寫得出表格驅動測試，`go test -cover` 看覆蓋率
- [ ] 服務的設定都從環境變數讀，log 是 JSON 格式

### 階段 4：Docker 06–20（Dockerfile、執行期、Compose）

| 章節 | 內容 |
|------|------|
| Docker 06–11 | Dockerfile、layer 快取、multi-stage、base image、build context、BuildKit |
| Docker 12–16 | 網路、volume、設定與機密、資源限制、healthcheck 與 graceful shutdown |
| Docker 17–20 | Compose 基礎、多服務、開發流程（熱重載）、除錯 |

- 這時已經看得懂 shorty 的 Go 程式碼，會知道 `CGO_ENABLED=0`、`-ldflags -X main.version` 為什麼要這樣寫。
- **Go 第 23 課 Docker 可以快速看過**：它講的是部落格 API 的 Dockerfile，這段 Docker 06–20 涵蓋得更完整。看的時候拿它當練習，用學到的東西評估那份 Dockerfile 還能怎麼改進。

**過關檢查**
- [ ] **自己幫部落格 API 寫一份 multi-stage Dockerfile**，image 小於 30MB、以非 root 使用者執行
- [ ] **寫一份 compose.yaml**，讓部落格 API + Postgres 一行 `docker compose up` 就起來，資料用 named volume 保存
- [ ] 說得出 layer 快取為什麼要先 `COPY go.mod go.sum` 再 `COPY . .`
- [ ] 解釋得出 container 裡的 `localhost` 指的是誰、container 之間怎麼用名字互連
- [ ] `docker stop` 時服務會 graceful shutdown，不會被強制砍掉

### 階段 5：Go 24–33（並發、即時、進階架構）

| 課程 | 內容 |
|------|------|
| Go 24–25 | 泛型、Goroutine 並發 |
| Go 26–28 | Redis 快取、WebSocket、資料庫進階 |
| Go 29–33 | Clean Arch 進階、gRPC、Wire DI、Message Queue、CQRS |

- 第 26 課的 Redis 直接用 docker-compose 起，有了階段 4 會很輕鬆。
- 第 29 課的 Graceful Shutdown、Health Check，跟 Docker 第 16 章是同一件事的兩面：一個從程式碼這側講，一個從容器那側講。
- 從這裡開始搭配搶票系統（`ticket-system/`）。
- 需要 RabbitMQ、Kafka 之類的服務時，都用 compose 起，不要裝在本機。

**過關檢查**
- [ ] 說得出 goroutine 洩漏怎麼發生，會用 `context` 取消、用 `WaitGroup` 等待
- [ ] 用 compose 起 Redis + Postgres，實作 cache-aside
- [ ] 看得懂搶票系統怎麼避免超賣
- [ ] 部落格 API 或搶票系統的 `/healthz`、`/readyz` 接上 compose 的 healthcheck

### 階段 6：Docker 21–25（上線）

| 章節 | 內容 |
|------|------|
| Docker 21–22 | image 安全（non-root、掃描）、tag 策略與 registry |
| Docker 23 | 多平台 build（amd64／arm64） |
| Docker 24 | GitHub Actions 自動 build、掃描、push |
| Docker 25 | 事故演練：OOM、磁碟塞滿、時區、DNS、殭屍行程 |

- 接下來 Go 的 CI/CD、K8s 都需要這些。

**過關檢查**
- [ ] 用 Trivy 掃自己的 image，看得懂報告、知道怎麼修
- [ ] 說得出為什麼不要只用 `latest` tag，以及 tag 和 digest 的差別
- [ ] **幫部落格 API 加一份 GitHub Actions**：測試 → build → 掃描 → push 到 GHCR
- [ ] 看到 exit code 137 知道是被 OOM kill，會查 `OOMKilled`

### 階段 7：Go 34–52（DevOps、韌性、底層）

| 課程 | 內容 |
|------|------|
| Go 34–38 | CI/CD、Prometheus、pprof、OpenTelemetry、Kubernetes |
| Go 39–42 | Circuit Breaker、分散式容錯、高可用、分散式一致性 |
| Go 43–46 | GMP 排程器、GC、逃逸分析、Go 常見陷阱 |
| Go 47–52 | 事故演練（goroutine 洩漏、連線池、記憶體、死鎖、連鎖失敗）、Code Review |

- 第 34 課 CI/CD 學過 Docker 24 會很快，重點放在 Go 專屬的 lint、test、coverage。
- 第 35、37 課的 Prometheus、Jaeger 等服務都用 compose 起。
- 第 38 課 K8s 的 Probe、資源限制，就是 Docker 第 15、16 章那些觀念換一個地方設定。
- 第 44 課 GC 的 `GOMEMLIMIT` 跟 Docker 第 15 章的記憶體限制是同一件事，可以兩邊對照著看。
- 第 47–51 課的 Go 事故演練跟 Docker 第 25 章的容器事故演練互補：一邊是程式本身出問題，一邊是執行環境出問題。

**過關檢查**
- [ ] 部落格 API 有 Prometheus 指標、分散式追蹤，能在 Grafana 上看到
- [ ] 把部落格 API 部署到本機 K8s（kind 或 minikube），Probe 和資源限制都設好
- [ ] 遇到記憶體一直漲時，分得出是 Go 的問題（heap、goroutine 洩漏）還是容器的問題（limit 設太小）
- [ ] 能 review 別人的 Go PR 和 Dockerfile，指出問題

## 建議節奏

| 階段 | 內容量 | 參考時間（每天 1–2 小時） |
|------|------|------|
| 1 | Go 14 課 | 3–4 週 |
| 2 | Docker 5 章 | 3–5 天 |
| 3 | Go 8 課 | 2–3 週 |
| 4 | Docker 15 章 | 3–4 週 |
| 5 | Go 10 課 | 4–5 週 |
| 6 | Docker 5 章 | 1–2 週 |
| 7 | Go 19 課 | 6–8 週 |

總共大約 5–6 個月。時間只是參考，**以過關檢查為準**，不要為了趕進度跳過。

## 讓兩邊真的熟練的做法

1. **每階段的「過關檢查」自己動手做**，不要只看懂教材。尤其階段 4、6 那幾項「幫部落格 API 寫 Dockerfile／compose／CI」，是把兩套串起來的關鍵。
2. **每章先看 STORY.md 再看 README**：先有直覺，再看細節。
3. **學完一章就用 quiz skill 測一下**：在 repo 裡跟 Claude 說「考考我第 X 章」。
4. **遇到 Go 和 Docker 講同一件事的地方，兩邊對照看**：

| 主題 | Go | Docker |
|------|------|------|
| 設定走環境變數 | 20 Config | 14 設定與機密 |
| JSON 日誌寫 stdout | 21 結構化日誌 | 05 exec／logs |
| Graceful shutdown、health check | 29 Clean Arch 進階 | 16 healthcheck 與 shutdown |
| 記憶體上限 | 44 GC（`GOMEMLIMIT`） | 15 資源限制 |
| CI/CD | 34 CI/CD | 24 GitHub Actions |
| 事故演練 | 47–51 | 25 |
| K8s | 38 Kubernetes | 21–23 是上 K8s 前的準備 |

5. **Rust 等這條路線走完再開始**：那時 Go 和 Docker 都熟了，Rust 第 46 章 Docker 可以快速看過，專心在 Rust 本身。
