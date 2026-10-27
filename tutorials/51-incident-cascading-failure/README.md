# 第五十一課：事故演練 — 連鎖失敗與容量估算

> **一句話總結**：下游只是變慢，上游卻因為「沒逾時、重試沒退避也沒上限」把自己和整條呼叫鏈拖垮；修法是讓失敗**快速、有上限、可預期**，再用 Little's Law 和壓測算出你到底撐得住多少流量。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🔴 資深工程師 | **必備**：每個對外呼叫都有逾時、重試有退避與上限、知道什麼時候該快速失敗 |
| ⚫ Staff / Principal | **核心能力**：設計整條呼叫鏈的逾時預算與降級策略、用數字做容量規劃 |

## 你會學到什麼？

- 連鎖失敗的四個步驟：下游變慢 → 上游沒設逾時 → 重試風暴 → goroutine / 連線堆積 → 整串掛掉
- 修法組合：**逾時**（從使用者的 `ctx` 衍生）+ **指數退避 + jitter** + **重試預算** + **熔斷** + **bulkhead** + **load shedding**
- 為什麼修正版「成功率只有一半」反而是對的
- **Little's Law（L = λ × W）**：用三個數字估算需要多少併發、撐得住多少 RPS
- 自己寫一個**開放式（固定 RPS）**的小壓測器，量 p50 / p95 / p99 與錯誤率，找出拐點
- 用 k6 / vegeta 對真的服務做同樣的事（本課只給腳本，不需要安裝）
- 搶票系統的 gobreaker 設定、付款 Worker 的容量、WAL fsync 對吞吐量的影響

## 執行方式

```bash
go run ./tutorials/51-incident-cascading-failure           # 有問題的版本（約 6 秒結束）
go run ./tutorials/51-incident-cascading-failure -fixed    # 修好的版本
go run ./tutorials/51-incident-cascading-failure -pprof    # 跑完後保留 localhost:6060（Ctrl+C 結束）
go test ./tutorials/51-incident-cascading-failure          # 測試修好的版本（約 2 秒）
```

兩種模式都會把「修正版」和「錯誤版」各跑一次（先跑修正版，避免錯誤版留下的重試風暴干擾數字），只是詳細列出的那一個不同，最後都印對比總結。數字會因機器而略有不同。

---

## 🚨 事故現場

```
[PagerDuty] 🔴 CRITICAL  order-api   成功率 3%（5 分鐘平均）
[PagerDuty] 🔴 CRITICAL  order-api   goroutine 數 > 50,000
[PagerDuty] 🟡 WARNING   inventory   p99 latency 2.1s
[PagerDuty] 🔴 CRITICAL  order-api   Pod OOMKilled（3/6）
```

**值班紀錄**

| 時間 | 事件 |
|------|------|
| 20:00 | 限量球鞋開賣，order-api 流量從 300 RPS 升到 2,000 RPS（預期內，已擴容） |
| 20:02 | inventory 服務的 DB 開始出現慢查詢，p99 從 20ms 變成 400ms |
| 20:03 | inventory 開始回 503（排隊滿了）；order-api 錯誤率 15% |
| 20:04 | order-api 對 inventory 的請求量從 2,000 RPS 暴增到 **70,000 RPS** |
| 20:05 | order-api 的 goroutine 數從 2,000 一路往上，沒有要停的意思 |
| 20:07 | order-api 第一個 Pod OOMKilled，重啟後 40 秒又被 OOMKilled |
| 20:09 | 同一個 order-api 叢集上的「查詢訂單」「會員中心」也全部逾時 |
| 20:12 | DBA 把慢查詢殺掉，inventory 恢復——**但 order-api 沒有恢復** |

**監控面板**

```
order-api 成功率                     order-api → inventory 請求量（RPS）
100% ┤▇▇▇▇▇▅▂▁▁▁▁▁▁▁▁▁▁▁▁            70k ┤          ▄▆▇██████████
 50% ┤                                    │       ▂▅█
  0% ┤       ▁▁▁▁▁▁▁▁▁▁▁▁▁▁             2k ┤▁▁▁▁▁▁▂
     └──┬─────┬─────┬─────┬               └──┬─────┬─────┬─────┬
      20:00 20:04 20:08 20:12               20:00 20:04 20:08 20:12

order-api goroutine 數                 inventory p99 延遲
 50k ┤             ▄▆▇████              2s ┤      ▄▆██████▆▆▆▆▆▆
     │        ▂▄▆█▀                        │    ▄█
  2k ┤▁▁▁▁▁▂▄█                          20ms ┤▁▁▁▁
     └──┬─────┬─────┬─────┬               └──┬─────┬─────┬─────┬
      20:00 20:04 20:08 20:12               20:00 20:04 20:08 20:12
```

