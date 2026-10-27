# 第四十八課：事故演練 — DB 連線池耗盡

> **一句話總結**：DB 很閒、CPU 很閒，API 卻全部逾時——因為連線被借走沒還，`sql.DB.Stats()` 的 `InUse` 卡在上限、`WaitCount` 一直跳；先找出「誰沒還」，再處理慢查詢和 N+1。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🔴 資深工程師 | **必備**：看得懂 `sql.DB.Stats()`，知道 `rows.Close()`、`defer tx.Rollback()` 為什麼是反射動作 |
| ⚫ Staff / Principal | **核心能力**：用 Little's Law 算連線池大小，替團隊建好連線池監控與慢查詢流程 |

## 你會學到什麼？

- `sql.DB.Stats()` 每個欄位的意思：`OpenConnections`、`InUse`、`Idle`、`WaitCount`、`WaitDuration`
- 三種「借了連線不還」：`rows` 沒 `Close()`、transaction 沒 `Commit` / `Rollback`、N+1 查詢在迴圈裡**同時佔兩條**
- 為什麼「`QueryContext` + 會被取消的 ctx」能自動救回連線，而 `Query` / `Begin`（沒 ctx）不行
- 用 `EXPLAIN QUERY PLAN` 找全表掃描，加複合索引前後比較
- `SetMaxOpenConns` 怎麼設，以及「把連線池調大」為什麼治標不治本

## 執行方式

```bash
# 有問題的版本（事故現場）
go run ./tutorials/48-incident-db-pool

# 修好的版本
go run ./tutorials/48-incident-db-pool -fixed

# 開 pprof（localhost:6060），模擬跑完後保持開著，Ctrl+C 結束
go run ./tutorials/48-incident-db-pool -pprof

# 測試（驗證修好的版本連線都有歸還、查詢有用到索引）
go test ./tutorials/48-incident-db-pool
```

程式用 `glebarez/sqlite`（純 Go，不用裝 SQLite、不用 CGO）在系統暫存資料夾（`os.MkdirTemp`）建一個 200 個使用者、8 萬筆訂單的 DB，跑完就刪。

> 小提醒：有問題的版本結束時，被洩漏的連線還開著 DB 檔，Windows 上刪不掉暫存資料夾；下次執行時程式會先清掉上一次留下的（見 `cleanupOldTempDirs`）。

---

## 🚨 事故現場

搶購活動開始後 40 分鐘，告警一次來三個：

```
[PagerDuty] 🔴 FIRING  order-api  http_request_duration_seconds p99 > 300ms
[PagerDuty] 🔴 FIRING  order-api  5xx ratio > 50%
[PagerDuty] 🟢 OK      postgres-main  cpu < 20%, active queries: 6
```

**時間軸**

| 時間 | 事件 |
|------|------|
| 19:00 | 搶購活動開始，流量是平常的 3 倍 |
| 19:00 ~ 19:30 | p99 在 20ms 上下，一切正常 |
| 19:38 | p99 突然跳到 300ms（剛好等於 handler 的逾時），5xx 從 0% 直接衝到 95% |
| 19:40 | DBA 回報：「DB 很閒啊，CPU 15%，只有 6 個連線，而且那幾個連線**都是 idle in transaction**，沒有在跑查詢。」 |
| 19:42 | 有人提議：「把連線池從 6 調成 50 再重新部署？」 |

**監控圖**

```
p99 latency (ms)                                 db_pool  InUse / MaxOpen
400 ┤                         ╭──────────          6 ┤                         ╭──────────  ← 卡在上限
300 ┤                         │                    5 ┤                    ╭────╯
200 ┤                         │                    4 ┤              ╭─────╯
100 ┤                         │                    2 ┤        ╭─────╯
 20 ┼─────────────────────────╯                    1 ┤  ╭─────╯
    └─┬──────┬──────┬──────┬──────┬                0 ┼──╯
    19:00  19:10  19:20  19:30  19:40                 └─┬──────┬──────┬──────┬──────┬
                                                      19:00  19:10  19:20  19:30  19:40
                                                    （注意：這是「流量低谷時」的 InUse，
                                                      應該要是 0）
```

**使用者回報**

- 「訂單頁轉圈圈轉到逾時」
- 「優惠券頁面點了沒反應」
- 重新整理偶爾會成功一次，後來就完全打不開了

**DB 不忙、應用程式 CPU 不忙，請求卻全部在「等」。**

## 你的任務

