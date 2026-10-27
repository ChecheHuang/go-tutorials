# Go 後端教學系列：52 課

從零開始學 Go，一路走到能獨立負責一個 Go 後端服務：語法 → Web 開發 → 工程品質 → 並發 → 架構 → DevOps → 韌性 → Go 底層與事故演練。

搭配兩個實戰專案：
- **部落格 API**（repo 根目錄）：Gin + GORM + JWT，Clean Architecture 四層結構。導讀見 [GUIDE-BLOG.md](../GUIDE-BLOG.md)、故事版見 [STORY-BLOG.md](../STORY-BLOG.md)。
- **搶票系統**（[`ticket-system/`](../ticket-system/)）：高併發搶票，WAL、Saga、冪等、MQ、熔斷、WebSocket。故事版見 [ticket-system/STORY.md](../ticket-system/STORY.md)、TS 對照見 [ticket-system/TS-COMPARE.md](../ticket-system/TS-COMPARE.md)。

完整的階段說明、依賴關係圖與里程碑見 [ROADMAP.md](../ROADMAP.md)。

---

## 每一課有什麼

| 檔案 | 內容 | 給誰看 |
|------|------|-------|
| `README.md` | 主教材：觀念、圖解、程式片段、常見問題、練習、**對照 TypeScript** | 工程師 |
| `STORY.md` | 故事版：用生活故事建立直覺，最後用對照表接回 Go 概念 | 小學生都看得懂 |
| `main.go` | 可執行的範例，關鍵處有 `// TS:` 註解對照 TypeScript / Node | 工程師 |
| `*_test.go` | 部分章節附測試（19、22、47–52） | 工程師 |

建議順序：先看 `STORY.md` 抓直覺 → 讀 `README.md` → 跑 `main.go`，刻意改壞它看編譯器或執行結果怎麼變。

---

## 怎麼跑

在 repo 根目錄：

```bash
./run            # 互動選章節
./run 7          # 跑第 7 課
./run list       # 列出所有章節
./run readme 7   # 看第 7 課的 README
```

或直接用 Go：`go run ./tutorials/07-error-handling`。

事故演練（47–51）有額外參數：

```bash
./run 47           # 跑「有問題的版本」，觀察症狀
./run 47 -fixed    # 跑修好的版本，對照指標
./run 47 -pprof    # 開 localhost:6060 的 pprof，自己追查
./run 52 -pr 3     # Code Review：重現第 3 個 PR 的問題
```

---

## 學習路線圖

```
第一階段：Go 語法基礎（01–09）
   變數 → 流程 → 函式 → struct → 指標 → 介面 → 錯誤 → 套件 → slice/map
                     │
                     ▼
第二階段：Web 開發（10–18）           ★ 第 10 課 Clean Architecture 是理解專案的關鍵
   架構 → HTTP → Gin → JSON → GORM → PostgreSQL → Error Wrapping → Middleware → JWT
                     │                 完成後：看得懂部落格 API 的每一層
                     ▼
第三階段：工程品質（19–24）
   測試 → Config → 結構化日誌 → Benchmark → Docker → 泛型
                     │
                     ▼
第四階段：並發與即時（25–28）
   Goroutine → Redis → WebSocket → 資料庫進階
                     │
                     ▼
第五階段：進階架構（29–33）
   Clean Arch 進階 → gRPC → Wire → Message Queue → CQRS
                     │
                     ▼
第六階段：DevOps 與可觀測性（34–38）
   CI/CD → Prometheus → pprof → OpenTelemetry → Kubernetes
                     │
                     ▼
第七階段：韌性與容錯（39–42）
   熔斷器 → 容錯（WAL / Saga / 冪等 / Outbox）→ 高可用 → 分散式一致性
                     │                 完成後：看得懂搶票系統的每一個機制
                     ▼
第八階段：Go 底層與事故演練（43–52）
   GMP → GC → 逃逸分析 → 常見陷阱 → 五場事故演練 → Code Review
                                       完成後：能追查線上事故、看懂 runtime 行為
```

---

## 課程總覽

### 第一階段：Go 語法基礎

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [01](./01-variables-types/) | 變數與型別 | `var`、`:=`、基本型別、零值、型別轉換、`fmt` | `./run 1` |
| [02](./02-control-flow/) | 控制流程 | `if`、`for`、`switch`、`range`、`break` / `continue` | `./run 2` |
| [03](./03-functions/) | 函式 | 多重回傳、具名回傳、可變參數、閉包、`defer` | `./run 3` |
| [04](./04-structs-methods/) | 結構體與方法 | struct、值 / 指標接收者、嵌入、struct tag | `./run 4` |
| [05](./05-pointers/) | 指標 | `&`、`*`、傳值 vs 傳指標、`nil`、slice header | `./run 5` |
| [06](./06-interfaces/) | 介面 | 隱式實作、多型、`any`、型別斷言、型別 switch、依賴注入 | `./run 6` |
| [07](./07-error-handling/) | 錯誤處理 | `error` 是值、哨兵錯誤、自訂錯誤、`errors.Is/As`、`panic/recover` | `./run 7` |
| [08](./08-packages-modules/) | 套件與模組 | `go mod`、大小寫可見性、`internal/`、`init` | `./run 8` |
| [09](./09-slices-maps/) | 切片與映射 | 陣列 vs 切片、`len` / `cap`、`append` 擴容、map | `./run 9` |

