# 第四十七課：事故演練 — Goroutine 洩漏

> **一句話總結**：goroutine 很便宜，但「開了卻沒有人讓它結束」的 goroutine 會一直累積，帶著它抓住的記憶體一起把服務拖垮；pprof 一眼就能看到幾百個停在同一行的 goroutine。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🔴 資深工程師 | **必備**：看到 goroutine 數只漲不跌，要能在 15 分鐘內用 pprof 找到哪一行 |
| ⚫ Staff / Principal | **核心能力**：把「每個 goroutine 都要有結束條件」變成團隊的 review 規則和 CI 測試 |

## 你會學到什麼？

- 從「goroutine 數、記憶體隨時間線性成長，重啟就恢復」判斷是 goroutine 洩漏
- 用 `runtime.NumGoroutine` 看趨勢，用 `/debug/pprof/goroutine?debug=1` 找出「同一個 stack 有幾百個」
- 兩種最常見的洩漏：**送不出去的無緩衝 channel**、**沒人通知它結束的背景 goroutine**
- `context` 的 `defer cancel()` 為什麼是結束背景工作的標準做法
- 用「測試前後比對 goroutine 數」（`goleak` 的核心概念）把洩漏擋在 CI，不加任何依賴
- 寫一份事後檢討（Postmortem）

## 執行方式

```bash
# 有問題的版本（事故現場）
go run ./tutorials/47-incident-goroutine-leak

# 修好的版本
go run ./tutorials/47-incident-goroutine-leak -fixed

# 開 pprof（localhost:6060），模擬跑完後保持開著，Ctrl+C 結束
go run ./tutorials/47-incident-goroutine-leak -pprof

# 測試（驗證修好的版本沒有洩漏）
go test ./tutorials/47-incident-goroutine-leak
```

> 建議順序：先跑第一個指令，**不要看 `main.go` 的解答區、不要打開下面的「看解答」**，照「你的任務」自己追一遍。

---

## 🚨 事故現場

你是這週的 on-call。半夜手機響了：

```
[PagerDuty] 🔴 FIRING  recommend-api  container memory > 85% (pod recommend-api-7c9f-x2k)
[PagerDuty] 🟡 FIRING  recommend-api  go_goroutines > 5000
```

**時間軸**

| 時間 | 事件 |
|------|------|
| 週一 10:00 | 部署 v2.14：推薦 API 加上「45ms 拿不到推薦就先回空結果」的逾時保護、加上進度回報 |
| 週一 ~ 週三 | 一切正常，沒有任何錯誤告警 |
| 週四 02:13 | 記憶體告警。Grafana 上看到記憶體是**一條斜直線**，從週一部署後就開始往上爬 |
| 週四 02:20 | 有人手動重啟了一個 pod，記憶體掉回 80 MB，然後**又開始以同樣斜率往上爬** |
| 週四 02:25 | 下游推薦服務的團隊回報：他們週三晚上開始延遲變高（p50 從 20ms 變 50ms） |

**監控圖（過去 72 小時）**

```
go_goroutines                                      container_memory_working_set
5000 ┤                                    ╭─       1.6G ┤                                    ╭─
4000 ┤                              ╭─────╯        1.2G ┤                              ╭─────╯
3000 ┤                       ╭──────╯              0.8G ┤                       ╭──────╯
2000 ┤                ╭──────╯                     0.4G ┤                ╭──────╯
1000 ┤        ╭───────╯                            0.1G ┤────────────────╯
  50 ┼────────╯                                         └─┬──────────┬──────────┬──────────┬
     └─┬──────────┬──────────┬──────────┬            週一 10:00   週二        週三      週四 02:00
    週一 10:00   週二        週三      週四 02:00               ↑ 部署 v2.14
                                                           （週三晚上下游變慢後，斜率變陡）
```

**使用者回報**

- 「推薦區塊常常是空的」（客服轉來 12 張單）
- 但 API 的錯誤率是 0%，p99 latency 也穩定在 45ms 左右

**CPU 不高、錯誤率 0%、latency 穩定——只有 goroutine 數和記憶體一直往上爬，重啟後又重來一次。**

## 你的任務

用本課的程式重現事故，回答下面的問題（先寫下你的答案再看提示）：