1. 請求在等什麼？是等 DB 執行查詢，還是等「拿到一條連線」？用哪個數字證明？
2. 流量低谷、沒有請求在跑的時候，`InUse` 應該是多少？實際是多少？代表什麼？
3. 是哪幾段程式碼把連線借走沒還？各自是「怎麼」沒還的？
4. p99 在前三輪幾乎正常，為什麼會在第四輪**突然**崩掉，而不是慢慢變差？
5. 「把連線池調成 50」能解決嗎？它會讓事情變好、變壞、還是只是延後？
6. 訂單列表那條查詢本身快不快？怎麼證明？怎麼讓它變快？

## 調查工具

### 1. `sql.DB.Stats()`：連線池的儀表板

```go
st := db.Stats() // gorm 的話：sqlDB, _ := gormDB.DB(); sqlDB.Stats()
```

| 欄位 | 意思 | 事故時要看什麼 |
|------|------|--------------|
| `MaxOpenConnections` | `SetMaxOpenConns` 設的上限（0 = 無上限） | |
| `OpenConnections` | 目前開著的連線（使用中 + 閒置） | |
| `InUse` | 正被借走的連線 | **閒置時應該是 0**；長時間 `== MaxOpenConnections` 就是耗盡 |
| `Idle` | 在池子裡等人借的連線 | |
| `WaitCount` | **累計**有幾次「借不到、只好排隊」 | 增加的速度（每秒幾次） |
| `WaitDuration` | **累計**排隊總時間 | 增加的速度；除以 WaitCount = 平均每次等多久 |

本課程式每輪打 60 個請求，打完等 50ms 再量（這時應該沒有任何請求在跑）。實際輸出：

```
$ go run ./tutorials/48-incident-db-pool
=== 第 48 課：訂單 API 模擬（有問題的版本）===
users=200 orders=80000，MaxOpenConns=6，每輪 60 個請求（每 4ms 一個）

慢查詢檢查：SELECT id, amount FROM orders WHERE user_id = ? ORDER BY created_at DESC LIMIT 10
  EXPLAIN QUERY PLAN → SCAN orders | USE TEMP B-TREE FOR ORDER BY
  單次平均 2.97ms

輪次       Open  InUse   Idle  WaitCount WaitDuration     p50     p99     失敗
第1輪         3      1      2         29          1ms     3ms    20ms      0
第2輪         4      2      2         29          1ms     3ms     5ms      0
第3輪         6      4      2         29          1ms     3ms     5ms      0
第4輪         6      5      1         97      17.646s   300ms   400ms     57
第5輪         6      6      0        160      35.928s   300ms   400ms     59
第6輪         6      6      0        220       53.35s   300ms   401ms     60

總結（有問題的版本）：p99 20ms → 401ms，失敗 0 → 60 / 60，閒置時 InUse=6 / Max=6，累計 WaitCount=220
⚠️  沒有任何請求在跑，InUse 卻不是 0——有連線被借走沒還。
```

讀法：

- **閒置時 `InUse` 1 → 2 → 4 → 5 → 6**：每輪都有連線「消失」在某個地方，再也沒回到池子。
- 第 1 輪 `WaitCount` 已經是 29：就算還沒耗盡，也有請求在排隊——有什麼東西讓**一個請求同時需要不只一條連線**。
- 第 4 輪 `WaitDuration` 一輪暴增 17 秒、p50 = 300ms（= handler 逾時）：請求根本沒跑到 DB，全部卡在「借連線」。

線上服務要把這些數字畫在監控上。Prometheus 官方 client 已經內建（本 repo 已有 `prometheus/client_golang` 依賴）：

```go
import "github.com/prometheus/client_golang/prometheus/collectors"

prometheus.MustRegister(collectors.NewDBStatsCollector(sqlDB, "main"))
// 會匯出 go_sql_in_use_connections、go_sql_max_open_connections、
//        go_sql_wait_count_total、go_sql_wait_duration_seconds_total ...（label: db_name="main"）
```

### 2. pprof：誰在排隊？

```bash
go run ./tutorials/48-incident-db-pool -pprof
# 另開終端機
curl -s "http://localhost:6060/debug/pprof/goroutine?debug=1" | head -60
```

實際輸出（節錄）：

