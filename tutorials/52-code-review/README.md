# 第五十二課：Code Review 實戰

> **一句話總結**：好的 review 先找「會出錯的地方」再看排版，每一條 comment 都要說出情境、附上證據、給出修法、標明輕重——本課用 9 個針對這個 repo 程式碼的 PR，讓你練習在合併前攔下問題。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | 開始幫別人 review：知道先看什麼、怎麼寫不傷人的 comment |
| 🔴 資深工程師 | **必備**：能抓到併發、錯誤處理、業務規則缺漏這類「測試沒寫到」的 bug |
| ⚫ Staff / Principal | **核心能力**：建立團隊的 review 標準與 checklist，讓 review 變成知識傳遞的管道 |

## 你會學到什麼？

- review 的優先順序：**正確性 > 併發 > 錯誤處理 > 資源釋放 > 可讀性**
- 怎麼寫好的 review comment：位置、情境、證據、修法、等級
- **blocking / non-blocking / nit** 怎麼分，以及「不是 bug 但有成本」的 PR 怎麼處理
- 一份可以直接拿去用的 **Go review checklist**
- 用最小重現**證明**你的 comment 是對的
- TypeScript 工程師 review Go 時最容易漏看的地方

## 執行方式

```bash
go run ./tutorials/52-code-review           # 列出所有 PR
go run ./tutorials/52-code-review -pr 4     # 重現第 4 個 PR 的 bug：錯誤版 vs 修正版
go run ./tutorials/52-code-review -pr all   # 全部跑一遍
go test ./tutorials/52-code-review          # 測試每個最小重現的修正版
```

建議流程：**先讀 `prs/0N-*.md` 的描述與 diff、自己寫下 review → 再跑 `-pr N` 驗證 → 最後打開 PR 檔案裡的「參考 review」對照**。

---

## 怎麼做 code review

### 1. 先看什麼：由重到輕

| 順序 | 看什麼 | 問自己 |
|------|------|------|
| 0 | **需求 / PR 描述** | 這個 PR 要解決什麼？需求單上每一條都有做到嗎？有沒有「該做卻沒做」的？ |
| 1 | **正確性** | 邊界值（0、空、最大值）、狀態轉換、單位（筆數 vs 張數）、重播 / 重啟之後還對嗎？ |
| 2 | **併發** | 兩個 goroutine 同時跑這段會怎樣？有沒有 check-then-act？鎖的順序？共享的 map / slice？ |
| 3 | **錯誤處理** | `err` 有沒有被忽略？錯誤有沒有被包裝（`%w`）？「取消」和「失敗」有沒有分開？ |
| 4 | **資源釋放** | `defer Close()`？goroutine 怎麼結束？`ctx` 有沒有傳下去？逾時？ |
| 5 | **測試** | 測試會不會在 bug 存在時失敗？有沒有 `t.Skip`？資料有沒有刻意設計？ |
| 6 | **可讀性** | 命名、註解、函式長度。**刪掉的註解**要特別看——它常常在解釋「為什麼不能這樣寫」 |
| 7 | **格式** | 交給 `gofmt`、`go vet`、linter，人不要花時間在這裡 |

**大 PR 的讀法**：先讀 PR 描述和測試（了解意圖）→ 再讀介面 / 型別的變更 → 最後才讀實作。超過 400 行的 PR，直接請作者拆。

### 2. 怎麼寫好的 comment

一條好的 comment 有五個元素：

1. **位置**：哪個檔案、哪一行、哪個函式。
2. **情境**：「在什麼情況下」會出錯（兩個 worker 同時拿到同一則訊息時、重啟時、關機時）。
3. **證據**：重現步驟、測試、實際輸出、SQL、文件連結。**沒有證據的 comment 會變成意見之爭。**
4. **修法**：至少給一個方向，最好附程式碼。
5. **等級**：`[blocking]`、`[non-blocking]`、`[nit]`、`[question]`。

