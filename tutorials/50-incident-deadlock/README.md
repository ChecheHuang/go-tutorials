# 第五十課：事故演練 — 死鎖

> **一句話總結**：死鎖不吵不鬧——程式沒崩、CPU 很低、`/healthz` 正常，只有某些請求永遠不回；不要猜，先拿 goroutine dump 看「誰拿著哪把鎖、在等哪把鎖」。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🔴 資深工程師 | **必備**：能從 goroutine dump 找出死鎖、知道三種常見成因 |
| ⚫ Staff / Principal | **核心能力**：訂出加鎖順序規範、讓「卡住」變成可觀測、可告警的錯誤 |

## 你會學到什麼？

- 三種最常見的卡死：**兩把鎖加鎖順序相反**、**`sync.Mutex` 不可重入**、**channel 雙方互等**
- 死鎖的症狀長什麼樣：服務沒崩但不回應、CPU 很低、goroutine 數不變
- 怎麼讀 `/debug/pprof/goroutine?debug=2`：`[sync.Mutex.Lock]`、`[chan send]` 與卡住的行號
- 為什麼 Go 的 `all goroutines are asleep - deadlock!` 在真正的服務裡幾乎不會出現
- `SIGQUIT` 在 Linux / macOS 怎麼用、Windows 為什麼要改用 pprof
- 修法：固定加鎖順序、縮小臨界區、`xxxLocked()` 輔助函式、`TryLock` 的取捨、用 `context` 加逾時

## 執行方式

```bash
go run ./tutorials/50-incident-deadlock           # 有問題的版本：印出症狀與卡住的 goroutine，約 3 秒結束
go run ./tutorials/50-incident-deadlock -fixed    # 修好的版本
go run ./tutorials/50-incident-deadlock -pprof    # 跑完後保留 localhost:6060 讓你用 pprof 查（Ctrl+C 結束）
go test ./tutorials/50-incident-deadlock          # 測試修好的版本
```

程式不會真的永久卡住：它用逾時偵測「卡住了」，把卡住的 goroutine 摘要印出來就結束。卡住的 goroutine 會一直留到行程結束——就跟線上一樣，只有重啟才會消失。

---

## 🚨 事故現場

```
[PagerDuty] 🔴 CRITICAL  wallet-api  /transfer p99 > 5s（持續 10 分鐘）
[PagerDuty] 🟡 WARNING   wallet-api  /transfer 成功率 61%
```

**值班紀錄（你是今晚的 on-call）**

| 時間 | 事件 |
|------|------|
| 21:58 | 行銷活動開跑：「好友互轉紅包，雙方各得 10 元」 |
| 22:03 | `/transfer` p99 從 40ms 跳到 30s（= 閘道逾時上限） |
| 22:05 | 客服回報：部分使用者轉帳「一直轉圈」，有些人卻正常 |
| 22:07 | 你打開監控：Pod 都是 Running、沒有重啟、沒有 panic log |
| 22:09 | `/healthz` 一直回 200，Kubernetes 不覺得它有病，所以也不會幫你重啟 |
| 22:10 | 有同事建議「先重啟再說」——重啟後 6 分鐘，同樣的症狀又出現 |

**監控面板**

```
CPU 使用率（wallet-api）            goroutine 數量
100% ┤                               400 ┤
     │                                   │
 50% ┤                               200 ┤          ┌──────────────── 不再變化
     │                                   │      ┌───┘
  5% ┤▇▇▇▇▇▇▇▇▇▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁▁        50 ┤▁▁▁▁▁▁┘
     └─────┬──────┬──────┬─────          └─────┬──────┬──────┬─────
         22:00  22:05  22:10               22:00  22:05  22:10

/transfer 成功率                       /healthz
100% ┤▇▇▇▇▇▇▇▇▇▇▇▅▅▃▃▃▃▃▃▃▃▃▃▃▃       200 OK ████████████████████████
 50% ┤                                       （從頭到尾都是綠的）
     └─────┬──────┬──────┬─────
         22:00  22:05  22:10
```