```
goroutine profile: total 11
2 @ 0x7ff6c06b9a8e 0x7ff6c0697965 ...
#	0x7ff6c0769a34	database/sql.(*DB).conn+0x414		.../src/database/sql/sql.go:1369
#	0x7ff6c076d32c	database/sql.(*DB).begin+0x2c		.../src/database/sql/sql.go:1891
#	0x7ff6c076d23d	database/sql.(*DB).BeginTx.func1+0x3d	.../src/database/sql/sql.go:1874
#	0x7ff6c076ab81	database/sql.(*DB).retry+0x41		.../src/database/sql/sql.go:1576
#	0x7ff6c076d18b	database/sql.(*DB).BeginTx+0x6b		.../src/database/sql/sql.go:1873
#	0x7ff6c0c682af	database/sql.(*DB).Begin+0x2f		.../src/database/sql/sql.go:1887
#	0x7ff6c0c6829a	main.checkCouponLeaky+0x1a		.../tutorials/48-incident-db-pool/main.go:182
#	0x7ff6c0c69078	main.(*service).handle+0x158		.../tutorials/48-incident-db-pool/main.go:304
...
1 @ 0x7ff6c06b9a8e 0x7ff6c0649fae 0x7ff6c0649af2 0x7ff6c076e649 0x7ff6c06c13c1
#	0x7ff6c076e648	database/sql.(*Tx).awaitDone+0x28	.../src/database/sql/sql.go:2212
```

讀法：

- `database/sql.(*DB).conn` = **正在排隊借連線**。這兩個 goroutine 是從 `db.Begin()`（沒有 ctx）進來的，所以**沒有逾時，會永遠等下去**——使用者早就放棄了，goroutine 還在。
- `(*Tx).awaitDone` = 有一個 transaction 開著還沒結束（每個 Tx 都有一條這樣的 goroutine 等它 Commit / Rollback / ctx 取消）。**這是一個「借走沒還」的證據。**
- 注意 pprof 只看得到「在等的人」和還開著的 Tx；**被 `rows` 佔走的連線沒有任何 goroutine 在它身上**——它就是靜靜地被遺忘了。要找它，得回頭讀程式碼。

### 3. `EXPLAIN QUERY PLAN`：查詢本身慢不慢

程式一開始就會印出訂單列表查詢的計畫。也可以自己對 SQLite 下：

```sql
EXPLAIN QUERY PLAN
SELECT id, amount FROM orders WHERE user_id = ? ORDER BY created_at DESC LIMIT 10;
```

| 看到 | 意思 |
|------|------|
| `SCAN orders` | 全表掃描：8 萬筆一筆一筆看 |
| `USE TEMP B-TREE FOR ORDER BY` | 找完還要另外排序 |
| `SEARCH orders USING INDEX ... (user_id=?)` | 用索引直接跳到該使用者的資料 |

PostgreSQL 對應的是 `EXPLAIN ANALYZE`（看 `Seq Scan` vs `Index Scan`），MySQL 是 `EXPLAIN`（看 `type: ALL` vs `ref`）。線上找慢查詢：PostgreSQL 開 `pg_stat_statements`、MySQL 開 slow query log。

## 提示

<details>
<summary>提示 1</summary>

搜尋 `main.go` 裡所有「借連線」的呼叫：`Query(`、`QueryContext(`、`QueryRow`、`Begin(`、`BeginTx(`。對每一個問：

- `rows` 有沒有 `Close()`？**提早 return 的路徑**也有嗎？（`rows.Next()` 讀到最後一筆會自動 close；只讀第一筆就走呢？）
- `tx` 在**每一條** return 路徑上都有 `Commit()` 或 `Rollback()` 嗎？

</details>

<details>
<summary>提示 2</summary>

只有 `Query` / `Begin` 那兩支舊 API 會洩漏，`listOrdersLeaky` 用 `QueryContext(ctx, ...)` 卻沒有——為什麼？

去讀 `database/sql` 的 `(*Rows).initContextClose`：如果 ctx 會被取消，`database/sql` 會開一條 goroutine 等 ctx 結束，然後**自動幫你 close rows**；`BeginTx(ctx)` 也會在 ctx 取消時自動 rollback。`db.Query` / `db.Begin` 用的是 `context.Background()`，永遠不會被取消，所以沒人幫你收。

</details>

<details>
<summary>提示 3</summary>

為什麼第 4 輪「突然」崩？看 `listOrdersLeaky`：外層 `rows` 還開著（佔一條），迴圈裡 `QueryRowContext` 又要借一條。**一個請求要同時拿到 2 條才能完成**。