**奇怪的地方**

- inventory 只是**變慢**，沒有掛；但 order-api 對它的請求量是使用者流量的 35 倍。
- 使用者流量並沒有增加，order-api 的 goroutine 數卻一直漲，最後 OOM。
- inventory 恢復後，order-api 依然大量逾時。
- order-api 上跟 inventory 無關的 API 也一起掛了。

本課的 `main.go` 把這兩個服務縮小成「200 RPS、下游 10 個處理槽」的模擬，在你的電腦上重現同樣的症狀。

## 你的任務

1. 執行 `go run ./tutorials/51-incident-cascading-failure`，看錯誤版每一輪的數字，**先不要看程式碼**。
2. 回答：
   - 為什麼「下游呼叫/秒」會是使用者流量的幾十倍？
   - 為什麼 goroutine 和「下游連線」一直往上堆，而不是穩定在某個數字？
   - 下游每秒其實還能做完 100 個請求，為什麼成功率會掉到 0，而不是 50%？
3. 寫下你會怎麼修（至少三件事），再打開「根因與修正」對答案。
4. 用 Little's Law 算算看：下游 10 個處理槽、每個請求 100ms，最多撐多少 RPS？要撐住 200 RPS 需要幾個？

## 調查工具

### 1. 每一輪的指標（本課程式內建）

實際輸出（`go run ./tutorials/51-incident-cascading-failure`）：

```
使用者流量固定 200 RPS，每人最多等 300ms；下游庫存服務 10 個處理槽、最多排隊 30 人。
每輪 200ms，第 2 輪起下游變慢，第 8 輪恢復。

=== 1. ❌ 有問題的版本：沒逾時、沒退避、重試沒上限 ===
  輪次 下游狀態      送出  成功/秒  錯誤率  逾時   p50     p99   下游呼叫/秒  下游連線  goroutine
   1   正常 5ms       40     200      0%     0    5ms    5ms         200         0          1
   2   變慢 100ms     40     200      0%     0  200ms  252ms         200        30         61
   3   變慢 100ms     40       0    100%    40  300ms  300ms         785        50        101
   4   變慢 100ms     40       0    100%    40  300ms  304ms        7815        70        132
   5   變慢 100ms     40       0    100%    40  300ms  300ms       16135        90        150
   6   變慢 100ms     40      35     82%    33  300ms  300ms       25015       110        170
   7   變慢 100ms     40     200      0%     0  152ms  297ms       32485       130        191
   8   恢復 5ms       40     200      0%     0    5ms   90ms       10825         1          3
   9   恢復 5ms       40     200      0%     0    5ms    5ms         200         1          3
```

怎麼讀：

| 欄位 | 看什麼 |
|------|------|
| 錯誤率 / 逾時 | 第 3 輪起 100% 逾時：使用者等滿 300ms 都拿不到回應 |
| 下游呼叫/秒 | 使用者固定 200 RPS，下游卻收到 3 萬多 RPS——**重試風暴** |
| 下游連線 | 正在排隊或處理中的呼叫數，每輪 +20：**連線堆積** |
| goroutine | 每輪 +20～40，而且不會自己降：**goroutine 堆積** |
| 第 6～7 輪回升 | 第 8 輪下游恢復時，積壓被一口氣消化，讓「最後才進來、還沒等完」的請求撿到便宜。真實事故通常撐不到那時——OOM 先來 |

### 2. goroutine profile：堆在哪裡

```bash
go run ./tutorials/51-incident-cascading-failure -pprof
# 另開終端，在錯誤版執行期間（啟動後 2～4 秒）：
curl "http://localhost:6060/debug/pprof/goroutine?debug=1"
```

實際輸出（節錄）：