| ❌ 不好的 comment | ✅ 好的 comment |
|------|------|
| 「這裡有 race condition。」 | 「`Check` 和 `MarkWithTTL` 之間隔了一次付款呼叫，兩個 worker 同時拿到重複訊息時都會通過檢查。附上讓 5 個 goroutine 同時起跑的測試：扣款 5 次。建議用 `LoadOrStore` 做 `TryMark`。[blocking]」 |
| 「為什麼要這樣寫？」 | 「`Count` 是算筆數，一筆最多 4 張——這裡是想算張數嗎？如果是，`SUM(quantity)` 會比較準。[question]」 |
| 「這樣不好。」 | 「`Println` 字串結尾的 `\n` 會被 `go vet` 擋（CI 會紅），改成 `Print("...\n\n")` 就好。[blocking，只因為 CI]」 |
| 「我不喜歡這個名字。」 | 「nit：`data` 有點太泛，`pendingOrders` 會不會更清楚？不改也沒關係。」 |

語氣原則：**對事不對人**（說「這段程式碼」而不是「你」）、**先肯定動機**、**用問句表達不確定**、**稱讚做得好的地方**。

### 3. blocking / non-blocking / nit

| 等級 | 標準 | 作者該怎麼做 |
|------|------|------|
| **Blocking** | 合併後會出錯：資料錯誤、併發 bug、安全問題、金流、**CI 紅燈** | 必須處理才能合併（改掉，或說服 reviewer） |
| **Non-blocking** | 可以更好：效能、可讀性、成本（例如映像大小）、可以另開 issue 的改善 | 作者決定，回覆一下理由 |
| **Nit** | 個人偏好：命名、空行、寫法風格 | 作者可以直接忽略 |
| **Question** | reviewer 不確定、需要作者解釋 | 回答；如果答案是「其實是 bug」，就升級成 blocking |

判斷「不是 bug 但有成本」（例如 PR #8）：**它不會壞，所以不擋；說清楚成本、附驗證方式，讓作者決定**。除非團隊有明文規範（例如「正式映像必須是 static binary」），那就引用規範擋下來——不是「我覺得」。

### 4. Go review checklist

```markdown
正確性
- [ ] 邊界值：nil、空 slice / map、0、負數、最大值
- [ ] 單位一致：筆數 vs 數量、秒 vs 毫秒、分 vs 元
- [ ] 狀態機：每個狀態轉換都考慮了嗎？新增狀態時，用白名單還是黑名單篩選？
- [ ] 重播 / 重啟 / 重送之後結果還正確嗎？（冪等）

併發
- [ ] 共享的 map、slice、struct 欄位有保護嗎？（go test -race）
- [ ] 有沒有 check-then-act（先查再寫）？要改成原子操作（LoadOrStore、CAS、SET NX、unique constraint）
- [ ] 多把鎖的加鎖順序固定嗎？鎖內有沒有呼叫外部 I/O 或會加鎖的方法？
- [ ] 每個 goroutine 怎麼結束？誰負責 close channel？

錯誤處理
- [ ] 每個 err 都有處理嗎？（`_ =` 要有理由）
- [ ] 包裝錯誤用 %w，比對用 errors.Is / errors.As
- [ ] ctx 取消、逾時，有沒有和「業務失敗」分開處理？
- [ ] 回傳 error 的 interface 有沒有 typed nil 的陷阱？

資源與生命週期
- [ ] defer Close() / Unlock() / cancel()；迴圈裡的 defer
- [ ] ctx 有沒有一路傳下去？對外呼叫有沒有逾時？
- [ ] http.Response.Body 有讀完並關閉嗎？

資料庫（GORM）
- [ ] First / Find 的目標 struct 有沒有被重複使用（舊的主鍵會變成查詢條件）？
- [ ] Count vs SUM、NULL（COALESCE）、交易邊界
- [ ] 錯誤有沒有被忽略（GORM 的錯誤在 .Error 上，很容易漏看）

測試
- [ ] 測試在 bug 存在時會失敗嗎？
- [ ] 併發測試有讓 goroutine 同時起跑嗎？
- [ ] 有沒有 t.Skip、被註解掉的斷言？

工具（交給 CI）
- [ ] gofmt、go vet、go test -race、golangci-lint 都過了
```

---

## 待 review 的 PR

每個 PR 都是對這個 repo **現有程式碼**的修改，描述寫得很有信心、看起來也很合理，但都藏著會在真實情境出事的問題。對照「改到的地方」那一欄打開對應檔案，就能看到目前正確的寫法。先不要看答案。