1. 這是「流量變大」還是「洩漏」？從哪個指標的**形狀**判斷？
2. 多出來的 goroutine 停在哪幾行？各有多少個？它們在**等什麼**？
3. 為什麼下游變慢之後，洩漏變快了？（提示：45ms 的逾時）
4. 為什麼錯誤率是 0%、latency 也正常，監控卻沒有更早發現？
5. 怎麼修？修完要怎麼證明真的修好了？要加什麼測試和告警？

## 調查工具

### 1. 看趨勢：`runtime.NumGoroutine()` + `runtime.ReadMemStats()`

本課的程式每一輪打 400 個請求，打完等 150ms 再量。實際輸出：

```
$ go run ./tutorials/47-incident-goroutine-leak
=== 第 47 課：推薦 API 模擬（有問題的版本）===
每輪 400 個請求，逾時 45ms，下游延遲 0~90ms

輪次      goroutine    HeapInuse      逾時數
開始              1        0.9MB        -
第1輪           401       15.3MB      200
第2輪           801       28.3MB      200
第3輪          1201       41.1MB      200
第4輪          1601       67.0MB      200
第5輪          2001       68.9MB      200
第6輪          2401       94.2MB      200
第7輪          2801       93.0MB      200
第8輪          3201      118.4MB      200

總結（有問題的版本）：goroutine 1 → 3201（+3200），HeapInuse 0.9 → 118.4 MB
⚠️  每輪約多出 400 個 goroutine 沒有回來——流量越大、跑越久，就漲越多。
```

讀法：

- 請求都已經回應了（`runRound` 等所有 handler return 才往下走），**goroutine 卻沒有回到 1**。
- 每輪固定 +400，跟「逾時數 200」有固定比例 → 每個逾時的請求留下 2 個 goroutine。
- HeapInuse 跟著線性長：留下來的 goroutine 抓著東西不放。

線上服務沒有這張表，但有一樣的東西：Prometheus 的 Go collector 預設就會匯出 `go_goroutines` 和 `go_memstats_heap_inuse_bytes`（第 35 課）。

### 2. 找兇手：`/debug/pprof/goroutine?debug=1`

加 `-pprof` 執行，模擬跑完後程式不會結束，pprof 端點保持開著：

```bash
go run ./tutorials/47-incident-goroutine-leak -pprof
# 另開一個終端機
curl -s "http://localhost:6060/debug/pprof/goroutine?debug=1" | head -12
```

實際輸出（Windows 上路徑是 `C:/...`，Linux / macOS 是 `/home/...`）：

```
goroutine profile: total 3206
1600 @ 0x7ff73679560e 0x7ff7367252bc 0x7ff736724eb7 0x7ff736980432 0x7ff73679cee1
#	0x7ff736980431	main.handleLeaky.func1+0x91	.../tutorials/47-incident-goroutine-leak/main.go:103

1599 @ 0x7ff73679560e 0x7ff736773ac5 0x7ff736980105 0x7ff73679cee1
#	0x7ff736980104	main.watchProgress+0x84	.../tutorials/47-incident-goroutine-leak/main.go:82

1 @ 0x7ff73672c331 0x7ff736797238 0x7ff73697fbb3 0x7ff73679cee1
#	0x7ff736797237	os/signal.signal_recv+0x97	C:/Program Files/Go/src/runtime/sigqueue.go:152
...
```

`debug=1` 會把**同樣 stack 的 goroutine 合併**，前面的數字就是個數。正常服務每一種 stack 通常只有個位數；**一種 stack 有幾百、幾千個，幾乎就是洩漏**。

> 為什麼 `watchProgress` 是 1599 + 1？其中一條剛好醒來在處理 ticker（stack 位置不同），被分到另一組。

想知道它們「在等什麼」，改用 `debug=2`（每個 goroutine 印完整 stack + 狀態）：

```bash
curl -s "http://localhost:6060/debug/pprof/goroutine?debug=2" \
  | grep -o '^goroutine [0-9]* \[[^]]*\]' | sed 's/goroutine [0-9]* //' | sort | uniq -c | sort -rn
```

```
   1601 [select]
   1600 [chan send]
      2 [IO wait]
      1 [syscall]
      1 [running]
      1 [chan receive]
```

```
goroutine 7000 [chan send]:
main.handleLeaky.func1()
	.../tutorials/47-incident-goroutine-leak/main.go:103 +0x92
created by main.handleLeaky in goroutine 7459
	.../tutorials/47-incident-goroutine-leak/main.go:101 +0x116
```

