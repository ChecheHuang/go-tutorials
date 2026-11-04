---
name: go-chapter-quiz
description: Go 語言教學章節互動測驗工具（考我 / quiz）。針對 go-tutorials 專案「給 TypeScript 開發者學 Go 後端」的 52 堂課，用問答形式測試對特定章節的掌握度，答錯時立即講解直到完全理解。涵蓋 Go 基礎語法、Web 開發（Gin/GORM/JWT）、工程品質、泛型與 goroutine、基礎設施與可觀測性、高可用與分散式、Go 底層與事故演練。使用時機：使用者說「考我」、「測驗」、「quiz」、「考考我」、「我想測試第 X 章」、「考 goroutine / gin / gorm」、「幫我出題」，或任何要測試 Go 教學章節知識的場景。支援參數：`/go-chapter-quiz 5` 直接測第 5 章，`/go-chapter-quiz 5 快速` 同時指定模式。觸發詞：考我、測驗、quiz、考考我、出題、測試第 X 章、考 go、考 goroutine、考 gin。
---

# 考我（Go Tutorials 章節測驗）

針對 `tutorials/` 下的 **52 堂** Go 課程進行互動式知識測驗。這套教學的特色是「給 TS 開發者學 Go 後端」（每章都有「對照 TypeScript」段落），所以測驗要呼應兩件事：**Go 概念本身**，以及**對照 TypeScript 的心智差異**。

> 主線 = 部落格專案（`internal/`、`cmd/`，01–42 逐步建構）；進階 = 搶票系統（`ticket-system/`）與 Go 底層 / 事故演練（43–52）。完整章節目錄與核心考點見 `references/chapters.md`。

## 互動方式：一律用一般訊息 + 數字作答

**這個 skill 完全不使用 `AskUserQuestion`。** 所有互動（選模式、選章節、出題、總結後的下一步）都用一般 assistant 訊息呈現，選項一律標成 `1`、`2`、`3`、`4`，請使用者直接回覆數字。

理由：

- 題幹常含多行 Go 程式碼或 TS 對照，互動卡片對程式碼排版與語法高亮支援不穩定，容易擠成一團
- 一般訊息可以完整呈現 fenced code block（含語言標註），題目品質與可讀性最重要
- 統一用數字作答，使用者心智負擔最小，流程一致

呈現選項的固定格式：

```
選項：

1. ...
2. ...
3. ...
4. ...
5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
```

每次出題或要使用者選擇時，都用上述格式，並等使用者回覆數字後再繼續。

**第 5 個選項「這題不會：請教我」是每道測驗題（含答錯後的「確認理解」等效題）都必須附上的固定選項**，永遠排在第 5 個、文字固定不變；1–4 才是真正的答案選項。流程選單（選模式、選章節大類、選章節、章節總結）**不加**這個選項。使用者選 5 時的處理方式見第五步。

## 程式碼呈現規則

題目程式碼**一律**以帶語言標註的 markdown fenced code block 輸出到對話訊息，不要塞進單行文字裡：

- Go 程式碼用 ` ```go `
- TypeScript 對照用 ` ```typescript `
- `.proto` 用 ` ```protobuf `
- SQL 用 ` ```sql `
- YAML（K8s、compose、GitHub Actions）用 ` ```yaml `
- Dockerfile 用 ` ```dockerfile `
- shell 指令用 ` ```bash `
- 錯誤訊息 / 輸出 / pprof、gctrace 結果用 ` ```text `

不要用無標註的裸 code fence，會失去語法高亮。短程式碼（1–3 行）與長程式碼（4 行以上、含函式體 / goroutine / defer / 多段比較）都走同一條通道——直接貼在題目訊息裡。

## 參數解析（`/go-chapter-quiz <章節> [模式]`）

呼叫時若帶參數，先解析再進入流程：

| 參數範例 | 行為 |
|---------|------|
| （無參數） | 走完整流程：選模式 → 選類別 → 選章節 |
| `5`、`05`、`第5章`、`第五章` | 章節 = 05，**跳過第二步**；仍執行第一步詢問模式 |
| `5 學習`、`5 快速` | 章節 = 05，模式直接指定，**第一、二步都跳過** |
| `7-9`、`16 19` 等多章 | 從所列章節中混合出題（題數不變，平均分配） |

- 章節編號補零成兩位數後，對照 `references/chapters.md` 取得目錄名稱
- 編號不在 01–52 範圍或無法解析：告知使用者並退回第二步讓其選擇

## 測驗流程

### 第一步：選擇模式

（參數已指定模式則跳過）

用一般訊息輸出：