```
goroutine profile: total 106
51 @ 0x7ff618f5566e 0x7ff618f33b25 0x7ff61917f7ca 0x7ff618f5cf41
#	0x7ff61917f7c9	main.runIncident.func1+0x1e9	C:/work/.../tutorials/51-incident-cascading-failure/main.go:353

30 @ 0x7ff618f5566e 0x7ff618f33b25 0x7ff61917dff8 0x7ff61917e3b0 0x7ff61917fa0b 0x7ff618f5cf41
#	0x7ff61917dff7	main.(*downstream).Call+0x137	C:/work/.../tutorials/51-incident-cascading-failure/main.go:85
#	0x7ff61917e3af	main.(*buggyAPI).Handle+0x2f	C:/work/.../tutorials/51-incident-cascading-failure/main.go:124
#	0x7ff61917fa0a	main.runIncident.func1.1+0x2a	C:/work/.../tutorials/51-incident-cascading-failure/main.go:351

11 @ 0x7ff618f5566e 0x7ff618f59767 0x7ff61917e27e 0x7ff61917e3b0 0x7ff61917fa0b 0x7ff618f5cf41
#	0x7ff618f59766	time.Sleep+0x166		C:/Program Files/Go/src/runtime/time.go:363
#	0x7ff61917e27d	main.(*downstream).Call+0x3bd	C:/work/.../tutorials/51-incident-cascading-failure/main.go:82
```

- 51 個 goroutine 是**使用者那一端**在等回應（第 353 行的 `select`）。
- 30 個卡在 `downstream.Call` 的排隊（第 85 行），呼叫者是 `buggyAPI.Handle`——剛好是下游排隊上限 30。
- 11 個在 `time.Sleep`（第 82 行）：被下游 503 拒絕、正在「網路來回」，馬上又要重試。

### 3. 線上該看的指標

| 指標 | 為什麼 |
|------|------|
| 對下游的 **RPS ÷ 使用者 RPS** | 正常 ≈ 1；> 1.2 代表重試在放大流量 |
| 下游 p99 延遲 vs 你的逾時設定 | p99 接近逾時 → 大量請求會「逾時 + 重試」 |
| `go_goroutines`、in-flight 請求數 | 持續上升 = 有東西沒在結束 |
| 連線池使用率（`sql.DBStats.InUse`、`http.Transport` 連線數） | 滿了之後所有共用這個池的 API 都會一起慢 |
| 熔斷器狀態、shed 次數 | 修好之後，這兩個指標告訴你「保護機制正在發揮作用」 |

## 提示

<details><summary>提示 1</summary>

看 `buggyAPI.Handle` 的第一行：使用者的 `ctx` 去哪了？使用者等了 300ms 放棄之後，這個 goroutine 會停嗎？下游手上那些請求，有多少個的使用者早就走了？

</details>

<details><summary>提示 2</summary>

下游排隊滿了會回 503。錯誤版收到 503 之後做了什麼？兩次呼叫之間隔了多久？100 個 goroutine 同時這樣做，下游每秒會收到幾個請求？

</details>

<details><summary>提示 3</summary>

下游每秒做完 100 個，使用者每秒來 200 個。如果上游「不管怎樣都要做完每一個」，排隊的人會怎樣變化？如果上游只接 12 個、其他立刻拒絕，排隊的人又會怎樣？用 L = λ × W 想一想。

</details>

## 根因與修正

<details><summary>看解答（先自己追過再打開）</summary>

### 根因：三個錯誤疊在一起

```go
// ❌ 修正前
func (a *buggyAPI) Handle(_ context.Context) error {
	ctx := context.Background() // ① 使用者的 ctx 被丟掉，也沒有逾時
	for {                       // ③ 重試沒有上限
		err := a.down.Call(ctx)
		if err == nil {
			return nil
		}
		// ② 沒有退避：馬上再打一次
	}
}
```

1. **沒有逾時、沒有傳 ctx**：使用者 300ms 後就放棄了，handler goroutine 卻繼續等、繼續重試。下游 10 個處理槽處理的幾乎都是「已經沒人要的請求」——所以下游明明每秒還能做完 100 個，成功率卻是 0。
2. **沒有退避**：下游排隊滿了回 503，上游立刻再打。上百個 goroutine 同時這樣做，下游呼叫量變成使用者流量的 30～160 倍（重試風暴），連「回 503」本身都變成負擔。
3. **重試沒有上限**：每個請求都會活到成功為止，goroutine 和連線只增不減。真實服務裡，這就是 OOM 和連線池耗盡；同一個連線池的其他 API 也跟著掛——這就是「連鎖」。

