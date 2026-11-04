# Go Tutorials 章節列表與核心考點（52 堂）

> 主線 = **部落格專案**（`internal/`、`cmd/`，01–42 逐步建構）；進階 = **搶票系統**（`ticket-system/`）與 Go 底層 / 事故演練（43–52）。
> 章節內容在 `tutorials/{XX-目錄名}/`，每章有 `README.md`（含「對照 TypeScript」段落）、`STORY.md`（故事版），多數有可跑的 `main.go`。
> 範例程式碼性質：多數章節 `main.go` **可實跑**；15 postgresql、26 redis、30 grpc、32 message-queue、35 prometheus、37 opentelemetry 的 `main.go` 為了免裝外部服務而用純 Go **模擬**，真實寫法在該章 README——出這些章的程式碼題以 README 為準。23 docker、34 cicd、38 kubernetes 沒有 `main.go`，改讀 README 與 `Dockerfile` / `deployment.yaml`。

## 基礎語法

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 01 | variables-types | 變數與型別 | var vs :=、基本型別、zero value、型別轉換 |
| 02 | control-flow | 流程控制 | if/else、for（Go 唯一的迴圈）、switch、defer |
| 03 | functions | 函式 | 多回傳值、具名回傳值、variadic、first-class function |
| 04 | structs-methods | 結構體與方法 | struct 定義、value vs pointer receiver、嵌入 |
| 05 | pointers | 指標 | &/\*、何時用指標、nil pointer |
| 06 | interfaces | 介面 | 隱式實作、空介面、型別斷言、型別 switch |
| 07 | error-handling | 錯誤處理 | error interface、errors.New、多回傳值慣例 |
| 08 | packages-modules | 套件與模組 | go.mod、import 路徑、exported vs unexported |
| 09 | slices-maps | 切片與映射 | slice append/copy、map CRUD、nil slice vs empty slice |

## Web 開發

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 10 | clean-architecture | 整潔架構 | 四層結構、依賴方向、介面隔離 |
| 11 | http-basics | HTTP 基礎 | net/http、Handler interface、ServeMux |
| 12 | gin-framework | Gin 框架 | Router group、Context、gin.H |
| 13 | json-binding | JSON 綁定 | ShouldBindJSON、struct tag、驗證 |
| 14 | gorm-database | GORM 資料庫 | Model、AutoMigrate、CRUD 方法 |
| 15 | postgresql | PostgreSQL | dsn 連線、GORM with PG、migrations |
| 16 | error-wrapping | 錯誤包裝 | fmt.Errorf %w、errors.Is/As、sentinel error |
| 17 | middleware | 中介層 | gin.HandlerFunc、c.Next()、abort |
| 18 | jwt-auth | JWT 認證 | Claims、簽發/驗證、Bearer token |

## 工程品質

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 19 | testing | 測試 | testing.T、table-driven tests、mock interface |
| 20 | config | 設定管理 | viper、環境變數、設定結構體 |
| 21 | structured-logging | 結構化日誌 | zerolog/zap、JSON 輸出、log level |
| 22 | benchmark | 效能測試 | testing.B、b.N、基準比較 |
| 23 | docker | Docker | Dockerfile、multi-stage build、compose |

## 進階特性

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 24 | generics | 泛型 | type constraint、comparable、any |
| 25 | goroutines | Goroutines | go 關鍵字、WaitGroup、channel、select |
| 26 | redis | Redis | SET/GET/TTL、Session、Cache pattern |
| 27 | websocket | WebSocket | gorilla/ws、讀寫 goroutine、hub 模式 |
| 28 | database-advanced | 進階資料庫 | 事務、鎖、N+1 問題、Preload |
| 29 | clean-arch-advanced | 進階整潔架構 | Repository pattern、DI、use case 組合 |

## 基礎設施

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 30 | grpc | gRPC | proto 定義、Unary vs Stream、生成程式碼 |
| 31 | wire | Wire 依賴注入 | Provider、Injector、wire.go |
| 32 | message-queue | 訊息佇列 | RabbitMQ/Kafka、Producer/Consumer、ACK |
| 33 | cqrs | CQRS | Command vs Query 分離、Event sourcing |
| 34 | cicd | CI/CD | GitHub Actions、pipeline 階段、artifact |

## 可觀測性

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 35 | prometheus | Prometheus | Counter/Gauge/Histogram、/metrics、PromQL |
| 36 | pprof | pprof 效能分析 | CPU profile、heap profile、火焰圖解讀 |
| 37 | opentelemetry | OpenTelemetry | Span、Trace、Context 傳播 |

## 高可用與分散式

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 38 | kubernetes | Kubernetes | Deployment/Service/ConfigMap、滾動更新 |
| 39 | circuit-breaker | 熔斷器 | Closed/Open/Half-Open 狀態、gobreaker |
| 40 | failure-modeling | 故障建模 | 故障類型、注入測試、降級策略 |
| 41 | high-availability | 高可用 | 多副本、健康檢查、graceful shutdown |
| 42 | distributed-consistency | 分散式一致性 | CAP 定理、最終一致性、Saga pattern |