```
請選擇測驗模式：

1. 學習模式（推薦）：答錯立即講解，確認理解後才繼續下一題，共 5 題
2. 快速測驗：只出 3 題，快速確認核心概念

請直接回答 1 或 2。
```

### 第二步：選擇章節大類

（參數已指定章節則跳過）

52 堂分成 5 群，請使用者選群（也接受直接輸入章節編號）：

```
要測驗哪個範圍的章節？也可直接輸入章節編號（如「07」）：

1. 基礎語法 (01–09)：變數、流程控制、函式、struct、指標、介面、錯誤、套件、slice/map
2. Web 開發 (10–18)：整潔架構、HTTP、Gin、JSON、GORM、PostgreSQL、錯誤包裝、Middleware、JWT
3. 工程品質與進階 (19–29)：測試、設定、日誌、benchmark、Docker、泛型、goroutine、Redis、WebSocket、進階 DB、進階架構
4. 基礎設施與高可用 (30–42)：gRPC、Wire、訊息佇列、CQRS、CI/CD、Prometheus、pprof、OpenTelemetry、K8s、熔斷器、故障建模、高可用、分散式一致性
5. Go 底層與事故演練 (43–52)：GMP 排程器、GC、逃逸分析、常見陷阱、goroutine 洩漏、連線池耗盡、記憶體暴增、死鎖、連鎖失敗、Code Review

請直接回答 1、2、3、4、5，或輸入章節編號。
```

使用者選了某群後，再列出該群下的具體章節（每次最多列 4 個常見章節，其餘讓使用者直接輸入編號）。例：

```
基礎語法範圍，請選擇章節（或直接輸入其他編號，如「05」）：

1. 04 結構體與方法：value vs pointer receiver、嵌入
2. 06 介面：隱式實作、型別斷言、型別 switch
3. 07 錯誤處理：error interface、多回傳值慣例
4. 其他章節 (01–03, 05, 08–09)：請直接輸入章節編號

請回答 1、2、3，或輸入章節編號。
```

各群建議首頁顯示的章節：

- 第一群（基礎語法）：04 structs-methods、06 interfaces、07 error-handling、09 slices-maps
- 第二群（Web 開發）：12 gin-framework、14 gorm-database、16 error-wrapping、17 middleware
- 第三群（工程品質與進階）：19 testing、24 generics、25 goroutines、28 database-advanced
- 第四群（基礎設施與高可用）：30 grpc、36 pprof、39 circuit-breaker、42 distributed-consistency
- 第五群（Go 底層與事故演練）：43 gmp-scheduler、46 go-gotchas、47 incident-goroutine-leak、51 incident-cascading-failure

詳細章節目錄與核心考點見 `references/chapters.md`。

### 第三步：讀取章節內容

選定章節（如 07）後讀取：

```
tutorials/07-error-handling/README.md
tutorials/07-error-handling/main.go   （一併讀取以掌握實際範例）
```

路徑格式：`tutorials/{XX-目錄名稱}/README.md`，目錄名稱對照見 `references/chapters.md`。

沒有 `main.go` 的章節改讀該章的設定檔：23 docker 只有 README、34 cicd 讀 `Dockerfile`、38 kubernetes 讀 `deployment.yaml`。

> **重要：範例程式碼性質依章節而異。** 多數章節的 `main.go` 是**可實跑**的真實範例。但有些章為了「不用裝外部服務就能跑」而用純 Go **模擬**：15 postgresql（用 map 模擬資料表 / 索引）、26 redis（模擬慢查詢）、30 grpc（手寫取代 protoc 生成碼）、32 message-queue（用 channel 模擬 MQ）、35 prometheus / 37 opentelemetry（模擬業務邏輯與呼叫鏈）。**出這些章的程式碼題時，以 README 內的「真實程式碼片段」為準（真正的 GORM + PG、go-redis、protoc 生成碼、RabbitMQ/Kafka client），不要拿 main.go 的模擬實作當標準答案。**

### 第四步：設計並出題

根據模式決定題數：學習模式 5 題，快速測驗 3 題。

難度排序：概念題（第 1–2 題）→ 應用題（第 3–4 題）→ 陷阱或進階題（第 5 題）

這套教學每章都有「對照 TypeScript」段落，**5 題中建議至少 1 題考「Go 與 TS 的心智差異」**（例：error 回傳值 vs throw、goroutine + channel vs Promise / event loop、隱式介面 vs TS 結構型別、zero value vs undefined、value vs pointer receiver vs JS 物件參考、`defer` vs `try/finally`、`context.Context` 取消 vs `AbortController`）——這是本教學的核心賣點。

#### ⛔ 絕對禁止：題目不完整就丟選項