**奇怪的地方**

- CPU 從 20% 掉到 2%：流量沒變，機器卻變「閒」了。
- goroutine 數量漲到某個數字之後就**完全不動**，不像 goroutine 洩漏那樣一路往上爬。
- 只有某些帳戶的轉帳會卡；`C → D` 這種跟「熱門帳戶」無關的轉帳一切正常。
- 沒有任何錯誤 log——卡住的請求根本沒有走到 `return`。

本課的 `main.go` 把這個服務縮小成 4 個帳戶，在你的電腦上重現同樣的症狀。

## 你的任務

1. 執行 `go run ./tutorials/50-incident-deadlock -pprof`，**先不要看 `main.go`**。
2. 只用下面的「調查工具」，回答三個問題：
   - 卡住的請求停在哪一個函式、哪一行？
   - 它在等什麼？那個東西現在在誰手上？
   - 為什麼 `C → D` 沒事、`A → C` 卻也卡住了？
3. 寫下你認為的根因，再打開「根因與修正」對答案。
4. 加分題：程式裡其實藏了**三種**不同的卡死，你找得到幾種？

## 調查工具

### 1. goroutine dump（最重要）

```bash
curl "http://localhost:6060/debug/pprof/goroutine?debug=2"
```

`debug=2` 的格式和 panic 時印的一模一樣：每個 goroutine 一段，第一行方括號裡是**它在等什麼**。實際輸出（節錄）：

```
goroutine 16 [sync.Mutex.Lock]:
internal/sync.runtime_SemacquireMutex(0x1b1e82237540?, 0xba?, 0x6?)
	C:/Program Files/Go/src/runtime/sema.go:95 +0x25
internal/sync.(*Mutex).lockSlow(0x1b1e82218560)
	C:/Program Files/Go/src/internal/sync/mutex.go:149 +0x15d
internal/sync.(*Mutex).Lock(...)
	C:/Program Files/Go/src/internal/sync/mutex.go:70
sync.(*Mutex).Lock(...)
	C:/Program Files/Go/src/sync/mutex.go:46
main.transferBuggy(0x1b1e82218540, 0x1b1e82218558, 0x64)
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:76 +0xad
main.(*bank).handler.func2({0x7ff682423ad0, 0x1b1e82446000}, 0x1b1e8242c000)
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:155 +0x12b
...

goroutine 50 [sync.Mutex.Lock]:
...
main.transferBuggy(0x1b1e82218558, 0x1b1e82218540, 0x32)
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:76 +0xad
...

goroutine 28 [sync.Mutex.Lock]:
...
main.(*Wallet).Balance(0x0?)
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:293 +0x4b
main.(*Wallet).WithdrawBuggy(0x1b1e823140e0, 0x64)
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:305 +0x7a

goroutine 92 [chan send]:
main.reconcile.func2()
	C:/work/alphacore/tutorials/go-tutorials/tutorials/50-incident-deadlock/main.go:361 +0x30
created by main.reconcile in goroutine 1
```

怎麼讀：

| 方括號裡的狀態 | 意思 |
|------|------|
| `[sync.Mutex.Lock]` | 在等一把 `sync.Mutex`（`RWMutex` 會是 `sync.RWMutex.Lock` / `RLock`） |
| `[chan send]` / `[chan receive]` | 卡在 channel 送 / 收，對面沒有人 |
| `[select]` | 卡在 `select`，所有 case 都沒好 |
| `[IO wait]` | 在等網路（HTTP server 的 listener 就長這樣，正常） |
| `[sync.Mutex.Lock, 12 minutes]` | 卡超過 1 分鐘時會加上時間——線上看到這個幾乎可以確定是死鎖 |

**看參數**：`transferBuggy(0x…540, 0x…558, 0x64)` 和 `transferBuggy(0x…558, 0x…540, 0x32)`——兩個 goroutine 拿的是**同一對帳戶指標、順序相反**。

### 2. 聚合版：誰卡在同一個地方

```bash
curl "http://localhost:6060/debug/pprof/goroutine?debug=1"
```