`[chan send]` = 卡在送 channel；`created by` 告訴你是誰開的。線上跑久了，狀態後面還會出現 `[chan send, 1832 minutes]`——卡了 30 小時，鐵證。

### 3. 也可以用 `go tool pprof`

```bash
go tool pprof -top http://localhost:6060/debug/pprof/goroutine
```

```
Showing nodes accounting for 3204, 99.94% of 3206 total
      flat  flat%   sum%        cum   cum%
      3204 99.94% 99.94%       3204 99.94%  runtime.gopark
         0     0% 99.94%       1600 49.91%  main.handleLeaky.func1
         0     0% 99.94%       1600 49.91%  main.watchProgress
```

停住的 goroutine 最後都在 `runtime.gopark`（flat），所以要看 **cum** 欄：哪個自己的函式底下掛了上千個 goroutine。（從 URL 抓的 profile 會另存一份在 `$HOME/pprof/`，用完可以刪。）生產環境不方便 curl 時，`kill -QUIT <pid>`（Linux / macOS）也會把所有 goroutine 的 stack 印到 stderr，效果像 `debug=2`（但 process 會結束）。

### 4. 用測試前後比對

```
$ go test -v ./tutorials/47-incident-goroutine-leak
=== RUN   TestFixedHandlerDoesNotLeak
--- PASS: TestFixedHandlerDoesNotLeak (0.05s)
=== RUN   TestFixedHandlerManyRounds
--- PASS: TestFixedHandlerManyRounds (0.24s)
=== RUN   TestLeakDetectorCatchesLeakyHandler
--- PASS: TestLeakDetectorCatchesLeakyHandler (0.35s)
PASS
ok  	blog-api/tutorials/47-incident-goroutine-leak	0.692s
```

`TestLeakDetectorCatchesLeakyHandler` 是反向驗證：同一套比對方法，對有問題的 handler 一定抓得到。

## 提示

<details>
<summary>提示 1</summary>

打開 `main.go`，看 pprof 告訴你的兩個行號（103 和 82）。

- 第 103 行在送 channel。那個 channel 是誰在收？什麼情況下**收的人已經走了**？
- 無緩衝 channel 的規則：送的人要等到「有人收」才能往下走。如果永遠沒人收呢？

</details>

<details>
<summary>提示 2</summary>

`watchProgress` 只在 `done` 被 close 時結束。找找看 `close(done)` 寫在哪裡——`select` 的兩條路，是不是**都會**走到它？

再看 `ctx`：handler 已經有一個 `ctx` 而且 `defer cancel()` 了，為什麼背景 goroutine 沒用到它？

</details>

<details>
<summary>提示 3</summary>

逾時數是 200，留下的 goroutine 是 400。所以「每個**逾時**的請求留 2 個，成功的不留」。

下游變慢 → 逾時變多 → 洩漏變快。這也解釋了為什麼週三晚上斜率變陡，以及使用者看到「推薦區塊是空的」（逾時就回空結果）。

</details>

## 根因與修正

<details>
<summary>看解答（先自己追過再打開）</summary>

### 根因

**兇手 1：無緩衝 channel + 呼叫端先走**

```go
ch := make(chan []byte)            // 無緩衝
go func() {
    body := fetchRecommendation(id) // 下游 90ms 才回
    ch <- body                      // ← 第 103 行：沒人收，永遠卡在這
}()

select {
case body := <-ch:
    ...
case <-ctx.Done():                  // 45ms 就逾時走掉了
    return ctx.Err()
}
```

handler 逾時 return 之後，就再也沒有人從 `ch` 收東西。下游回來時，goroutine 想送出結果，卻永遠等不到接收者——它和它抓著的 64 KB `body` 都不會被回收（GC 只回收「沒人參考」的東西，而一個卡住的 goroutine 的 stack 永遠算「有人參考」）。

**兇手 2：背景 goroutine 只在成功路徑被通知結束**

```go
done := make(chan struct{})
go watchProgress(done)       // 只有 close(done) 才會結束

select {
case body := <-ch:
    close(done)              // ← 只有成功才 close
    ...
case <-ctx.Done():
    return ctx.Err()         // ← 逾時：忘了 close(done)
}
```