### 修正：讓失敗快速、有上限、可預期

```go
// ✅ 修正後
func (a *fixedAPI) Handle(ctx context.Context) error {
	// bulkhead + load shedding：同時最多 12 個請求在呼叫下游，滿了立刻回 503
	select {
	case a.bulkhead <- struct{}{}:
		defer func() { <-a.bulkhead }()
	default:
		return errShed
	}

	a.budget.onRequest()
	const maxRetries = 2
	for attempt := 0; ; attempt++ {
		if !a.breaker.Allow() { // 熔斷中：直接失敗，不打下游
			return errBreakerOpen
		}
		// 每次呼叫 150ms 逾時，而且從使用者的 ctx 衍生：使用者走了就一起取消
		attemptCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		err := a.down.Call(attemptCtx)
		cancel()
		a.breaker.Record(err == nil)
		if err == nil {
			return nil
		}
		// 重試三道關卡：次數上限、使用者還在、重試預算還有
		if attempt >= maxRetries || ctx.Err() != nil || !a.budget.tryRetry() {
			return err
		}
		backoff := 20 * time.Millisecond << attempt                            // 指數退避：20ms、40ms
		sleep := time.Duration(rand.Int64N(int64(backoff))) + time.Millisecond // full jitter
		select {
		case <-time.After(sleep):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
```

| 機制 | 解決什麼 | 本課的設定 |
|------|------|------|
| 逾時（從 `ctx` 衍生） | 不為已經離開的使用者做白工；卡住的呼叫有上限 | 每次 150ms，使用者 300ms |
| 指數退避 + full jitter | 失敗後不要「大家同時」再衝一次 | 20ms、40ms，各自隨機 0～backoff |
| 重試上限 | 單一請求最多放大 3 倍 | 最多重試 2 次 |
| 重試預算 | 下游出事時，**整體**重試量不超過正常流量的一成 | 每個請求存 0.1 個 token，重試花 1 個 |
| 熔斷器 | 下游明顯掛了就別打，讓它喘口氣 | 連續失敗 5 次 → 開 100ms → 放 1 個探路 |
| bulkhead | 同時呼叫下游的數量有上限，不會吃光 goroutine / 連線 | 12 個（略大於下游的 10 個處理槽） |
| load shedding | 超過上限的請求**立刻**拒絕，讓使用者幾毫秒就知道結果 | bulkhead 滿了就回 503 |

修正後的實際輸出（`-fixed`）：

```
=== 1. ✅ 修好的版本：逾時 + 退避 + 重試預算 + 熔斷 + bulkhead + load shedding ===
  輪次 下游狀態      送出  成功/秒  錯誤率  逾時   p50     p99   下游呼叫/秒  下游連線  goroutine
   1   正常 5ms       40     200      0%     0    5ms    6ms         200         0          1
   2   變慢 100ms     40     110     45%     0  100ms  271ms         110        12         25
   3   變慢 100ms     40      85     57%     0    0ms  267ms         100        11         25
   4   變慢 100ms     40      90     55%     0    0ms  267ms         100        11         23
   5   變慢 100ms     40      95     52%     0    0ms  273ms         105        11         25
   6   變慢 100ms     40      80     60%     0    0ms  273ms          95        11         25
   7   變慢 100ms     40      90     55%     0    0ms  150ms         100        10         21
   8   恢復 5ms       40     195      2%     0    5ms   18ms         195         0          1
   9   恢復 5ms       40     200      0%     0    5ms    5ms         200         0          1
  被 load shedding 快速拒絕：131 次；熔斷器開啟：0 次

=== 2. 對比總結（第 2～5 輪：使用者整段等待都落在下游變慢期間）===
  • 成功率：          ❌   26%  → ✅   48%
  • p50 / p99 延遲：  ❌ 300ms / 300ms → ✅ 0ms / 270ms（被拒絕的人幾毫秒就拿到 503）
  • 下游呼叫 / 請求：  ❌  31.2 倍 → ✅  0.5 倍（重試放大倍數）
  • goroutine 高峰：   ❌   191   → ✅    25（整場事故期間）
```

注意幾件事：