`debug=1` 會把 stack 一模一樣的 goroutine 合併，前面的數字是「有幾個」。線上有幾千個 goroutine 時先看這個：

```
goroutine profile: total 13
2 @ 0x7ff6820b5aee 0x7ff682094ce5 ...
#	0x7ff6820b6e44	internal/sync.runtime_SemacquireMutex+0x24	C:/Program Files/Go/src/runtime/sema.go:95
#	0x7ff6820c619c	internal/sync.(*Mutex).lockSlow+0x15c		C:/Program Files/Go/src/internal/sync/mutex.go:149
#	0x7ff6822e708c	internal/sync.(*Mutex).Lock+0xac		C:/Program Files/Go/src/internal/sync/mutex.go:70
#	0x7ff6822e7084	sync.(*Mutex).Lock+0xa4				C:/Program Files/Go/src/sync/mutex.go:46
#	0x7ff6822e7068	main.transferBuggy+0x88				C:/work/.../tutorials/50-incident-deadlock/main.go:76
#	0x7ff6822e780a	main.(*bank).handler.func2+0x12a		C:/work/.../tutorials/50-incident-deadlock/main.go:155
...
```

### 3. `go tool pprof`

```bash
go tool pprof -top http://localhost:6060/debug/pprof/goroutine
```

```
Type: goroutine
Showing nodes accounting for 13, 100% of 13 total
      flat  flat%   sum%        cum   cum%
        11 84.62% 84.62%         11 84.62%  runtime.gopark
         ...
         0     0%   100%          4 30.77%  internal/sync.(*Mutex).Lock
         0     0%   100%          4 30.77%  internal/sync.(*Mutex).lockSlow
```

`cum` 欄的 `(*Mutex).Lock` 佔了 4 個 goroutine——在 goroutine 數不多時直接看 `debug=2` 比較快；goroutine 上萬時再用這個找熱點。（這個指令會在 `~/pprof/` 存一份檔案，看完可以刪掉。）

### 4. `SIGQUIT`（Linux / macOS）

```bash
kill -QUIT <pid>      # 或在終端機按 Ctrl+\
```

Go runtime 收到 `SIGQUIT` 會把**所有** goroutine 的 stack 印到 stderr（格式同 `debug=2`），然後以 exit code 2 結束。適合「沒開 pprof 的服務」，但**行程會死掉**，而且容器裡要確定 stderr 有被收進 log。

**Windows 沒有 `SIGQUIT`**：在主控台按 Ctrl+Break，Go 會把它當成一般的中斷訊號（`os.Interrupt`），不會印 stack。所以本課在 Windows 上一律用 pprof；這也是「線上服務一定要有一個（不對外的）pprof 端點」的理由。

### 5. 不要用錯工具：block / mutex profile

`/debug/pprof/block` 和 `/debug/pprof/mutex` 聽起來很對題，但它們是在「等完了」或「鎖被釋放」時才記錄——**真正的死鎖永遠等不完、永遠不釋放，所以不會出現在這兩個 profile 裡**。它們適合找「鎖競爭很慢」，不適合找「卡死」。

## 提示

<details><summary>提示 1</summary>

把 `debug=2` 裡所有 `[sync.Mutex.Lock]` 的 goroutine 列出來，看它們卡在 `main.go` 的哪幾行。有兩個卡在**同一行**，一個卡在**另一行**。卡在第 71 行的那個，跟卡在第 76 行的兩個是什麼關係？

</details>

<details><summary>提示 2</summary>

`transferBuggy` 的參數是 `(from, to)`。比對兩個卡在第 76 行的 goroutine 的前兩個參數值。如果 goroutine X 已經拿到 `from` 的鎖、正在等 `to` 的鎖，那 `to` 的鎖現在在誰手上？

</details>

<details><summary>提示 3</summary>

`WithdrawBuggy` 卡在 `Balance()` 裡面——但錢包只有一個 goroutine 在用。誰拿著那把鎖？Go 的 `sync.Mutex` 會記得「是誰鎖的」嗎？