`watchProgress` 裡還有一個每 20ms 醒來一次的 Ticker，所以洩漏的不只是記憶體，還有 CPU（幾千個 goroutine 一直被喚醒）。

### 修正

```diff
 func handleFixed(ctx context.Context, id int) error {
 	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
 	defer cancel()

-	done := make(chan struct{})
-	go watchProgress(done)
+	go watchProgressFixed(ctx)          // 聽 ctx.Done()：defer cancel() 一定會通知到

-	ch := make(chan []byte)
+	ch := make(chan []byte, 1)          // 留 1 格：沒人收也能放下就走
 	go func() {
-		body := fetchRecommendation(id)
+		body, err := fetchRecommendationCtx(ctx, id) // 下游也吃 ctx：逾時就提早收工
+		if err != nil {
+			return
+		}
 		ch <- body
 	}()

 	select {
 	case body := <-ch:
-		close(done)
 		_ = body
 		return nil
 	case <-ctx.Done():
 		return ctx.Err()
 	}
 }
```

```diff
-func watchProgress(done <-chan struct{}) {
+func watchProgressFixed(ctx context.Context) {
 	t := time.NewTicker(20 * time.Millisecond)
+	defer t.Stop()
 	for {
 		select {
-		case <-done:
-			t.Stop()
+		case <-ctx.Done():
 			return
 		case <-t.C:
 			progressTicks.Add(1)
 		}
 	}
 }
```

三個改動各自的作用：

| 改動 | 解決什麼 | 只做這個夠不夠？ |
|------|---------|----------------|
| `make(chan T, 1)` | 送的人永遠不會卡住 | 夠擋住兇手 1，但下游呼叫還是會跑完（浪費下游資源） |
| 下游呼叫吃 `ctx` | 呼叫端放棄，下游也一起停 | 最完整；但舊 SDK 不一定支援，所以緩衝 1 仍要加 |
| 背景 goroutine 聽 `ctx.Done()` | 不管從哪個 `return` 離開，`defer cancel()` 都會通知 | 解決兇手 2。原則：**結束條件要綁在「一定會發生」的事情上**，不要綁在某一條分支上 |

修好後的輸出：

```
$ go run ./tutorials/47-incident-goroutine-leak -fixed
=== 第 47 課：推薦 API 模擬（修好的版本 -fixed）===
每輪 400 個請求，逾時 45ms，下游延遲 0~90ms

輪次      goroutine    HeapInuse      逾時數
開始              1        1.1MB        -
第1輪             1        4.1MB      200
第2輪             1        3.2MB      200
第3輪             1        3.6MB      200
第4輪             1        5.3MB      200
第5輪             1        3.4MB      200
第6輪             1        5.5MB      200
第7輪             1        4.5MB      200
第8輪             1        3.2MB      200

總結（修好的版本 -fixed）：goroutine 1 → 1（+0），HeapInuse 1.1 → 3.2 MB
✅ 每輪結束 goroutine 都回到基準值，沒有洩漏。
```

逾時數一樣是 200（下游還是慢，這是另一個問題），但 goroutine 每輪都回到 1，HeapInuse 在幾 MB 內上下跳（那是還沒被回收的垃圾，不是洩漏）。

</details>

## 事後檢討（Postmortem）

### 範例（已填寫）

> **事件**：recommend-api 記憶體持續成長，週四 02:13 觸發告警
> **嚴重度**：SEV-3（使用者可感知但不影響核心交易）
> **撰寫人**：on-call 工程師　**審閱**：推薦團隊 Tech Lead

**摘要**
v2.14 在推薦 handler 加入 45ms 逾時後，每個逾時請求會留下 2 個永遠不會結束的 goroutine。三天累積約 5000 個 goroutine、1.5 GB 記憶體，接近 container 上限。

**影響**
- 期間約 18% 的推薦請求回空結果（逾時本身是設計行為，但下游變慢放大了比例）
- 未發生 OOMKill；若未處理，預估週四 06:00 前會開始 OOMKill 並造成 5xx

**時間軸**（UTC+8）