當池子裡只剩 1 條可借時：每個請求都拿到外層那 1 條……然後等第 2 條，等到逾時。不是「慢一點」，而是**全部卡死**。這叫連線池的「自我死結」（pool starvation deadlock）。

</details>

## 根因與修正

<details>
<summary>看解答（先自己追過再打開）</summary>

### 根因

| # | 位置 | 問題 | 後果 |
|---|------|------|------|
| 1 | `latestOrderLeaky` | `db.Query` 只讀第一筆就 return，沒有 `rows.Close()` | 每次呼叫**永久**佔走一條連線 |
| 2 | `checkCouponLeaky` | `db.Begin()` 後「餘額不足」直接 return，沒有 `Rollback()` | 永久佔走一條連線（DB 端看到 `idle in transaction`） |
| 3 | `listOrdersLeaky` | N+1：外層 rows 開著，迴圈裡每筆再查一次 users | 一個請求同時要 2 條；剩 1 條可借時全部死結 |
| 4 | `listOrdersSQL` | `orders` 沒有 `(user_id, created_at)` 索引 | 每次全表掃描 + 排序，連線被佔得更久 |
| 5 | `configure` | `SetMaxOpenConns(6)` | 沒有餘裕，被 1~3 吃光得更快 |

前三個是**正確性 bug**（無論池子多大，遲早耗盡）；後兩個是**容量問題**（決定多快耗盡、耗盡前有多慢）。

### 修正

**1. 只要一筆：用 `QueryRowContext`**

```diff
-func latestOrderLeaky(db *sql.DB, userID int) (order, error) {
-	rows, err := db.Query(listOrdersSQL, userID)
-	if err != nil {
-		return order{}, err
-	}
-	var o order
-	if rows.Next() {
-		err := rows.Scan(&o.ID, &o.Amount)
-		return o, err
-	}
-	return o, rows.Err()
-}
+func latestOrderFixed(ctx context.Context, db *sql.DB, userID int) (order, error) {
+	var o order
+	err := db.QueryRowContext(ctx, listOrdersSQL, userID).Scan(&o.ID, &o.Amount)
+	if errors.Is(err, sql.ErrNoRows) {
+		return o, nil
+	}
+	return o, err
+}
```

`QueryRow(...).Scan(...)` 讀完第一筆就自動 close，不可能忘。真的需要 `Query` 時，**拿到 rows 的下一行就寫 `defer rows.Close()`**，並在迴圈後檢查 `rows.Err()`。

**2. Transaction：`BeginTx(ctx)` + `defer tx.Rollback()`**

```diff
-	tx, err := db.Begin()
+	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
 	if err != nil {
 		return 0, err
 	}
+	defer tx.Rollback() // Commit 成功後再 Rollback 是 no-op（回傳 sql.ErrTxDone，忽略即可）
```

用 gorm 的話，`db.Transaction(func(tx *gorm.DB) error { ... })` 會依 closure 的回傳值自動 Commit / Rollback（panic 也會 Rollback），是更不容易出錯的寫法。

**3. N+1 → 一次 JOIN**

```diff
-	rows, err := db.QueryContext(ctx, listOrdersSQL, userID)
-	...
-	for rows.Next() {
-		rows.Scan(&o.ID, &o.Amount)
-		db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, userID).Scan(&o.UserName)
-	}
+	rows, err := db.QueryContext(ctx, `
+		SELECT o.id, o.amount, u.name
+		FROM orders o JOIN users u ON u.id = o.user_id
+		WHERE o.user_id = ? ORDER BY o.created_at DESC LIMIT 10`, userID)
+	...
+	defer rows.Close()
+	for rows.Next() {
+		rows.Scan(&o.ID, &o.Amount, &o.UserName)
+	}
```

不方便 JOIN 時，另一種做法是「先把外層全部讀完、關掉 rows，再用 `WHERE id IN (...)` 一次查」——gorm 的 `Preload` 就是這樣做的。原則：**不要在 rows 還開著時借第二條連線**。

**4. 加複合索引**

```sql
CREATE INDEX idx_orders_user_created ON orders(user_id, created_at);
```

`WHERE user_id = ?` 用前半段、`ORDER BY created_at` 用後半段，連排序都省了：

```
修正前：SCAN orders | USE TEMP B-TREE FOR ORDER BY          單次平均 2.97ms
修正後：SEARCH orders USING INDEX idx_orders_user_created (user_id=?)   單次平均 0.11ms
```

**5. 連線池設定**