## Go 底層與事故演練

| 編號 | 目錄名稱 | 主題 | 核心考點 |
|------|---------|------|---------|
| 43 | gmp-scheduler | GMP 排程器 | G/M/P 角色、本地/全域 run queue、work stealing、搶佔、syscall 時 P 交接、GOMAXPROCS |
| 44 | garbage-collector | 垃圾回收 | 三色標記清除、write barrier、STW、GOGC、GOMEMLIMIT、gctrace 判讀 |
| 45 | escape-analysis | 逃逸分析與記憶體配置 | stack vs heap、-gcflags=-m、常見逃逸原因、預先配置容量、sync.Pool、allocs/op |
| 46 | go-gotchas | Go 常見陷阱 | nil interface、loop 變數捕獲、map 併發寫入、slice 共用底層陣列、defer 在迴圈、resp.Body 未關 |
| 47 | incident-goroutine-leak | 事故：Goroutine 洩漏 | 症狀判讀、NumGoroutine、pprof goroutine、ctx.Done、有緩衝 channel 修正 |
| 48 | incident-db-pool | 事故：DB 連線池耗盡 | sql.DB.Stats（InUse/WaitCount）、rows.Close、交易未結束、N+1、EXPLAIN、索引 |
| 49 | incident-memory-growth | 事故：記憶體一直漲 | ReadMemStats、heap profile inuse vs alloc、無上限快取、子 slice 持有大陣列、Ticker.Stop |
| 50 | incident-deadlock | 事故：死鎖 | 加鎖順序、Mutex 不可重入、goroutine dump 判讀、deadlock 偵測的限制、逾時保護 |
| 51 | incident-cascading-failure | 事故：連鎖失敗與容量估算 | timeout、退避+jitter、重試預算、熔斷、bulkhead、load shedding、Little's Law、p99 |
| 52 | code-review | Code Review 實戰 | check-then-act 競態、事件重播、GORM 查詢陷阱、業務規則缺漏、blocking vs nit、review comment 寫法 |

## 「建議下一步」相依對照（答錯 → 建議複習）

- 04 structs-methods 錯 → 複習 05 pointers；往後接 06 interfaces
- 05 pointers 錯 → 複習 01 variables-types（zero value）；往後接 04 structs-methods（pointer receiver）、45 escape-analysis
- 06 interfaces 錯 → 複習 04 structs-methods（method set）；往後接 10 clean-architecture、19 testing（mock interface）、46 go-gotchas（nil interface）
- 07 error-handling 錯 → 複習 03 functions（多回傳值）；往後接 16 error-wrapping
- 09 slices-maps 錯 → 複習 05 pointers；往後接 46 go-gotchas（共用底層陣列、map 併發寫）、49 incident-memory-growth
- 10 clean-architecture 錯 → 複習 06 interfaces；往後接 29 clean-arch-advanced、31 wire
- 12/17 gin-framework/middleware 錯 → 複習 11 http-basics（Handler interface）；往後接 18 jwt-auth
- 14 gorm-database 錯 → 複習 13 json-binding（struct tag）；往後接 28 database-advanced、48 incident-db-pool
- 16 error-wrapping 錯 → 複習 07 error-handling；往後接 17 middleware（統一錯誤回應）
- 19 testing 錯 → 複習 06 interfaces；往後接 22 benchmark
- 24 generics 錯 → 複習 06 interfaces
- 25 goroutines 錯 → 複習 03 functions（閉包）；往後接 43 gmp-scheduler、46 go-gotchas、47 incident-goroutine-leak、50 incident-deadlock
- 26 redis 錯 → 往後接 28 database-advanced、42 distributed-consistency
- 28 database-advanced 錯 → 複習 14 gorm-database；往後接 48 incident-db-pool
- 32/33 message-queue/cqrs 錯 → 複習 25 goroutines（channel）；往後接 42 distributed-consistency
- 35/36/37 可觀測性錯 → 複習 21 structured-logging；往後接 47–49 事故演練
- 39 circuit-breaker 錯 → 複習 40 failure-modeling；往後接 41 high-availability、51 incident-cascading-failure
- 43 gmp-scheduler 錯 → 複習 25 goroutines；往後接 47 incident-goroutine-leak
- 44/45 garbage-collector/escape-analysis 錯 → 複習 05 pointers、22 benchmark；往後接 49 incident-memory-growth
- 47 incident-goroutine-leak 錯 → 複習 25 goroutines、36 pprof
- 48 incident-db-pool 錯 → 複習 14 gorm-database、28 database-advanced
- 50 incident-deadlock 錯 → 複習 25 goroutines、46 go-gotchas
- 51 incident-cascading-failure 錯 → 複習 39 circuit-breaker、40 failure-modeling、41 high-availability
- 52 code-review 錯 → 複習 46 go-gotchas、28 database-advanced