| 時間 | 事件 |
|------|------|
| 週一 10:00 | 部署 v2.14 |
| 週三 21:00 | 下游推薦服務延遲上升，逾時比例從 3% 升到 18%，洩漏速度變為 6 倍 |
| 週四 02:13 | 記憶體 > 85% 告警，on-call 收到通知 |
| 週四 02:20 | 重啟一個 pod 作為緩解，確認重啟後同樣斜率復發 |
| 週四 02:31 | `curl /debug/pprof/goroutine?debug=1` 發現 2 種 stack 各約 2500 個，定位到 `handler.go:103` 與 `progress.go:82` |
| 週四 02:50 | 全部 pod 滾動重啟（緩解），排程每 12 小時自動重啟直到修正上線 |
| 週四 11:00 | 修正版 v2.14.1 上線（緩衝 channel + ctx 取消） |
| 週五 11:00 | 觀察 24 小時，`go_goroutines` 穩定在 40~60 |

**根因**
1. 結果 channel 無緩衝，handler 逾時後 sender goroutine 永遠卡在 send。
2. 進度回報 goroutine 的結束訊號只在成功路徑送出。

**為什麼沒被提早發現**
- 錯誤率和 latency 都正常（逾時被設計成「回空結果 + 200 OK」），只看紅綠燈的 dashboard 看不出來。
- 沒有 `go_goroutines` 的告警；記憶體告警門檻 85% 要 3 天才碰到。
- 測試只測了成功路徑；逾時路徑沒有測試，更沒有檢查 goroutine 數。
- Code review 時，`go func()` 的結束條件沒有被當成必看項目。

**行動項目**

| # | 項目 | 負責人 | 期限 | 類型 |
|---|------|--------|------|------|
| 1 | 修正 handler（緩衝 channel、下游吃 ctx、背景 goroutine 聽 ctx） | 推薦團隊 | 週四 | 修正 |
| 2 | 新增逾時路徑測試 + goroutine 前後比對（或導入 goleak） | 推薦團隊 | 下週一 | 偵測 |
| 3 | 新增告警：`deriv(go_goroutines[1h]) > 0` 持續 6 小時 | SRE | 下週三 | 偵測 |
| 4 | Code review checklist 加入「每個 go 語句都要說得出它什麼時候結束」 | 後端公會 | 下週五 | 預防 |
| 5 | 盤點其他服務的 `make(chan T)` + `select ... ctx.Done()` 組合 | 各團隊 | 兩週內 | 預防 |

### 空白範本

```markdown
**事件**：
**嚴重度**：　**撰寫人**：　**審閱**：

**摘要**（2~3 句：發生什麼、為什麼、影響多大）

**影響**（使用者、營收、資料；量化）

**時間軸**
| 時間 | 事件 |
|------|------|
|  | 開始（根因被引入） |
|  | 偵測（第一個告警 / 回報） |
|  | 緩解 |
|  | 修正上線 |
|  | 確認恢復 |

**根因**（技術上的直接原因；可用 5 Whys）

**為什麼沒被提早發現**（測試、監控、review 各漏在哪）

**行動項目**
| # | 項目 | 負責人 | 期限 | 類型（修正 / 偵測 / 預防） |
|---|------|--------|------|------|
```

> 事後檢討是 **blameless** 的：寫「流程哪裡沒擋住」，不寫「誰寫錯了」。

## 預防：怎麼讓它不再發生

**測試**