- **成功率 ≈ 50% 是理論上限**：下游每秒只做得完 100 個，使用者來 200 個。修正版把下游的處理能力**全部**用在「還在等的使用者」身上。
- **p50 = 0ms** 是好事：一半的人被立刻拒絕，可以馬上重試別的路徑、看到「稍後再試」的頁面，而不是盯著轉圈 300ms。
- **熔斷器 0 次**：下游只是慢、沒有掛，bulkhead 已經擋住了大部分壓力，熔斷器沒必要跳。把 `phases` 裡的延遲改成 `250 * time.Millisecond`（超過 150ms 逾時）就會看到它開始跳。
- 下游恢復後第 8 輪立刻回到 98% 以上——沒有積壓要消化。

### 容量估算：Little's Law

**L = λ × W**：系統裡同時在處理的數量（L）= 每秒進來幾個（λ）× 每個待多久（W）。只要系統是穩定的（進來的和出去的一樣多），這條公式對任何排隊系統都成立。

| 情境 | 計算 | 結論 |
|------|------|------|
| 本課下游：10 個處理槽、每個 100ms | λ_max = L / W = 10 / 0.1 = **100 RPS** | 使用者來 200 RPS，一定有一半處理不了 |
| 要撐 200 RPS、每個 100ms | L = 200 × 0.1 = **20 個併發** | 下游要 20 個處理槽，或把延遲降回 50ms |
| 上游 bulkhead 該設多大 | 下游槽數 + 一點緩衝（本課 12） | 太大 → 在下游排隊；太小 → 浪費下游能力 |
| 錯誤版的 goroutine | 每秒多出 (200 − 100) 個永不結束的請求 | 每秒 +100，一路漲到 OOM |
| 搶票系統的付款 | 3 個 Worker、模擬延遲 100ms → λ = 3 / 0.1 = **30 筆/秒** | 搶票每秒超過 30 筆，付款佇列就會一直變長 |

### 小壓測器：找拐點

`main.go` 的 `loadTest` 是一個**開放式（open-loop）**壓測器：不管回應多慢，都照固定節奏送出請求。實際輸出：

```
=== 4. 小壓測器：固定 RPS 打本機服務（8 槽 × 10ms，理論上限 800 RPS）===
   RPS   送出   成功率    p50    p95    p99
   200     60   100.0%   10ms   10ms   12ms
   400    120   100.0%   10ms   10ms   10ms
   600    181   100.0%   10ms   10ms   11ms
   800    240   100.0%   15ms   20ms   21ms
  1000    300    91.0%   45ms   62ms   62ms
```

- 600 RPS（利用率 75%）以前，p99 幾乎等於服務時間 10ms。
- 800 RPS（利用率 100%）p99 翻倍：開始排隊了，但成功率還是 100%——**只看錯誤率的人會以為一切正常**。
- 1000 RPS 超過上限，p99 變 6 倍、9% 被拒絕。
- 拐點在 600～800 之間：**容量規劃要抓在利用率 70% 左右**，留給尖峰和變慢的下游。

為什麼一定要「開放式」？「等上一個回來才送下一個」的封閉式壓測，系統一變慢就自動送得更少，**永遠壓不出崩潰**（這叫 coordinated omission）。真實使用者不會因為你變慢就少來。

### 用 k6 / vegeta 做同樣的事（不必安裝，給你腳本）

**k6**（JavaScript 腳本，開放式用 `constant-arrival-rate` / `ramping-arrival-rate`）——對搶票系統逐步加壓：

```js
// load.js —— 執行：k6 run load.js（先在 ticket-system 目錄 go run ./cmd/server）
import http from 'k6/http';
import { check } from 'k6';

export const options = {
  scenarios: {
    grab: {
      executor: 'ramping-arrival-rate', // 開放式：固定「每秒幾個請求」，不是固定幾個使用者
      startRate: 50,
      timeUnit: '1s',
      preAllocatedVUs: 200,
      maxVUs: 2000,
      stages: [
        { target: 200, duration: '30s' },
        { target: 400, duration: '30s' },
        { target: 800, duration: '30s' },
      ],
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],   // 錯誤率 < 1%
    http_req_duration: ['p(99)<300'], // p99 < 300ms
  },
};

export default function () {
  // 每人每場限一筆，所以 user_id 要不重複
  const body = JSON.stringify({ event_id: 1, user_id: `u-${__VU}-${__ITER}`, quantity: 1 });
  const res = http.post('http://localhost:8080/api/v1/tickets/grab', body, {
    headers: { 'Content-Type': 'application/json' },
  });
  // 201 = 搶到；409 = 售罄或已搶過（apperror.HTTPStatus 把 ErrSoldOut、ErrConflict 都對應到 409）
  check(res, { '201 或 409': (r) => r.status === 201 || r.status === 409 });
}
```