另外，`[chan send]` 的兩個 goroutine：無緩衝 channel 的 send 要等到什麼時候才會返回？

</details>

## 根因與修正

<details><summary>看解答（先自己追過再打開）</summary>

### 根因一：兩把鎖，加鎖順序相反

```go
// ❌ 修正前
func transferBuggy(from, to *Account, amount int) error {
	from.mu.Lock()
	defer from.mu.Unlock()

	riskCheck() // 在臨界區裡做慢事：放大了死鎖機率，也拖慢所有要用這個帳戶的人

	to.mu.Lock() // A→B 的 goroutine 拿著 A 等 B；B→A 的 goroutine 拿著 B 等 A
	defer to.mu.Unlock()
	...
}
```

- `A→B` 先鎖 A、等 B；同時 `B→A` 先鎖 B、等 A：**環狀等待**，永遠等不到。
- 之後所有碰到 A 或 B 的轉帳（例如 `A→C`）都會卡在第一把鎖（第 71 行），所以 goroutine 數會漲一點然後停住。
- 在鎖裡做 20ms 的 `riskCheck()` 讓「兩邊都剛好拿到第一把」從偶發變成幾乎必然——活動期間「互轉紅包」讓 A→B、B→A 同時發生的機率暴增，這就是 22:03 開始出事的原因。重啟只是把卡住的 goroutine 清掉，6 分鐘後又會撞上。

```go
// ✅ 修正後
func transferFixed(from, to *Account, amount int) error {
	if from == to {
		return errors.New("不能轉給自己") // 否則同一把鎖會被鎖兩次
	}

	riskCheck() // 不需要鎖的事，先在鎖外做完（縮小臨界區）

	first, second := from, to
	if second.ID < first.ID { // 全系統只有一種加鎖順序：ID 小的先鎖
		first, second = second, first
	}
	first.mu.Lock()
	defer first.mu.Unlock()
	second.mu.Lock()
	defer second.mu.Unlock()
	...
}
```

### 根因二：`sync.Mutex` 不可重入

```go
// ❌ 修正前
func (w *Wallet) WithdrawBuggy(amount int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Balance() < amount { // Balance() 裡面又 w.mu.Lock() → 自己等自己
		...
```

```go
// ✅ 修正後：拿著鎖時只呼叫不加鎖的 xxxLocked 版本
func (w *Wallet) balanceLocked() int { return w.balance } // 呼叫端必須已持有 w.mu

func (w *Wallet) WithdrawFixed(amount int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.balanceLocked() < amount {
		...
```

Go 刻意不提供可重入鎖（recursive mutex）：可重入鎖會讓「這個函式被呼叫時，資料是否處在一致狀態」變得模糊。慣例是**對外方法加鎖、內部 helper 不加鎖並以 `Locked` 結尾**。

### 根因三：channel 雙方互等

```go
// ❌ 修正前：兩邊都「先送再收」，無緩衝 channel 的送出要等對方來收
go func() { aToB <- 120; results <- 120 + <-bToA }()
go func() { bToA <- 80; results <- 80 + <-aToB }()
```

```go
// ✅ 修正後：給 1 格緩衝（送出不必等對方），每個等待點都能被 ctx 取消
aToB, bToA := make(chan int, 1), make(chan int, 1)
worker := func(out chan<- int, in <-chan int, mine int) {
	select {
	case out <- mine:
	case <-ctx.Done():
		return
	}
	select {
	case theirs := <-in:
		results <- mine + theirs
	case <-ctx.Done():
	}
}
```

### 止血：`TryLock` 與可逾時的鎖

```go
if !mu.TryLock() {          // Go 1.18+：拿不到立刻回 false
	return ErrBusy          // 回 503 / 稍後重試，而不是讓請求永遠掛著
}
defer mu.Unlock()
```

```go
// sync.Mutex 沒有 LockWithTimeout；需要逾時就用容量 1 的 channel 當鎖
type CtxMutex struct{ ch chan struct{} }

func (m *CtxMutex) Lock(ctx context.Context) error {
	select {
	case m.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
```