| # | PR | 難度 | 改到的地方 |
|---|------|------|------|
| 1 | [CQRS：把事件記錄集中到 applyEvent，少寫一行 append](./prs/01-cqrs-apply-event.md) | ⭐⭐ | `tutorials/33-cqrs/main.go` |
| 2 | [OTel：Resource 加上 semconv Schema URL，符合規範](./prs/02-otel-schema-url.md) | ⭐⭐ | `tutorials/37-opentelemetry/main.go` |
| 3 | [搶票：重啟時從 DB 重算剩餘票數](./prs/03-seed-remaining-stock.md) | ⭐⭐ | `ticket-system/cmd/server/main.go` |
| 4 | [付款 Worker：加上冪等檢查，避免 MQ 重送造成重複扣款](./prs/04-idempotency-check-then-act.md) | ⭐⭐⭐ | `ticket-system/internal/worker/payment_worker.go` |
| 5 | [測試：驗證 WAL 恢復後的訂單狀態](./prs/05-gorm-reuse-struct.md) | ⭐⭐ | `ticket-system/internal/usecase/ticket_usecase_test.go` |
| 6 | [搶票：付款失敗時把訂單標記為 failed](./prs/06-payment-failure-business-rules.md) | ⭐⭐ | `ticket-system/internal/worker/payment_worker.go` |
| 7 | [統一各章節標題的輸出格式](./prs/07-go-vet-println.md) | ⭐ | `tutorials/16-error-wrapping/main.go` 等 |
| 8 | [Dockerfile：開啟 CGO 以支援 SQLite](./prs/08-dockerfile-cgo.md) | ⭐ | `Dockerfile` |
| 9 | [付款 Worker：支援 graceful shutdown](./prs/09-worker-shutdown-ctx.md) | ⭐⭐⭐ | `ticket-system/internal/worker/payment_worker.go` |

每個 PR 檔案的結構：PR 描述（作者很有信心）→ diff → 「你的 review」引導問題 → 摺疊起來的參考 review（問題、重現、修法、comment 範例、嚴重度）。

`main.go` 的重現方式：

| PR | 怎麼重現 |
|------|------|
| 1、4、6、9 | 單檔最小重現（事件重播、5 個 goroutine 同時起跑、記憶體版搶票、可取消的付款） |
| 2 | 照抄 OTel `resource.Merge` 的合併規則（不 import OTel） |
| 3、5 | glebarez/sqlite + `os.MkdirTemp` 暫存資料庫，跑真的 GORM 查詢 |
| 7 | 在暫存目錄建一個小模組，真的執行 `go vet` |
| 8 | 沒有錯誤行為可重現，印出成本分析與驗證指令 |

---

## 對照 TypeScript

TS 的 code review 習慣大多可以直接帶過來，但 Go 有一批「TS 不會發生、所以 TS 工程師不會去看」的地方。

| 概念 | TypeScript / Node | Go |
|------|------|------|
| 錯誤被忽略 | `await` 漏寫、Promise 沒 `catch`（`@typescript-eslint/no-floating-promises` 會抓） | `err` 沒檢查、`_ =` 吞掉；GORM 的 `.Error` 沒看。`errcheck` linter 會抓 |
| 併發 | 單執行緒；競態只發生在 `await` 之間 | goroutine 真的同時跑；data race（`-race`）+ 邏輯競態（check-then-act） |
| 資源釋放 | `try/finally`、`using`（TS 5.2+） | `defer`；注意迴圈裡的 `defer`、`defer` 的參數在宣告時就求值 |
| 背景工作的生命週期 | `setInterval` 沒清、listener 沒移除 | goroutine 沒有結束條件、channel 沒人收 → 洩漏 |
| 取消 | `AbortSignal`；很多函式庫不收 signal | `ctx` 是第一個參數；取消後回 `context.Canceled`，**要和業務失敗分開** |
| 空值 | `null` / `undefined`、strict null checks | nil pointer、nil map 寫入 panic、**typed nil 放進 interface 後 `!= nil`** |
| ORM 回傳值 | Prisma / TypeORM 回傳新物件 | GORM 填進你傳的 struct，舊主鍵會變成查詢條件 |
| 格式與靜態檢查 | Prettier + ESLint | `gofmt`（沒得爭）+ `go vet` + golangci-lint |
| 型別 | 結構化型別、`any` 會傳染 | 結構化介面、明確轉型；`any` 要型別斷言（`v, ok := x.(T)`） |