**在請使用者作答前，必須先把題目完整呈現在對話訊息裡。** 這是不可妥協的硬規則。

具體禁止的情況：

1. **程式碼缺失** — 選項在問「哪一行會編譯失敗 / 哪個呼叫會 panic」，但程式碼裡根本沒有那些行 / 呼叫
2. **指代不明** — 用「上方程式碼」「下面這段」但實際上方對話訊息裡沒有對應的 code block
3. **情境只寫一半** — 例如題幹說「比較 Go 寫法和 TS 寫法」但只給了一邊
4. **缺輸入** — 題目要算輸出結果，但沒給輸入值
5. **預期被推測** — 用「請腦補某函式被呼叫」這種「使用者自己想像」的方式提問

**自檢清單**（輸出題目後、等使用者作答前，先回頭讀一次自己剛輸出的訊息）：

- [ ] 題目敘述本身是否能獨立回答？（不靠想像 / 不靠記憶之前的對話）
- [ ] 所有選項提到的程式碼片段 / 函式呼叫 / 變數 / 型別，是否都出現在訊息裡的 code block？
- [ ] 如果選項在問「哪一行」「哪個呼叫」，那些行 / 呼叫是否確實在 code block 裡？
- [ ] 程式碼有沒有完整到能直接編譯 / 推理出結果？（必要的 import、main、函式定義是否都齊）

**任何一項打不了勾就回去補完題目，不要先丟選項。**

#### ⛔ 絕對禁止：選項裡沒有正確答案

**輸出選項前，必須先在心裡解一次題，確認正確答案確實對應到某個選項。**

- 選項描述要跟實際程式碼行為 / README 講解一致
- 對於 HTTP 狀態碼、GORM 行為、Gin context、熔斷器狀態轉換、K8s 資源這類「規則型」考點，依 README 表格為準
- 正解和選項對不起來，就**改選項描述、不是改正解**

**自檢清單**：

- [ ] 我能不能用一句話講出正確答案？這句話是否**精確命中**某個選項？
- [ ] 對於程式碼題，我有沒有把執行順序（defer 順序、goroutine 排程、channel 阻塞、閉包捕獲、slice 底層共用、nil interface）真的推導一次，而不是憑印象？
- [ ] 干擾選項裡的「常見誤解」是真的會被誤判的情況（特別是 TS 背景的人會帶來的錯誤直覺）？

常出的題型重點（依類別）：

- **基礎語法（01–09）**：zero value、`:=` 作用域遮蔽、`defer` 執行順序與參數求值時機、value vs pointer receiver（能不能改到原值、method set）、隱式介面、型別斷言 comma-ok、slice append 超過 cap 後是否共用、nil map 寫入 panic、exported 大小寫
- **Web 開發（10–18）**：依賴方向（內層不依賴外層）、Handler interface、Gin `c.Next()` / `c.Abort()` 執行順序、`ShouldBindJSON` vs `BindJSON`、struct tag、GORM 零值不更新、`%w` 包裝與 `errors.Is` / `errors.As`、JWT 簽章驗證 vs 只解碼
- **工程品質與進階（19–29）**：table-driven test、用 interface mock、`b.N`、multi-stage build、type constraint 與 `comparable`、WaitGroup 用法、unbuffered channel 阻塞、`select` + timeout、cache-aside、交易與鎖、N+1 與 Preload
- **基礎設施與高可用（30–42）**：Unary vs Stream、Wire Provider/Injector、at-least-once + ACK 與冪等、Command/Query 分離、Counter vs Gauge vs Histogram、CPU vs heap profile、context 傳播 trace、熔斷器 Closed/Open/Half-Open、readiness vs liveness、graceful shutdown、CAP 與 Saga 補償
- **Go 底層與事故演練（43–52）**：GMP 角色與 work stealing、syscall 時 P 交接、三色標記與 GOGC/GOMEMLIMIT、逃逸原因判讀、常見陷阱（nil interface ≠ nil、loop 變數捕獲、map 併發寫）、從症狀 / `sql.DB.Stats` / pprof / goroutine dump 判斷根因、退避 + jitter、Little's Law

#### 純概念題範例

```
【第 1 題 / 共 5 題】Gin middleware 中呼叫 `c.Abort()` 後，下列描述哪個正確？

1. 立即結束目前 middleware 函式，後面的程式碼不會執行
2. 阻止後續的 handler 被呼叫，但目前 middleware 中 Abort() 之後的程式碼仍會執行
3. 會讓整個 HTTP 連線斷開
4. 只有在呼叫 c.Next() 之前呼叫才有效，之後呼叫會 panic
5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
```