取捨：

| 做法 | 優點 | 缺點 |
|------|------|------|
| 固定加鎖順序 | **根治**，沒有額外成本 | 要全團隊遵守；鎖的「順序鍵」要穩定（ID、記憶體位址都行，但要一致） |
| 縮小臨界區 | 降低競爭與死鎖機率，吞吐量也變好 | 要小心「鎖外讀到的資料」在鎖內可能已過期，需重新檢查 |
| `TryLock` | 永遠不會卡 | 失敗要有處理策略；Go 官方文件也說正確的使用情境很少，常代表設計有更深的問題 |
| `CtxMutex` + 逾時 | 卡住會變成看得到的錯誤（有 log、有指標） | 根因沒消失；比 `sync.Mutex` 慢一些 |
| 資料庫層的鎖 | PostgreSQL / MySQL 會偵測死鎖並讓一方失敗 | Go 的 `sync.Mutex` 沒有偵測，只能靠你自己 |

修正後的對比（`go run ./tutorials/50-incident-deadlock -fixed` 實際輸出節錄）：

```
=== 對比總結（❌ 錯誤版 → ✅ 修正版）===
  • A→B / B→A 同時轉帳：  ❌ 0/2 成功，其餘逾時 → ✅ 2/2 成功
  • 400 次隨機互轉：      ❌ 不敢跑 → ✅ 400/400 成功，耗時 420ms，總額 4000
  • 鎖內呼叫 Balance()：  ❌ 卡死（200ms 沒回應） → ✅ 完成
  • 兩個 goroutine 交換：  ❌ 200ms 逾時 → ✅ 完成（合計 200 筆）
  • 卡住的 goroutine：    ❌ 6 個（永遠不會自己好）→ ✅ 0 個
```

</details>

## 事後檢討（Postmortem）

### 範例（已填好）

| 項目 | 內容 |
|------|------|
| **標題** | wallet-api 轉帳死鎖，部分轉帳無回應 25 分鐘 |
| **影響** | 22:03–22:28，約 39% 的 `/transfer` 請求逾時（30s）；無資料錯誤（卡住的交易沒有寫入） |
| **偵測** | p99 告警（22:13，延遲 10 分鐘才觸發）；`/healthz` 全程正常，Kubernetes 未自動重啟 |
| **根因** | `transfer()` 依「轉出 → 轉入」順序加鎖；活動讓 A→B、B→A 同時發生，形成環狀等待。鎖內的 20ms 風控查詢擴大了競爭窗口 |
| **觸發** | 「好友互轉紅包」活動讓雙向轉帳在同一秒內發生 |
| **緩解** | 22:10 重啟（6 分鐘後復發）；22:20 關閉活動入口；22:28 上線修正版 |
| **修正** | 依帳戶 ID 排序加鎖；風控查詢移到鎖外；鎖內只呼叫 `xxxLocked()` |
| **做得好的** | 有 pprof 端點，5 分鐘內從 goroutine dump 定位到行號 |
| **做得不好的** | 第一個反應是重啟，浪費 10 分鐘；`/healthz` 無法反映「API 卡住」 |

**後續行動**

| 行動 | 負責人 | 期限 |
|------|------|------|
| 新增 `-race` 與「雙向轉帳」併發測試到 CI | 後端 | 本週 |
| `/healthz` 改為實際走一次轉帳路徑（或檢查請求逾時率） | SRE | 兩週 |
| 告警：`goroutine 數持平 + 延遲飆升 + CPU 下降` 組合告警 | SRE | 兩週 |
| 加鎖規範寫進 Code Review checklist（見第 52 課） | Tech Lead | 本週 |

### 空白範本

```markdown
## <事故標題>

- 影響範圍與時間：
- 如何被發現（誰、什麼告警、延遲多久）：
- 時間軸：
  - HH:MM
- 根因（技術）：
- 觸發條件（為什麼是今天）：
- 緩解措施：
- 永久修正：
- 做得好的：
- 可以更好的：
- 後續行動（行動 / 負責人 / 期限）：
```