### 第二階段：Web 開發

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [10](./10-clean-architecture/) | **★ Clean Architecture** | 四層結構、依賴反轉、依賴注入、可測試性 | `./run 10` |
| [11](./11-http-basics/) | HTTP 基礎 | `net/http`、Handler、ServeMux、狀態碼 | `./run 11` |
| [12](./12-gin-framework/) | Gin 框架 | 路由、路由群組、參數綁定、`gin.Context` | `./run 12` |
| [13](./13-json-binding/) | JSON 與 Struct Tags | `json` / `binding` / `gorm` 標籤、`omitempty` | `./run 13` |
| [14](./14-gorm-database/) | GORM 資料庫 | CRUD、Preload、交易、軟刪除 | `./run 14` |
| [15](./15-postgresql/) | PostgreSQL | 正規化、索引、最左前綴、`EXPLAIN`、連線池 | `./run 15` |
| [16](./16-error-wrapping/) | Error Wrapping | `%w` vs `%v`、`errors.Is/As`、`Unwrap`、錯誤流向 | `./run 16` |
| [17](./17-middleware/) | 中介層 | Logger、Auth、CORS、Recovery、`c.Next()` / `Abort` | `./run 17` |
| [18](./18-jwt-auth/) | JWT 認證 | bcrypt、JWT 簽發 / 驗證、受保護路由 | `./run 18` |

### 第三階段：工程品質

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [19](./19-testing/) | 單元測試 | 表格驅動測試、testify、Mock、`httptest` | `./run 19`、`go test ./tutorials/19-testing` |
| [20](./20-config/) | Config 管理 | Viper、環境變數、優先順序、Fail Fast | `./run 20` |
| [21](./21-structured-logging/) | 結構化日誌 | zap、日誌等級、`With`、`request_id` | `./run 21` |
| [22](./22-benchmark/) | Benchmark | `go test -bench`、allocs/op、壓力測試 | `./run 22` |
| [23](./23-docker/) | Docker | 多階段建置、`CGO_ENABLED=0`、docker-compose | 閱讀 README |
| [24](./24-generics/) | 泛型 | 型別參數、約束、`~int`、泛型資料結構 | `./run 24` |

### 第四階段：並發與即時

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [25](./25-goroutines/) | Goroutine 並發 | goroutine、channel、`select`、`WaitGroup`、Mutex、context、Worker Pool | `./run 25` |
| [26](./26-redis/) | Redis 快取 | Cache-Aside、TTL、Session、Rate Limiting、Sorted Set | `./run 26`（需要 Redis） |
| [27](./27-websocket/) | WebSocket | Upgrade、Hub 模式、readPump / writePump、Ping / Pong | `./run 27` |
| [28](./28-database-advanced/) | 資料庫進階 | 索引、N+1 與 Preload、Raw SQL、Migration、SavePoint | `./run 28` |

### 第五階段：進階架構

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [29](./29-clean-arch-advanced/) | Clean Arch 進階 | 依賴注入、Domain 錯誤轉 HTTP 狀態碼、Model vs Entity | `./run 29` |
| [30](./30-grpc/) | gRPC | Protobuf、四種 RPC、Interceptor、Metadata | `./run 30` |
| [31](./31-wire/) | Wire | Provider、Injector、編譯期依賴注入 | `./run 31` |
| [32](./32-message-queue/) | Message Queue | 競爭消費、Pub/Sub、投遞語意、冪等、DLQ | `./run 32` |
| [33](./33-cqrs/) | CQRS + Event Sourcing | Command / Query 分離、事件重播、投影、Snapshot | `./run 33` |

### 第六階段：DevOps 與可觀測性

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [34](./34-cicd/) | CI/CD | GitHub Actions、vet / lint / test / race、部署策略 | 閱讀 README |
| [35](./35-prometheus/) | Prometheus | Counter / Gauge / Histogram、四個黃金信號、告警 | `./run 35` |
| [36](./36-pprof/) | pprof | CPU / heap / goroutine profile、火焰圖 | `./run 36` |
| [37](./37-opentelemetry/) | OpenTelemetry | Trace、Span、Propagation、Sampling | `./run 37` |
| [38](./38-kubernetes/) | Kubernetes | Deployment、Service、Probe、Rolling Update、資源限制 | 閱讀 README |