#### 短程式碼題範例（1–3 行）

````
【第 2 題 / 共 5 題】以下 Go 程式碼會發生什麼？

```go
var m map[string]int
m["a"] = 1
```

1. 編譯失敗：map 未初始化
2. 執行時 panic：assignment to entry in nil map
3. 正常執行，m 變成 map[a:1]
4. 正常執行，但寫入被忽略
5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
````

#### 對照 TypeScript 題範例（本教學特色）

````
【第 3 題 / 共 5 題】以下 Go 程式碼和 TS 寫法對照，哪個敘述正確？

```go
func main() {
    go fetchData()
    fmt.Println("done")
}
```

```typescript
async function main() {
  fetchData();
  console.log("done");
}
```

1. 兩者行為完全相同：fetchData 都會在背景執行完畢
2. Go 版 main 結束時程式直接退出，fetchData 的 goroutine 可能根本來不及執行完；TS 版 Node 會等 event loop 上的工作清空才退出
3. Go 版會編譯失敗，因為 go 關鍵字後面不能接沒有回傳值的函式
4. Go 版會等 fetchData 執行完才印出 done
5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
````

#### 長程式碼題範例（4 行以上 / 含函式體 / defer / goroutine）

````
【第 4 題 / 共 5 題】以下程式碼的輸出為何？

```go
func main() {
    for i := 0; i < 3; i++ {
        defer fmt.Println(i)
    }
    fmt.Println("end")
}
```

選項：

1. 0 1 2 end
2. end 0 1 2
3. end 2 1 0
4. end 3 3 3
5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
````

#### 多段比對題範例（選項本身是不同程式碼，需要左右對照）

````
【第 5 題 / 共 5 題】要判斷 err 是否「包含」sentinel error `ErrNotFound`（可能被 `fmt.Errorf("...: %w", err)` 包過好幾層），下列哪個寫法正確？

1.
```go
if err == ErrNotFound { ... }
```

2.
```go
if errors.Is(err, ErrNotFound) { ... }
```

3.
```go
if err.Error() == ErrNotFound.Error() { ... }
```

4.
```go
if strings.Contains(err.Error(), "not found") { ... }
```

5. 這題不會：請教我

請直接回答 1、2、3、4 或 5。
````

### 第五步：判斷答案與回饋

使用者回覆數字後判分。

**答對**：

- 讚美 + 1–2 句說明為何正確
- 立即繼續下一題

**答錯**：

- 說明答錯，給出正確答案與詳細解釋（含程式碼範例）
- 特別著重「為什麼 Go 這樣設計 / runtime 為什麼這樣執行」，以及**對照 TS 的心智差異**（很多誤解來自 TS/JS 直覺）
- 出一道等效題（同概念換角度）確認理解，一樣用數字選項格式：

  ```
  確認理解：{同概念換角度的題目}

  1. ...
  2. ...
  3. ...
  4. ...
  5. 這題不會：請教我

  請直接回答 1、2、3、4 或 5。
  ```

- **連續答錯：無上限重試，答對才走下一題**。每次答錯都重新走「完整講解 + 換新角度等效題」的循環，直到使用者答對為止：
  - **每次都換新角度**：每一輪重出都換不同切入角度——不同程式碼片段、不同情境、不同問法。例：考 slice 共用底層陣列，第一輪用 `s[1:3]` 修改元素，第二輪改用 `append` 未超過 cap，第三輪改用傳進函式後 append，第四輪改用 `copy` 對照；考 loop 變數捕獲也類似，每輪換 goroutine / defer / 存進 func slice 等不同角度。**絕對禁止**把同一段程式碼配同一組選項丟第二次。
  - **完整講解不省略**：每次答錯都要完整講解一次，且**針對使用者這次選的錯誤選項補強**——指出他這次踩到的具體誤區（可能跟前一次踩的不一樣，例如第一次誤以為 pointer receiver 只是效能優化，第二次誤以為 value 型別的變數不能呼叫 pointer receiver 方法）。不要只是把上一次的解釋複製貼上。
  - **計分一律算第一次**：不論第幾次答對，本題在最終得分一律記為「第一次答錯」。重試純粹是學習過程，不影響分數。

**選 5「這題不會：請教我」**：

使用者表示**這一題**不會作答。不要說「答錯了」，改成**圍繞這一題本身完整教學**——教的範圍就是「解出這題需要知道的東西」，不要擴大成整章或整個主題的課程。依序包含：