**vegeta**（命令列，`-rate` 就是開放式）——掃描不同 RPS 找拐點：

```bash
for rate in 200 400 800 1600; do
  echo "GET http://localhost:8080/api/v1/events/1/stock" \
    | vegeta attack -rate=${rate}/s -duration=20s \
    | vegeta report -type=text | grep -E "Requests|Latencies|Success"
done
# Latencies 那一行依序是 min, mean, 50, 90, 95, 99, max——盯 99 那一欄
```

> 壓測前先手動 `curl` 一次確認服務正常；壓測本機服務時，壓測工具和服務搶同一台機器的 CPU，數字只能當相對參考。

</details>

## 事後檢討（Postmortem）

### 範例（已填好）

| 項目 | 內容 |
|------|------|
| **標題** | inventory 慢查詢引發 order-api 重試風暴與連鎖 OOM |
| **影響** | 20:03–20:31，下單成功率 < 5%；同叢集的查詢訂單、會員中心 API 逾時 9 分鐘 |
| **偵測** | 20:04 成功率告警；但「對下游 RPS 放大倍數」沒有告警，延誤判斷 |
| **根因** | order-api 呼叫 inventory 時沒有逾時、也沒有傳入請求的 ctx；收到 503 立即重試、無次數上限 |
| **觸發** | inventory 的慢查詢讓 p99 從 20ms 變成 400ms，排隊滿了開始回 503 |
| **為什麼 inventory 恢復後還沒好** | order-api 累積了數萬個重試中的 goroutine，持續把 inventory 打滿；Pod 反覆 OOM 重啟，重啟後又立刻被積壓的流量打掛 |
| **緩解** | 20:15 在閘道對 order-api 限流 30%；20:22 重啟 order-api；20:31 上線修正版 |
| **修正** | 每次呼叫 150ms 逾時並傳入 ctx；最多重試 2 次、指數退避 + jitter、重試預算 10%；bulkhead 64；熔斷器；滿載時回 503 |

**後續行動**

| 行動 | 負責人 | 期限 |
|------|------|------|
| 所有 `http.Client` / gRPC 呼叫必須有逾時（lint 規則：禁止 `http.DefaultClient`） | 後端 | 本週 |
| 告警：對下游 RPS ÷ 入口 RPS > 1.5 | SRE | 本週 |
| 每季用 k6 對 order-api 做 `ramping-arrival-rate` 壓測，記錄拐點 | SRE | 每季 |
| inventory 的慢查詢加索引並設 statement timeout | DBA | 兩週 |

### 空白範本

```markdown
## <事故標題>

- 影響範圍與時間：
- 如何被發現：
- 時間軸：
- 根因（技術）：
- 觸發條件：
- 為什麼沒有自動恢復：
- 緩解措施：
- 永久修正：
- 做得好的 / 可以更好的：
- 後續行動（行動 / 負責人 / 期限）：
```

## 預防

- **每個對外呼叫都要有逾時**，而且從請求的 `ctx` 衍生。`http.DefaultClient` 沒有逾時，不要用；`http.Server` 的 `WriteTimeout` 只會關連線，**不會**停止 handler goroutine。
- **逾時要有預算**：整條鏈的逾時應該由外往內遞減（閘道 3s → API 2s → 下游 500ms），內層比外層長就沒有意義。
- **重試三要素**：只重試「可重試」的錯誤（逾時、503；不要重試 400）、指數退避 + jitter、次數上限 + 重試預算。非冪等的寫入要搭配 idempotency key（第 40 課）。
- **限制併發**：bulkhead 用有容量的 channel 或 `golang.org/x/sync/semaphore`；不同下游用不同的 bulkhead，一個慢不會拖累全部。
- **快速失敗比慢慢失敗好**：滿了就回 503 + `Retry-After`，讓客戶端與負載平衡器有機會導到別處。
- **容量規劃要有數字**：用 Little's Law 估算，用開放式壓測驗證，盯 p99，抓利用率 70% 擴容。
- **把放大倍數變成告警**：對下游 RPS ÷ 入口 RPS、goroutine 數、連線池使用率。