## 預防

- **只用一把鎖就夠的地方，不要用兩把。** 大部分「要同時鎖兩個東西」的需求，都可以改成一把較粗的鎖或交給資料庫交易。
- **一定要多把鎖時，寫下全域順序**（例如「依 ID 由小到大」），並在 code review 時檢查。
- **鎖內不呼叫外部 I/O、不呼叫別人的 callback、不做慢事**：網路、DB、log 到遠端、`riskCheck()` 都放到鎖外。
- **拿著鎖時不要呼叫自己的公開方法**；需要就拆出 `xxxLocked()`。`RWMutex` 也一樣：拿著 `RLock` 再 `Lock` 會卡死自己（升級鎖不存在）。
- **channel 的每個等待點都要有出口**：`select` 搭配 `ctx.Done()`；先想清楚「誰負責收、誰負責關」。
- **讓卡住變得可觀測**：pprof 端點（不對外）、請求逾時、`goroutine 數 + 延遲 + CPU` 的組合告警。
- **測試**：併發測試加上逾時保護（本課 `finishWithin`），再跑 `go test -race`。注意 `-race` 抓的是 data race，**抓不到死鎖**。

## 在部落格 / 搶票專案中的對應

| 檔案 | 對應 |
|------|------|
| `internal/handler/router.go` | 部落格在 `server.mode=debug` 時掛上 `/debug/pprof/goroutine`，正是本課的調查入口；正式環境應只在內網或另開 port |
| `internal/repository/article_repository.go` | 部落格沒有自己的 `sync.Mutex`，狀態都在 DB；死鎖會發生在資料庫層——兩個交易用相反順序更新兩列，PostgreSQL 會回 `deadlock detected`，SQLite 會回 `database is locked` |
| `ticket-system/internal/ws/hub.go` | `Broadcast` 先 `writeMu.Lock()` 再 `mu.RLock()`，`Unregister` 只拿 `mu`；全檔案只有「`writeMu` → `mu`」一種順序，所以安全。失敗的連線在放掉 `mu` 之後才 `Unregister`，避免同一把鎖重入 |
| `ticket-system/pkg/stockstore/memory.go` | `getOrCreate` 先 `RLock` 查、**放掉**之後才 `Lock` 建立——如果拿著 `RLock` 直接 `Lock` 就會自己卡死自己 |
| `ticket-system/internal/mq/broker.go` | `Publish` 拿著 `RLock` 送訊息，但用 `select { case ch <- msg: default: }` 非阻塞送出；如果改成阻塞送出，訂閱者一慢，`Close()` 要拿的寫鎖就永遠拿不到 |
| `ticket-system/internal/wal/wal.go` | `Write`、`Commit` / `Fail` 先拿 `w.mu` 再呼叫 `persist`；`persist`、`compact` 的註解寫明「呼叫端必須持有 w.mu」而且自己不加鎖——就是 `xxxLocked()` 慣例，只是用註解而不是函式名稱表達 |

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|------|------|
| 程序內的鎖 | 單執行緒，一般不需要；要排隊用 `async-mutex` 之類的 Promise 鎖 | `sync.Mutex` / `sync.RWMutex`，多個 goroutine 真的同時跑 |
| 死鎖的樣子 | 兩個 `async` 函式互相 `await` 對方的 Promise，或 `await` 一個永遠不 resolve 的 Promise | goroutine 卡在 `[sync.Mutex.Lock]` / `[chan send]` |
| 資料庫層的死鎖 | 兩個交易相反順序 `SELECT ... FOR UPDATE`，DB 會偵測並讓一方失敗 | 一樣；但 `sync.Mutex` 層級的死鎖**沒有人偵測** |
| 看「卡在哪」 | 沒有內建端點；`--inspect` + DevTools，或 `why-is-node-running` 看是什麼讓程序活著 | `import _ "net/http/pprof"` → `/debug/pprof/goroutine?debug=2` |
| 卡住的指標 | event loop lag（`perf_hooks.monitorEventLoopDelay`）——注意 `await` 卡住**不會**造成 lag | goroutine 數持平 + 延遲飆升 + CPU 下降 |
| 逾時 | `AbortSignal.timeout(ms)`、`Promise.race` | `context.WithTimeout`、`select` + `ctx.Done()` |
| 拿不到就放棄 | `async-mutex` 的 `tryAcquire` | `sync.Mutex.TryLock()`（Go 1.18+） |