```go
db.SetMaxOpenConns(10)
db.SetMaxIdleConns(10)          // 預設只有 2：尖峰後會一直關連線、再開連線
db.SetConnMaxIdleTime(5 * time.Minute)
```

### 修好後

```
$ go run ./tutorials/48-incident-db-pool -fixed
=== 第 48 課：訂單 API 模擬（修好的版本 -fixed）===
users=200 orders=80000，MaxOpenConns=10，每輪 60 個請求（每 4ms 一個）

慢查詢檢查：SELECT id, amount FROM orders WHERE user_id = ? ORDER BY created_at DESC LIMIT 10
  EXPLAIN QUERY PLAN → SEARCH orders USING INDEX idx_orders_user_created (user_id=?)
  單次平均 0.11ms

輪次       Open  InUse   Idle  WaitCount WaitDuration     p50     p99     失敗
第1輪         1      0      1          0           0s     0ms     1ms      0
第2輪         1      0      1          0           0s     0ms     1ms      0
第3輪         1      0      1          0           0s     0ms     1ms      0
第4輪         1      0      1          0           0s     0ms     1ms      0
第5輪         1      0      1          0           0s     0ms     1ms      0
第6輪         1      0      1          0           0s     0ms     1ms      0

總結（修好的版本 -fixed）：p99 1ms → 1ms，失敗 0 → 0 / 60，閒置時 InUse=0 / Max=10，累計 WaitCount=0
✅ 流量結束後 InUse 回到 0，連線都有歸還。
```

注意 `Open` 只有 1：查詢快到幾乎不會同時有兩個請求在用連線。**查詢變快本身就是最有效的「加大連線池」。**

### 「把連線池調成 50」會怎樣？

只會**延後**。1、2 是永久洩漏：池子是 6 時 5 輪耗盡，是 50 時大約 40 輪耗盡——活動跑久一點還是會爆。而且在耗盡之前，50 條連線同時打全表掃描，DB 的 CPU 會先被打滿，從「應用程式在等」變成「DB 也在燒」。正確順序：**先止血（重啟 + 修洩漏），再調容量**。

### `SetMaxOpenConns` 怎麼估？

用 Little's Law：**需要的連線數 ≈ 每秒查詢數 × 每次查詢平均佔用時間**。

- 2000 QPS × 3ms（全表掃描）= 6 條 → 剛好被打滿，任何抖動都會排隊
- 2000 QPS × 0.1ms（有索引）= 0.2 條 → 1~2 條就夠
- 上限還要受 DB 端限制：PostgreSQL `max_connections`（預設 100）÷ Pod 數 ÷ 其他服務。10 個 Pod 每個開 50 條，就已經超過預設上限了。

</details>

## 事後檢討（Postmortem）

### 範例（已填寫）

> **事件**：搶購活動期間 order-api 大量逾時
> **嚴重度**：SEV-1（核心交易不可用 22 分鐘）
> **撰寫人**：on-call 工程師　**審閱**：訂單團隊 Tech Lead、DBA

**摘要**
兩支舊 API（最新訂單、優惠券）會在特定路徑上把 DB 連線借走不還。搶購流量讓這兩條路徑被大量觸發，40 分鐘內 6 條連線全部被佔走；同時訂單列表的 N+1 查詢需要同時 2 條連線，在只剩 1 條時全部死結，order-api 全面逾時。

**影響**
- 19:38 ~ 20:00 共 22 分鐘，訂單相關 API 約 95% 失敗
- 估計約 3,200 筆搶購未完成；客服進線 410 通

**時間軸**

| 時間 | 事件 |
|------|------|
| 三週前 | 優惠券 API 加入「餘額不足提早 return」，未補 Rollback（引入根因 2） |
| 19:00 | 搶購開始，流量 3 倍 |
| 19:38 | p99 = 300ms、5xx > 50% 告警 |
| 19:40 | DBA 回報 DB 閒置，6 條連線都是 `idle in transaction` |
| 19:45 | 否決「調大連線池」提案；滾動重啟 order-api（緩解，約 20 分鐘後會再次耗盡） |
| 19:52 | pprof 發現 goroutine 卡在 `database/sql.(*DB).conn`、`checkCoupon`；讀碼確認根因 1、2 |
| 20:00 | 緊急停用優惠券與最新訂單兩支 API（功能開關），錯誤率恢復正常 |
| 隔天 14:00 | 修正版上線（QueryRowContext、BeginTx + defer Rollback、JOIN、複合索引） |