## 在部落格 / 搶票專案中的對應

| 檔案 | 對應 |
|------|------|
| `ticket-system/pkg/circuitbreaker/breaker.go` | gobreaker 設定：連續失敗 `maxFailures` 次開啟、`Timeout` 後轉 Half-Open、Half-Open 放 `MaxRequests: 3` 個、Closed 狀態每 `Interval: 30s` 清一次計數 |
| `ticket-system/internal/di/providers.go` | `NewBreaker(..."payment-service", 5, 10*time.Second)`：連續 5 次失敗就熔斷 10 秒；付款服務模擬 `NewServer(0.2, 100*time.Millisecond)`（20% 失敗、延遲 100ms）；付款 Worker 數 `3` |
| `ticket-system/internal/worker/payment_worker.go` | 3 個 Worker 本身就是 **bulkhead**：同時最多 3 筆付款。用 Little's Law：λ = 3 / 0.1s = **30 筆/秒**。每次呼叫付款服務都用 `context.WithTimeout(ctx, paymentTimeout)`（3 秒）包起來：付款服務變慢時會變成逾時錯誤，熔斷器才看得到。付款服務把「閘道暫時不可用」回成 gRPC `Unavailable` 錯誤，計入熔斷；`Success: false` 只留給「卡片被拒」這類業務拒絕——服務本身是健康的，不該讓熔斷器跳 |
| `ticket-system/internal/mq/broker.go` | buffer 是 1000（`ProvideBroker`）。兩種發布方式：`Publish` 給「丟了也沒關係」的通知（剩餘票數廣播），滿了就丟；`TryPublish` 給「一定要有人處理」的待付款訂單，滿了回傳 `ErrQueueFull`。`GrabTicket` 的 Saga 拿到這個錯誤就補償（取消訂單、歸還庫存），使用者收到 **503**——這是在入口做 load shedding，而不是把訂單收下來再弄丟。搶票速率長時間 > 30 筆/秒時就會觸發 |
| `ticket-system/internal/wal/wal.go` | `persist` 每寫一行就 `Sync()`（fsync），而且是在 `w.mu` 裡做：所有搶票共用一把鎖排隊 fsync。每筆訂單 2 次（`GrabTicket` 寫 pending、`CompletePayment` 寫 committed / failed）。本課在這台機器量到 fsync 約 0.3～0.5ms → 單機上限約 1,100～1,600 筆/秒；雲端硬碟常見 1～10ms → 只剩 50～500 筆/秒。要更快就得 group commit（一次 fsync 多筆） |
| `ticket-system/internal/ws/hub.go` | `Broadcast` 對每條連線先 `SetWriteDeadline`（`writeWait` 5 秒）再寫：一個網路卡住的瀏覽器，不能拖住所有人的即時推播——這就是「每個對外 I/O 都要有逾時」 |
| `ticket-system/cmd/server/main.go` | `http.Server` 設了 `ReadHeaderTimeout` 5s、`ReadTimeout` 10s、`WriteTimeout` 15s、`IdleTimeout` 60s，慢速或惡意的客戶端不能把連線一直佔著；WebSocket 不受影響（gorilla/websocket 升級時會清掉這些期限，改由心跳管理） |
| `pkg/cache/cache.go`、`internal/handler/health_handler.go` | 部落格連 Redis 時用 `context.WithTimeout`（3s / 2s），Redis 掛了 readiness 仍回 ok（graceful degradation）——逾時 + 降級的正面例子 |
| `tutorials/39-circuit-breaker` | gobreaker v2 的完整用法、Retry + Backoff、Fallback |

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|------|------|
| 逾時 | `AbortSignal.timeout(ms)`；合併使用者取消：`AbortSignal.any([req.signal, AbortSignal.timeout(150)])` | `context.WithTimeout(ctx, 150*time.Millisecond)`，天生繼承上層取消 |
| 重試 + 退避 | `p-retry`（`retries`、`factor`、`minTimeout`、`randomize`） | 手寫迴圈、`cenkalti/backoff` |
| 熔斷 | `opossum`（自帶 `timeout`、`errorThresholdPercentage`、`resetTimeout`） | `sony/gobreaker`（沒有單次逾時，自己用 ctx 包） |
| 限制併發 | `p-limit`（只會排隊；要拒絕得自己看 `activeCount`） | 有容量的 channel、`x/sync/semaphore`（`TryAcquire` 可直接拒絕） |
| load shedding | `@fastify/under-pressure`（event loop lag / heap 超標就回 503） | 自己判斷 bulkhead / in-flight 數，回 503 |
| 堆積的指標 | event loop lag（`perf_hooks.monitorEventLoopDelay`）、pending Promise 數 | `runtime.NumGoroutine()`、in-flight 請求數 |
| 壓測 | k6、autocannon | k6、vegeta（Go 寫的）、自己寫 |