- 每個開 goroutine 的函式，至少測一次「呼叫端提早放棄」的路徑（逾時、取消、錯誤）。
- 測試前後比對 `runtime.NumGoroutine()`，給背景 goroutine 一點時間收尾（本課 `waitForGoroutines`）。這就是 [go.uber.org/goleak](https://github.com/uber-go/goleak) 的原理；正式專案可以在 `TestMain` 裡用 `goleak.VerifyTestMain(m)` 一次檢查整個 package。
- Go 1.25 起有 `testing/synctest`，可以在「假時間」的泡泡裡測含 `time.Sleep` / Ticker 的並行程式，並在泡泡結束時檢查是否有 goroutine 還卡著。

**監控告警**

```promql
# goroutine 數 6 小時內只增不減（斜率 > 0）
deriv(go_goroutines{job="recommend-api"}[1h]) > 0
# 或是跟一週前同一時間比，多了 3 倍
go_goroutines / go_goroutines offset 1w > 3
```

只看絕對值（例如 > 5000）會太晚；**看斜率**才能在第一天就抓到。

**Lint / 靜態檢查**

- `go vet` 的 `lostcancel` 會抓「`WithTimeout` / `WithCancel` 回傳的 cancel 沒呼叫」。
- golangci-lint 的 `contextcheck`（函式沒把 ctx 傳下去）、`noctx`（HTTP 請求沒帶 ctx）能抓到兇手 1 的一部分成因。
- 沒有 linter 能可靠地抓「goroutine 永遠不結束」——這要靠測試和 review。

**Code review checklist**

- [ ] 每個 `go` 語句：**它在什麼條件下結束？** 那個條件在所有 return 路徑上都會發生嗎？
- [ ] `make(chan T)` 無緩衝 + 呼叫端可能先走（`select` 裡有 `ctx.Done()` / `time.After`）→ 改成緩衝 1，或讓 sender 也 `select` 在 `ctx.Done()`
- [ ] 背景 goroutine 的結束訊號是綁在 `ctx`（`defer cancel()` 一定會跑）還是某條分支上？
- [ ] `time.NewTicker` 有沒有 `defer t.Stop()`？迴圈有沒有其他出口？
- [ ] 呼叫下游有沒有把 `ctx` 傳下去？

## 在部落格 / 搶票專案中的對應

**會出事的地方**

- **`ticket-system/internal/handler/ws_handler.go` 的 `HandleWebSocket`：讀取期限 + ping/pong 心跳**。每條 WebSocket 連線有一個讀取 goroutine，只在 `conn.ReadMessage()` 回錯誤時結束。客戶端沒正常關閉就消失（手機切飛航模式、NAT 逾時）時，連線會變成半開；如果沒有期限，這個 goroutine 會一直卡在 `ReadMessage`，`Hub.clients` 也一直留著這條連線。所以這裡用 gorilla/websocket 官方 chat 範例那套：`SetReadDeadline(pongWait)` + `SetPongHandler` 延長期限 + 另一個 goroutine 每 `pingPeriod` 用 `WriteControl` 送 ping；讀取迴圈結束時 `close(done)` 讓 ping goroutine 也跟著結束——注意**兩個** goroutine 都要有結束條件。
- **`ticket-system/internal/ws/hub.go` 的 `Broadcast`：每次寫入都有期限**。`Broadcast` 在 `writeMu` 鎖內逐一寫入每條連線；如果寫入沒有期限，一個很慢的客戶端就能讓它卡住，所有呼叫 `Broadcast` 的 goroutine（`worker/payment_worker.go` 的 `notifyOrderStatus`、`worker/stock_broadcaster.go`）跟著排隊等鎖，goroutine dump 會看到幾百個停在 `sync.(*Mutex).Lock`，很像洩漏。所以每次寫入前都 `SetWriteDeadline(writeWait)`，寫不出去就逾時、把那條連線踢掉。
- **`ticket-system/internal/mq/broker.go` 的 `Subscribe`**：只有加、沒有 `Unsubscribe`。現在只在啟動時由 worker 呼叫兩次，所以安全；但如果有人把它用在「每條 WebSocket 連線訂閱一次」，`subscribers` 會只增不減。

**寫對的範例（可以照抄）**

- `ticket-system/internal/worker/payment_worker.go`：每個 worker 都 `select` 在 `ctx.Done()` 和訊息 channel 上，並用 `sync.WaitGroup` + `Wait()` 確保關機時全部結束。
- `ticket-system/internal/idempotency/store.go` 的 `cleanupLoop`：`defer ticker.Stop()` + `case <-ctx.Done(): return`，正是本課 `watchProgressFixed` 的寫法。註解還特別說明為什麼用一個 goroutine 定期掃描、而不是每個 key 開一個 `time.AfterFunc`。
- `ticket-system/internal/grpc/payment/server.go` 的 `ProcessPayment` 用 `select { case <-time.After(...): case <-ctx.Done(): }`。舊版 Go 裡這會讓 timer 留到到期才回收；本 repo 是 Go 1.26（go.mod ≥ 1.23），沒被參考的 timer 會立即可回收，不算洩漏。

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|-------------------|----|
| 「卡住的工作」是什麼 | 一個永遠不 resolve 的 Promise + 它的 closure（不佔 thread） | 一條停住的 goroutine（佔 stack，最少 2 KB 起跳，抓著的變數也不能回收） |
| 逾時 | `Promise.race([work, timeout])`；輸的那個**繼續跑** | `select { case <-ch: case <-ctx.Done(): }`；輸的那個也繼續跑 |
| 讓下游一起停 | `fetch(url, { signal })`，`AbortController.abort()` | 把 `ctx` 傳下去，`cancel()` |
| 背景定時工作 | `setInterval` / `clearInterval` | `time.NewTicker` + goroutine + `ctx.Done()` / `t.Stop()` |
| 洩漏的警告 | `MaxListenersExceededWarning`（同一個 emitter 掛超過 10 個 listener） | **沒有內建警告**，要自己看 `go_goroutines` |
| 找出還活著的東西 | `process.getActiveResourcesInfo()`、`why-is-node-running`、`--inspect` heap snapshot | `/debug/pprof/goroutine?debug=1`、`kill -QUIT` |
| 測試偵測 | Jest `--detectOpenHandles` | `goleak`、或自己比對 `runtime.NumGoroutine()` |

```ts
// TS：Promise.race 逾時——fetch 沒帶 signal，輸了也照樣跑完；setInterval 只在成功時清掉
async function handle(id: number) {
  const timer = setInterval(() => progress++, 20);
  const work = fetch(`/recommend/${id}`);               // ❌ 沒傳 signal
  const timeout = new Promise((_, rej) => setTimeout(() => rej(new Error("timeout")), 45));
  const res = await Promise.race([work, timeout]);      // 逾時就 throw 出去
  clearInterval(timer);                                 // ❌ throw 時跑不到 → interval 永遠在
  return res;
}

// 修好：AbortSignal 一路傳下去，finally 一定清
async function handleFixed(id: number) {
  const signal = AbortSignal.timeout(45);
  const timer = setInterval(() => progress++, 20);
  try {
    return await fetch(`/recommend/${id}`, { signal });
  } finally {
    clearInterval(timer);
  }
}
```

```go
// Go：同樣的修法——ctx 一路傳下去，defer cancel() 一定會跑
func handleFixed(ctx context.Context, id int) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Millisecond)
	defer cancel()

	go watchProgressFixed(ctx) // 聽 ctx.Done()

	ch := make(chan []byte, 1) // 緩衝 1：沒人收也不會卡
	go func() {
		if body, err := fetchRecommendationCtx(ctx, id); err == nil {
			ch <- body
		}
	}()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
```

**心智轉換**：

- **Node 的「洩漏」多半是物件被抓著；Go 還多了一種：執行緒（goroutine）本身被卡住。** 一個 pending 的 Promise 不佔執行緒；一條卡住的 goroutine 有自己的 stack，而且 GC 永遠不會回收它。
- **`finally { clearInterval() }` ≈ `defer cancel()` + 聽 `ctx.Done()`**。Go 沒有 try/finally，`defer` 就是你的 finally；但要記得背景 goroutine 也得「聽到」這個取消。
- **無緩衝 channel 是「交到對方手上」，不是「放進信箱」**。Node 的 `resolve(value)` 呼叫了就算數，沒人 `await` 也不會卡；Go 的 `ch <- v` 在無緩衝時會一直等到有人收。
- **Node 有 `MaxListenersExceededWarning` 幫你喊一聲；Go 完全安靜**。所以 goroutine 數一定要上監控、上測試。

## 練習

1. 把 `handleLeaky` 只改成 `make(chan []byte, 1)`（其他不動），跑一次。goroutine 還會漲嗎？漲多少？剩下的是哪一種 stack？
2. 改 `downstreamLatency` 讓下游全部在 30ms 內回來，再跑有問題的版本。為什麼「看起來」沒有洩漏了？這對「為什麼週一到週三沒發現」有什麼啟發？
3. 用 `testing/synctest`（Go 1.25+）改寫 `TestFixedHandlerDoesNotLeak`，讓它不需要真的等 90ms。
4. 幫 `ticket-system/internal/handler/ws_handler.go` 的心跳機制寫一個測試：把 `pongWait` 改成可注入的參數，模擬客戶端不回 pong 就消失，驗證讀取 goroutine 和 ping goroutine 都會在期限內結束（用 `runtime.NumGoroutine` 前後比對）。
5. 照「空白範本」替練習 4 想像的事故寫一份 Postmortem。

## 下一課預告

**第四十八課：事故演練 — DB 連線池耗盡** — 錯誤率突然從 0% 跳到 100%，`sql.DB.Stats()` 顯示 `InUse == MaxOpenConnections`，可是 DB 本身一點都不忙。連線到底被誰借走沒還？