**根因**
1. `latestOrder` 只讀第一筆 rows 就 return，沒有 Close。
2. `checkCoupon` 在提早 return 路徑沒有 Rollback。
3. 訂單列表 N+1，在外層 rows 開著時借第二條連線，形成連線池死結。
4. 訂單列表查詢缺少 `(user_id, created_at)` 索引，平時就佔用連線較久。

**為什麼沒被提早發現**
- 平常流量下，洩漏速度大約每天幾條；每天部署會重啟 Pod，剛好把洩漏「洗掉」。
- 沒有連線池監控（`go_sql_in_use_connections`），也沒有「閒置時 InUse > 0」的告警。
- 單元測試用 mock repository，從沒碰到真的 `*sql.DB`；整合測試沒有檢查 `Stats().InUse`。
- 負載測試只跑 5 分鐘，不夠讓洩漏累積。

**行動項目**

| # | 項目 | 負責人 | 期限 | 類型 |
|---|------|--------|------|------|
| 1 | 修正兩支 API 的 rows / tx 洩漏，N+1 改 JOIN，加複合索引 | 訂單團隊 | 隔天 | 修正 |
| 2 | 匯出 `collectors.NewDBStatsCollector`，告警：`go_sql_in_use_connections / go_sql_max_open_connections > 0.8` 持續 5 分鐘 | SRE | 一週 | 偵測 |
| 3 | 整合測試結束時檢查 `db.Stats().InUse == 0` | 訂單團隊 | 一週 | 偵測 |
| 4 | 啟用 golangci-lint 的 `rowserrcheck`、`sqlclosecheck` | 後端公會 | 兩週 | 預防 |
| 5 | 全面改用 `QueryContext` / `BeginTx(ctx)`，禁用無 ctx 的 `Query` / `Begin` | 後端公會 | 一個月 | 預防 |
| 6 | 負載測試延長到 60 分鐘並觀察連線池指標 | QA | 下次活動前 | 偵測 |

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

## 預防：怎麼讓它不再發生

**測試**

- 整合測試用真的 DB（本課用 SQLite 臨時檔；正式專案可用 testcontainers 起 PostgreSQL），**每個測試結束時檢查 `db.Stats().InUse == 0`**（本課 `waitInUseZero`）。
- 特別測「提早 return」的路徑：查無資料、餘額不足、驗證失敗。
- 對熱門查詢寫一個測試斷言 `EXPLAIN` 結果有用到索引（本課 `TestFixedQueryUsesIndex`），防止有人改了 SQL 或刪了索引。

**監控告警**

```promql
# 連線池使用率 > 80% 持續 5 分鐘
go_sql_in_use_connections / go_sql_max_open_connections > 0.8
# 每秒有請求在排隊借連線
rate(go_sql_wait_count_total[5m]) > 1
# 平均每次排隊等多久
rate(go_sql_wait_duration_seconds_total[5m]) / rate(go_sql_wait_count_total[5m])
```

DB 端：PostgreSQL 監控 `pg_stat_activity` 裡 `state = 'idle in transaction'` 的連線數，並設定 `idle_in_transaction_session_timeout` 讓 DB 主動切斷。

**Lint**

- golangci-lint：`sqlclosecheck`（rows / stmt 沒 Close）、`rowserrcheck`（沒檢查 `rows.Err()`）、`noctx`、`contextcheck`。

**Code review checklist**

- [ ] 每個 `Query` / `QueryContext` 下一行就是 `defer rows.Close()`，迴圈後有 `rows.Err()`
- [ ] 只要一筆用 `QueryRowContext`
- [ ] 每個 `BeginTx` 下一行就是 `defer tx.Rollback()`；或改用 gorm `db.Transaction(func...)`
- [ ] 所有 DB 呼叫都帶 request 的 `ctx`（gorm：`db.WithContext(ctx)`）
- [ ] 迴圈裡沒有 DB 查詢（N+1）；在 rows 開著時不借第二條連線
- [ ] 新增 / 修改的 `WHERE` + `ORDER BY` 有對應索引，附上 `EXPLAIN` 結果

## 在部落格 / 搶票專案中的對應