```ts
// TS：check-then-act 也會發生——競態出現在 await 之間
async function charge(orderId: string) {
  if (await redis.get(`paid:${orderId}`)) return;  // 兩個請求都在這裡拿到 null
  await paymentGateway.charge(orderId);              // 都扣款了
  await redis.set(`paid:${orderId}`, '1');
}

// 修法：原子操作，先佔位再做事
async function chargeOnce(orderId: string) {
  const ok = await redis.set(`paid:${orderId}`, '1', { NX: true, PX: 600_000 });
  if (ok !== 'OK') return;
  await paymentGateway.charge(orderId);
}
```

```go
// Go：同樣的競態，而且不需要 await——兩個 goroutine 本來就同時在跑
func (w *Worker) chargeBuggy(orderID string) {
	if w.idem.Check(orderID) { // 兩個 goroutine 都拿到 false
		return
	}
	w.gateway.Charge(orderID) // 都扣款了
	w.idem.Mark(orderID)
}

// 修法：原子操作，先佔位再做事
func (w *Worker) chargeOnce(orderID string) {
	if !w.idem.TryMark(orderID) { // 內部是 sync.Map.LoadOrStore，只有一個人拿到 true
		return
	}
	w.gateway.Charge(orderID)
}
```

**心智轉換**：

- **「單執行緒所以不用擔心併發」在 Go 不成立**——每個 HTTP handler、每個 worker 都是獨立的 goroutine。review Go 時，看到「先查再寫」就要問：兩個 goroutine 同時跑會怎樣？
- **Go 的錯誤是回傳值，忘了檢查不會有任何警告**（不像未處理的 Promise rejection 會印出來）。review 時要掃過每一個 `err`，特別是 GORM 的 `.Error`。
- **`ctx` 取消是一種結果，不是一種失敗。** TS 的 `AbortError` 通常被當成「使用者不要了」直接忽略；Go 的後端程式碼裡，取消常發生在關機或逾時，**這時候你不知道對方做完了沒有**，不能當成失敗處理（PR #9）。
- **`gofmt` 讓格式之爭消失，`go vet` 讓一部分「看起來沒錯」的寫法變成 CI 錯誤**——reviewer 的時間應該花在工具抓不到的地方：業務規則、併發、錯誤語意。

## 練習

1. 九個 PR 都 review 完之後，挑你最沒把握的兩個，把你的 comment 和參考 review 並排，找出差別：是少了證據、少了修法，還是等級標錯了？
2. 為 PR #3 寫一個表格驅動測試（table-driven test），每一列是一組訂單資料，至少包含：全部 1 張、有 4 張的、有 failed 的、有 cancelled 的、沒有訂單。
3. 把 PR #4 的 `chargeDuplicates` 改成用 `sync.Mutex` + `map[string]bool` 實作 `TryMark`，再跑 `go test -count=50 ./tutorials/52-code-review`。
4. 找一個你自己最近寫的 PR（任何語言），用本課的 Go checklist 自我 review 一次，寫下你找到的問題。
5. 挑 repo 裡任何一個檔案，寫一個「看起來很合理、但有 bug」的 PR 給同事 review（附上參考答案），看他能不能抓到。

## 下一課預告

**🎉 恭喜你完成全部 52 課！**

從第一課的變數與型別，到 goroutine、Clean Architecture、gRPC、可觀測性、分散式一致性，再到 runtime 底層與四場事故演練，最後用 code review 把它們串起來——你已經具備獨立負責一個 Go 後端服務的能力了。

接下來建議：

1. **從零重寫搶票系統**：不看 `ticket-system/`，只看 `ROADMAP.md` 和需求，自己寫一遍 WAL、Saga、冪等、熔斷，寫完再拿本課的 checklist 和原專案對照。
2. **讀《100 Go Mistakes and How to Avoid Them》**（Teiva Harsanyi）：本課很多題目都是書中錯誤的實例，讀完會發現自己在 review 時能叫出更多名字。
3. **讀 Go 標準庫的原始碼**：`net/http`、`context`、`sync` 都不大，而且是最好的 Go 風格範本。
4. **參與開源專案的 code review**：在 GitHub 上找你常用的 Go 套件，先從讀別人的 PR review 開始。
5. **回頭看 `EXERCISES.md`、`BEYOND.md`**：裡面還有系統設計、事故除錯與進階主題的練習題。