### 第七階段：韌性與容錯

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [39](./39-circuit-breaker/) | 熔斷器 | Closed / Open / Half-Open、退避重試、Fallback、Bulkhead | `./run 39` |
| [40](./40-failure-modeling/) | 分散式容錯 | WAL、Saga、Idempotency、Outbox | `./run 40` |
| [41](./41-high-availability/) | 高可用架構 | Sentinel、Failover、腦裂、六層流量防線 | `./run 41` |
| [42](./42-distributed-consistency/) | 分散式一致性 | CAP、Inventory Token、分散式鎖、Fencing Token | `./run 42` |

### 第八階段：Go 底層與事故演練

| # | 課程 | 重點 | 執行 |
|---|------|------|------|
| [43](./43-gmp-scheduler/) | GMP 排程器 | G / M / P、work stealing、搶佔、`GODEBUG=schedtrace` | `./run 43` |
| [44](./44-garbage-collector/) | 垃圾回收 | 三色標記、write barrier、`GOGC`、`GOMEMLIMIT`、`gctrace` | `./run 44` |
| [45](./45-escape-analysis/) | 逃逸分析 | stack vs heap、`-gcflags=-m`、預先配置、`sync.Pool` | `./run 45` |
| [46](./46-go-gotchas/) | 常見陷阱 | nil interface、loop 變數、slice 共用底層陣列、`resp.Body` | `./run 46` |
| [47](./47-incident-goroutine-leak/) | 事故：Goroutine 洩漏 | 症狀判讀、pprof goroutine、ctx 與緩衝 channel | `./run 47`、`-fixed`、`-pprof` |
| [48](./48-incident-db-pool/) | 事故：DB 連線池耗盡 | `sql.DB.Stats`、rows / tx 未歸還、N+1、慢查詢 | `./run 48`、`-fixed`、`-pprof` |
| [49](./49-incident-memory-growth/) | 事故：記憶體一直漲 | heap profile、無上限快取、子切片持有大陣列 | `./run 49`、`-fixed`、`-pprof` |
| [50](./50-incident-deadlock/) | 事故：死鎖 | 加鎖順序、goroutine dump、逾時保護 | `./run 50`、`-fixed`、`-pprof` |
| [51](./51-incident-cascading-failure/) | 事故：連鎖失敗 | 重試風暴、Bulkhead、Load Shedding、Little's Law | `./run 51`、`-fixed`、`-pprof` |
| [52](./52-code-review/) | Code Review 實戰 | 9 個藏著問題的 PR、review 優先順序、comment 寫法 | `./run 52 -pr N` |

---

## 課程與實戰專案的對應

| 階段 | 部落格 API（repo 根目錄） | 搶票系統（`ticket-system/`） |
|------|-------------------------|------------------------------|
| 一、語法基礎 | 所有檔案的型別、struct、介面、錯誤處理 | 同左 |
| 二、Web 開發 | `internal/` 四層結構、`handler/router.go`、`middleware/`、`repository/` | `internal/handler/`、`internal/repository/`（CQRS 讀寫分離） |
| 三、工程品質 | `*_test.go`、`pkg/config`、`pkg/logger`、`Dockerfile` | `pkg/config`、`internal/usecase/ticket_usecase_test.go` |
| 四、並發與即時 | `pkg/cache`（Redis 快取） | `pkg/stockstore`（Redis Lua 原子扣庫存）、`internal/ws/`、`internal/worker/` |
| 五、進階架構 | 依賴注入（`cmd/server/main.go`） | `internal/grpc/`、`internal/di/`（Wire）、`internal/mq/`、讀寫 Repository |
| 六、DevOps | `.github/workflows/ci.yml`、`deploy/k8s/`、metrics middleware | `pkg/telemetry`（OpenTelemetry） |
| 七、韌性 | — | `pkg/circuitbreaker`、`internal/wal/`、`internal/saga/`、`internal/idempotency/` |
| 八、底層與事故 | 連線池設定、request context 一路傳到 `db.WithContext` | WAL 壓縮、WebSocket 心跳、付款逾時、佇列滿時回 503 |

---

## 學習建議

1. **按順序學**：每一課都建立在前面的基礎上；第八階段需要先完成第四階段（goroutine）和第六階段（pprof）。
2. **一定要跑**：每一課都有可執行的程式，自己跑過、改過才算學過。
3. **刻意弄壞它**：拿掉 `&`、拿掉 `defer`、把 channel 改成無緩衝……看編譯器或執行結果怎麼變。
4. **第 10 課多讀幾遍**：架構設計是理解兩個實戰專案的關鍵。
5. **事故演練先自己追**：47–51 的解答都收在折疊區塊裡，先用 `-pprof` 和指標自己找原因，再打開對答案。
6. **測驗自己**：在 Claude Code 裡說「考考我第 N 課」，`go-chapter-quiz` skill 會出題並在答錯時講解。