- **連線池上限從設定檔讀取**：`cmd/server/main.go` 和 `ticket-system/internal/di/providers.go` 的 `ProvideDB` 都會呼叫 `db.DB()`，依 `config.yaml` 的 `database.max_open_conns` / `max_idle_conns` / `conn_max_lifetime`（預設 10 / 10 / 30m）設定 `SetMaxOpenConns` / `SetMaxIdleConns` / `SetConnMaxLifetime`。Go 的預設值是**開啟數無上限、閒置只留 2 條**：用 PostgreSQL / MySQL 搶票時，尖峰會瞬間開出幾百條連線打爆 DB 的 `max_connections`，尖峰過後又立刻關到剩 2 條。目前還沒有匯出 `DBStats`，出事時看不到本課這張表（見練習 4）。
- **DB 呼叫都帶 ctx**：兩個專案的 Repository 介面方法第一個參數都是 `ctx context.Context`，`internal/repository/` 和 `ticket-system/internal/repository/` 的實作一律用 `r.db.WithContext(ctx)`，handler 傳下來的是 `c.Request.Context()`。所以本課提示 2 的「ctx 取消時自動收回連線」在專案中是生效的：客戶端斷線、request 的 ctx 被取消時，還在 `database/sql.(*DB).conn` 排隊借連線的請求會直接回傳 `context.Canceled`，執行中的查詢與 transaction 也會中止並把連線還回池子。要注意的是 ctx 只在「客戶端斷線」時取消，兩個專案都沒有替每個請求另設 deadline——想要「排隊超過幾秒就放棄」，得在 handler 或 middleware 再包一層 `context.WithTimeout`。反過來，搶票系統付款 Worker 的收尾（`TicketUsecase.CompletePayment`）刻意用 `context.WithoutCancel(ctx)` 加 5 秒逾時：付款結果已經確定，訂單狀態的更新不能因為關機訊號做到一半就放棄。
- **N+1 目前有被避開**：`internal/repository/article_repository.go` 的 `FindAll` 用 `Preload("User")`，gorm 會先查文章、再用一個 `WHERE id IN (...)` 查作者，是 2 次查詢而不是 N+1；`FindByID` 的 `Preload("Comments").Preload("Comments.User")` 也一樣。如果有人為了「只要部分欄位」拿掉 Preload、改在 usecase 迴圈裡逐筆查使用者，就會變成本課的 `listOrdersLeaky`。
- **慢查詢候選**：
  - `article_repository.go` 的 `FindAll`：`title LIKE ? OR content LIKE ?` 搭配 `%關鍵字%`，前後都有 `%` 的 LIKE 無法用一般 B-tree 索引，文章一多必定全表掃描（要做全文搜尋得用 SQLite FTS5 或 PostgreSQL `pg_trgm` / 全文索引）；`Order("created_at DESC")` 也沒有 `created_at` 索引。
  - `ticket-system/internal/repository/order_write_repository.go` 的 `HasActiveOrder` / `CancelPending`：條件是 `event_id = ? AND user_id = ? AND status ...`，搶票時每個請求都會跑一次。`domain/order.go` 用 gorm tag 建了 `idx_order_event_user_status (event_id, user_id, status)` 複合索引，`EXPLAIN QUERY PLAN` 會顯示 `SEARCH orders USING COVERING INDEX idx_order_event_user_status`——只靠 `event_id`、`user_id` 兩個單欄索引的話，還得逐筆過濾 `user_id` 和 `status`。
  - `order_read_repository.go` 的 `FindByEventID`：`WHERE orders.event_id = ? ORDER BY orders.created_at DESC`，一場活動幾萬筆訂單時會用 `event_id` 索引再額外排序；`(event_id, created_at)` 可以省掉排序。
- **寫對的範例**：`internal/repository/article_repository.go` 的 `Create` 用 `r.db.Transaction(func(tx *gorm.DB) error { ... })`，Commit / Rollback 由 gorm 依回傳值決定，不會有 `checkCouponLeaky` 那種忘記 Rollback 的問題。

## 對照 TypeScript