```ts
// TS：兩個 Promise 互等——不會吃 CPU、不會報錯，就是永遠 pending
let resolveA!: () => void, resolveB!: () => void;
const aReady = new Promise<void>(r => (resolveA = r));
const bReady = new Promise<void>(r => (resolveB = r));

async function a() { await bReady; resolveA(); } // 等 B 好了才宣告 A 好
async function b() { await aReady; resolveB(); } // 等 A 好了才宣告 B 好

await Promise.race([
  Promise.all([a(), b()]),
  new Promise((_, reject) => AbortSignal.timeout(500).addEventListener('abort', () => reject(new Error('卡住了')))),
]);
```

```go
// Go：同樣的互等，但卡住的是兩個 goroutine，dump 得到、看得到行號
aReady, bReady := make(chan struct{}), make(chan struct{})
go func() { <-bReady; close(aReady) }()
go func() { <-aReady; close(bReady) }()

ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
defer cancel()
select {
case <-aReady:
case <-ctx.Done():
	fmt.Println("卡住了：", ctx.Err()) // 再去 /debug/pprof/goroutine?debug=2 看兩個 [chan receive]
}
```

**心智轉換**：

- **Node 的「卡住」只是一個永遠 pending 的 Promise；Go 的「卡住」是一個真的停在某一行的 goroutine。** 前者幾乎查不到在等誰，後者用 goroutine dump 就能看到行號與參數——Go 反而比較好查。
- **單執行緒讓你在 Node 很少碰到 Mutex 死鎖，但「加鎖順序」的觀念一樣重要**：資料庫的 row lock、Redis 的分散式鎖都會在相反順序時互等，換到 Go 只是多了一層程序內的鎖。
- **Go 的 runtime 不會幫你偵測服務裡的死鎖。** `all goroutines are asleep` 只在「全部」goroutine 都睡著時才報，一個 HTTP listener 就讓它永遠不會報；要靠逾時與 pprof 自己發現。
- **`await` 卡住不會造成 event loop lag，`sync.Mutex` 卡住也不會吃 CPU**——兩邊都要用「延遲」而不是「CPU」來告警。

## 練習

1. 把 `transferFixed` 的排序改成依「帳戶名稱字串」而不是 ID，跑一次 `-fixed` 與 `go test`，確認仍然不會死鎖。為什麼任何「全序」都可以？
2. 把 `riskCheck()` 放回 `transferFixed` 的鎖裡面，觀察壓力測試的耗時變化，用「臨界區」解釋。
3. 寫一個 `RWMutex` 的「升級鎖」死鎖：拿著 `RLock()` 再呼叫 `Lock()`。用 `stuckGoroutines("")` 看它的狀態字串是什麼。
4. 用 `CtxMutex` 改寫 `Account.mu`，讓轉帳在 100ms 拿不到鎖時回 503，並加一個 Prometheus 風格的計數器記錄「拿鎖逾時次數」。
5. 在 Linux / macOS / WSL 上，對 `go run ./tutorials/50-incident-deadlock -pprof` 的行程送 `kill -QUIT <pid>`，比較 stderr 的輸出和 `debug=2` 有什麼不同。

## 下一課預告

**第五十一課：事故演練 — 連鎖失敗與容量估算** — 這次下游沒有卡死，只是「變慢」：上游沒設逾時、重試沒有退避也沒有上限，結果把自己和整條呼叫鏈一起拖垮。我們會用 Little's Law 和自己寫的小壓測器算出系統到底撐得住多少流量。