```ts
// TS：有逾時、有退避、有上限、有併發限制的呼叫
import pRetry from 'p-retry';
import pLimit from 'p-limit';

const limit = pLimit(12);

export async function handle(req: Request): Promise<Response> {
  if (limit.activeCount + limit.pendingCount >= 12) {
    return new Response('busy', { status: 503 }); // load shedding：不排隊
  }
  return limit(() =>
    pRetry(
      async () => {
        const signal = AbortSignal.any([req.signal, AbortSignal.timeout(150)]);
        const res = await fetch('http://inventory/stock', { signal });
        if (res.status === 503) throw new Error('下游過載'); // 讓 p-retry 重試
        return res;
      },
      { retries: 2, factor: 2, minTimeout: 20, randomize: true, signal: req.signal },
    ),
  );
}
```

```go
// Go：同一件事
func (a *fixedAPI) Handle(ctx context.Context) error {
	select {
	case a.bulkhead <- struct{}{}:
		defer func() { <-a.bulkhead }()
	default:
		return errShed // load shedding：不排隊
	}
	for attempt := 0; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		err := a.down.Call(attemptCtx)
		cancel()
		if err == nil || attempt >= 2 || ctx.Err() != nil {
			return err
		}
		backoff := 20 * time.Millisecond << attempt
		select {
		case <-time.After(time.Duration(rand.Int64N(int64(backoff)))):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
```

**心智轉換**：

- **Node 堆積的是 Promise 和 socket，Go 堆積的是 goroutine 和連線**——症狀不同，病因一樣：沒有逾時、取消沒傳下去。Go 的好處是 `ctx` 是慣例上的第一個參數，比 `signal` 更容易一路傳到底。
- **Node 的 event loop lag 在這種事故裡不一定會升高**（`await fetch` 不吃 CPU）；Go 的 goroutine 數則會直接反映堆積。兩邊都要盯「in-flight 數」和「對下游的放大倍數」。
- **`p-limit` 預設是排隊，Go 的有容量 channel 可以選擇排隊（阻塞送入）或拒絕（`select` + `default`）**——load shedding 要的是後者。
- **重試、熔斷、限流是架構問題，不是語言問題**：Node 和 Go 的參數意義一樣，換語言只是換寫法。

## 練習

1. 把 `phases` 的慢速延遲改成 `250 * time.Millisecond`，用 `-fixed` 觀察熔斷器開啟次數與成功率；解釋為什麼此時「全部快速失敗」是正確的。
2. 把 `fixedAPI` 的 bulkhead 從 12 改成 50，再改成 5，比較成功率與 p99。用 Little's Law 解釋最佳值為什麼在 10～12 附近。
3. 拿掉 full jitter（固定睡 `backoff`），在錯誤版和修正版之間做一個「有退避但沒 jitter」的版本，觀察下游呼叫/秒是否出現週期性的尖峰。
4. 為 `loadTest` 加上 `p99.9`，並把每個 RPS 階段跑 1 秒，看看拐點附近 p99.9 和 p99 的差距。
5. ticket-system 的付款 Worker 關機時，`ctx` 被取消造成的錯誤目前也會被 gobreaker 算成失敗。用 gobreaker 的 `IsExcluded` 讓 `context.Canceled` 不計入失敗，並寫一個測試驗證。

## 下一課預告

**第五十二課：Code Review 實戰** — 最後一課，9 個針對這個 repo 程式碼、「看起來很合理」的 PR，讓你練習在 bug 進到 main 之前就把它攔下來。