| 概念 | TypeScript / Node（`pg`） | Go（`database/sql`） |
|------|--------------------------|----------------------|
| 連線池物件 | `new Pool({ max: 10 })` | `*sql.DB` 本身就是池；`SetMaxOpenConns(10)` |
| 借 / 還連線 | `const client = await pool.connect()` / `client.release()` | 隱含在 `Query` / `rows.Close()`、`BeginTx` / `Commit` / `Rollback` |
| 只查一次 | `await pool.query(sql)`（自動借還） | `db.QueryContext` + `defer rows.Close()`，或 `QueryRowContext` |
| 忘了還 | 忘了 `client.release()` | 忘了 `rows.Close()` / 沒 `Commit` 也沒 `Rollback` |
| 池子狀態 | `pool.totalCount`、`idleCount`、`waitingCount` | `db.Stats()`：`OpenConnections`、`Idle`、`InUse`、`WaitCount`、`WaitDuration` |
| 借連線逾時 | `connectionTimeoutMillis` | 沒有獨立設定，由每次查詢帶的 `ctx` 決定 |
| Transaction 安全寫法 | `try { BEGIN … COMMIT } catch { ROLLBACK } finally { release() }` | `tx, _ := db.BeginTx(ctx, nil); defer tx.Rollback(); …; tx.Commit()` |
| ORM 的 N+1 解法 | Prisma `include`、TypeORM `relations` | gorm `Preload`、或手寫 JOIN |

```ts
// TS（pg）：手動借連線做 transaction —— release 一定要放 finally
async function checkCoupon(pool: Pool, userId: number) {
  const client = await pool.connect();
  try {
    await client.query("BEGIN");
    const { rows } = await client.query("SELECT balance FROM users WHERE id = $1", [userId]);
    if (rows[0].balance < 100) {
      await client.query("ROLLBACK");
      throw new Error("no coupon");
    }
    const r = await client.query("SELECT COUNT(*) FROM orders WHERE user_id = $1 AND amount > 4000", [userId]);
    await client.query("COMMIT");
    return Number(r.rows[0].count);
  } finally {
    client.release(); // ❗ 忘了這行 = 本課的 checkCouponLeaky
  }
}
```

```go
// Go：defer tx.Rollback() 涵蓋所有 return 路徑；連線在 Commit / Rollback 時自動還回池子
func checkCoupon(ctx context.Context, db *sql.DB, userID int) (int64, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var balance int64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM users WHERE id = ?`, userID).Scan(&balance); err != nil {
		return 0, err
	}
	if balance < 100 {
		return 0, errNoCoupon // defer 會 Rollback
	}
	var cnt int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE user_id = ? AND amount > 4000`, userID).Scan(&cnt); err != nil {
		return 0, err
	}
	return cnt, tx.Commit()
}
```

**心智轉換**：

- **Go 沒有 `release()` 這個字，但 `rows` 和 `tx` 就是「借著的連線」**。看到 `rows`、`tx` 就要想到「誰負責還」。
- **`defer` 寫在拿到資源的下一行**，取代 Node 的 `try/finally`。不要等到函式最後才 Close——中間任何 `return` 都會跳過它。
- **ctx 不只是逾時，也是 `database/sql` 的安全網**：`QueryContext` / `BeginTx` 在 ctx 取消時會自動收 rows、rollback。Node 的 `pg` 沒有這種機制，忘了 `release()` 就是永久洩漏。
- **Go 的連線池預設沒有上限**（`MaxOpenConns = 0`），`pg.Pool` 預設 `max: 10`。從 Node 搬過來的服務，第一件事就是把上限設上。

## 練習

1. 只把 `configure` 裡的 `SetMaxOpenConns(6)` 改成 `50`，其他不動，把 `rounds` 調大到 40 跑跑看。p99 和失敗數在第幾輪開始變差？
2. 只修 `latestOrderLeaky` 和 `checkCouponLeaky`（不加索引、不改 N+1），閒置時 InUse 還會上升嗎？第一輪的 `WaitCount` 呢？
3. 把 `latestOrderLeaky` 的 `db.Query` 改成 `db.QueryContext(ctx, ...)`（ctx 是 handler 那個會被 cancel 的），**不加** `rows.Close()`。連線還會洩漏嗎？為什麼？這樣算修好了嗎？
4. 用 `collectors.NewDBStatsCollector` 把 `ticket-system` 的 `DBStats` 掛到 `/metrics`，並設一條「`WaitCount` 每分鐘增加超過 N 就告警」的規則。
5. 對 `ticket-system` 的 `HasActiveOrder` 查詢跑 `EXPLAIN QUERY PLAN`，確認它用的是 `idx_order_event_user_status` 複合索引；再把那個索引的 tag 拿掉，比較只剩單欄索引時的查詢計畫。

## 下一課預告

**第四十九課：事故演練 — 記憶體一直漲** — 沒有 goroutine 洩漏、DB 也正常，可是 Pod 每隔幾天就被 OOMKill。GC 明明一直在跑，為什麼收不回來？我們要用 `gctrace` 和 heap profile 的 `inuse_space` / `alloc_space` 找出「只進不出」的地方。