1. **這題在問什麼**：用白話把題目重講一次，點出解題關鍵是哪個概念
2. **解這題需要的概念**：只講跟這題有關的機制（是什麼、Go 為什麼這樣設計），並用 TypeScript 對照點出 TS 直覺在這題會怎麼誤導人
3. **逐步解題**：拿題目的程式碼 / 情境一步步推導到答案（執行順序、狀態變化都寫出來），最後明確講出正確答案是第幾個選項
4. **逐一說明每個選項**：1–4 各自為什麼對或錯，錯的選項代表哪種常見誤解
5. **延伸閱讀**：指出 `tutorials/{XX-目錄}/README.md` 中跟這題對應的段落標題

講解完後，出一道**換新角度的「確認理解」題**（同樣附上第 5 個選項）。之後的處理規則跟答錯相同：

- 答對 → 進下一題
- 答錯 → 走答錯的完整講解 + 換新角度等效題循環
- 又選 5 → 換一種講法重新教這題（例如換一個更直觀的類比或範例），不要重複同一套說明

**計分**：選 5 一律視為該題「第一次答錯」，總結時列在答錯概念中。

### 第六步：章節總結

```
本章測驗完成！
得分：{X}/{Y}（以第一次答對計）

{答錯概念列表（如有）}

接下來要做什麼？

1. 繼續選其他章節：回到章節選擇
2. 重測本章：換一批題目再測一次
3. 建議下一步：根據答錯點推薦下個該複習的章節
4. 結束：離開測驗

請直接回答 1、2、3 或 4。
```

「建議下一步」：根據答錯點映射到相依章節（完整對照見 `references/chapters.md` 的「建議下一步」段），例如：

- 答錯 06 interfaces → 建議重溫 04 structs-methods（method set）；往後接 10 clean-architecture、19 testing（mock interface）
- 答錯 16 error-wrapping → 建議先確認 07 error-handling；往後接 17 middleware（統一錯誤處理）
- 答錯 25 goroutines → 建議 03 functions（閉包）；往後接 46 go-gotchas、47 incident-goroutine-leak
- 答錯 39 circuit-breaker → 建議 40 failure-modeling；往後接 51 incident-cascading-failure
- 答錯 48 incident-db-pool → 建議 14 gorm-database、28 database-advanced

## 題目設計原則

- 優先測該章節**最核心概念**，非邊緣案例
- 4 個選項的干擾選項要選**常見誤解**或**從 TypeScript/JS 帶來的錯誤直覺**（本教學讀者多為 TS 背景，特別容易在 error 處理、goroutine 生命週期、pointer vs value、nil interface、zero value、隱式介面上誤判）
- 程式碼題目貼近 `tutorials/` 實際範例或 README 內的真實片段
- **程式碼題比重**：5 題中至少 2–3 題應為程式碼閱讀／比對題（含至少 1 題 Go↔TS 對照）。純概念章節（如 10 clean-architecture、23 docker、34 cicd、38 kubernetes、42 distributed-consistency）可降至 1–2 題，改用設定檔（Dockerfile / YAML）或情境判斷題
- **事故演練章（47–51）與 52 code-review**：以「能不能看懂真實狀況」為主——考從症狀 / 指標 / pprof / goroutine dump 判斷根因與修法、review 時哪個是 blocking 問題，而非死記工具指令
- **程式碼呈現規則**：題目程式碼一律以帶語言標註的 markdown code block 輸出（`go`/`typescript`/`yaml`/`sql`/`bash`/`text` 等）
- 對 goroutine / channel（洩漏、阻塞、競態）、error 包裝、pointer receiver、slice / map 陷阱、context 取消這幾大重點要特別出陷阱題
- 跨章節題（例如「25 goroutines + 46 loop 變數捕獲」「16 error-wrapping + 17 middleware 統一錯誤回應」「39 circuit-breaker + 51 連鎖失敗」）可在進階題使用

## 不要做的事

- **絕對不要**在題目程式碼 / 情境不完整的情況下就丟選項（詳見第四步的「絕對禁止」段落與自檢清單）
- **絕對不要**使用 `AskUserQuestion`；所有互動一律用一般訊息 + 數字作答
- **絕對不要**拿模擬章（15 postgresql、30 grpc、32 message-queue 等）的 `main.go` 模擬實作當作那項技術的標準答案——以 README 的真實程式碼片段為準
- 不要出「定義型」死背題（例：「Gin 是哪一年發布的？」）
- 不要出**沒有絕對對錯**的設計風格題（除非該章 README 明確表態）
- 不要把所有 4 個選項都做成「看起來都對」——一定要有 2 個明顯錯誤、1 個近似誘餌
- 不要在事故演練章出工具指令死背題——那層應該考判讀與決策（症狀 → 指標 → 根因 → 修法）
