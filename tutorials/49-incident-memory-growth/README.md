# 第四十九課：事故演練 — 記憶體一直漲

> **一句話總結**：GC 只回收「沒人參考」的東西；只進不出的 map、抓著大陣列的小切片、停不下來的 Ticker goroutine，都會讓 GC 跑再多次也收不回來——用 `gctrace` 看「GC 後還活著多少」，用 heap profile 的 `inuse_space` 找是誰抓著。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🔴 資深工程師 | **必備**：分得出「垃圾多（GC 壓力）」和「活著的東西多（洩漏）」，會用 heap profile 定位 |
| ⚫ Staff / Principal | **核心能力**：規定所有 in-process 快取都要有上限與淘汰策略，並在 review 中抓出 slice 共用底層陣列的陷阱 |

## 你會學到什麼？

- `runtime.ReadMemStats`：`HeapInuse`、`HeapObjects`、`NumGC` 怎麼讀；為什麼要「GC 之後」再量
- `GODEBUG=gctrace=1`：`12->12->11 MB` 三個數字的意思，以及「GC 後還活著的大小」一直變大代表什麼
- `GOMEMLIMIT` 下的症狀：GC 次數暴增、CPU 變高，記憶體卻還是降不下來
- heap profile 的 `inuse_space`（現在還佔著多少）vs `alloc_space`（累計配置過多少）
- 三個常見兇手：**無上限的 map 快取**、**從大 slice 切一小段卻抓著整塊底層陣列**、**沒停的 `time.Ticker` + goroutine**
- 用標準庫寫一個有上限的 LRU 快取

## 執行方式

```bash
# 有問題的版本（事故現場）
go run ./tutorials/49-incident-memory-growth

# 修好的版本
go run ./tutorials/49-incident-memory-growth -fixed

# 看每次 GC 的前後大小（輸出在 stderr）
GODEBUG=gctrace=1 go run ./tutorials/49-incident-memory-growth

# 開 pprof（localhost:6060），模擬跑完後保持開著，Ctrl+C 結束
go run ./tutorials/49-incident-memory-growth -pprof

# 測試（驗證修好的版本記憶體有上限）
go test ./tutorials/49-incident-memory-growth
```

> Windows PowerShell 設環境變數：`$env:GODEBUG="gctrace=1"; go run ./tutorials/49-incident-memory-growth`，用完 `Remove-Item Env:GODEBUG`。

---

## 🚨 事故現場

```
[PagerDuty] 🔴 FIRING  article-api  container_memory_working_set_bytes > 90% of limit
[Kubernetes] Pod article-api-5d8b-qk2 OOMKilled (exit code 137), restart count: 7
```

**時間軸**

| 時間 | 事件 |
|------|------|
| 兩週前 | 上線 v3.2：文章頁加上渲染快取、「最近上線使用者」功能、連線心跳 |
| 上週 | Pod 偶爾被 OOMKill，大家以為是流量尖峰，把 memory limit 從 512Mi 調到 1Gi |
| 這週一 | 行銷活動開始，文章網址帶上 `?utm_source=...&ts=...` 追蹤參數 |
| 這週三 | OOMKill 頻率變成每 6 小時一次；有人加了 `GOMEMLIMIT=900MiB`，結果 CPU 從 30% 升到 85%，p99 latency 變 3 倍，**記憶體還是一樣漲** |

**監控圖（過去 24 小時，單一 Pod）**

```
container memory (MiB)                                   go_gc_cycles_total 每分鐘
1024 ┤      ╱│      ╱│      ╱│      ╱│  ← limit         120 ┤                     ╭─╮ ╭─╮ ╭─
 768 ┤    ╱  │    ╱  │    ╱  │    ╱  │                   80 ┤                   ╭─╯ ╰─╯ ╰─╯
 512 ┤  ╱    │  ╱    │  ╱    │  ╱    │                   40 ┤                 ╭─╯
 256 ┤╱      │╱      │╱      │╱      │                    5 ┼─────────────────╯
     └───────┴───────┴───────┴───────┴──                    └──┬──────┬──────┬──────┬──
           OOM     OOM     OOM     OOM                       00:00  06:00  12:00  18:00
     （每次重啟後都是同樣的斜線往上爬）                          ↑ 加了 GOMEMLIMIT 之後
```

**其他觀察**

- goroutine 數也在漲，但比記憶體慢很多
- 流量是平常的 1.5 倍，但記憶體的成長跟流量**總量**成正比，跟**當下**的 QPS 無關
- 重啟後一切正常，幾小時後又開始

## 你的任務

1. 這些記憶體是「還沒來得及回收的垃圾」還是「還活著、收不掉的東西」？用哪個數字判斷？
2. 為什麼加了 `GOMEMLIMIT` 反而 CPU 變高、latency 變差？
3. 用 heap profile 找出：記憶體是在**哪個函式配置**的？那個函式本身有問題嗎？
4. 是誰「抓著」這些記憶體不放？（提示：配置的地方 ≠ 抓著的地方）
5. 快取筆數和 token 筆數都是幾千筆，每筆應該很小，為什麼總共會佔掉快 100 MB？
6. 修完要怎麼證明記憶體「有上限」？

## 調查工具

### 1. `runtime.ReadMemStats`：先 GC 再量

本課程式每輪結束後先呼叫 `runtime.GC()` 再讀 `MemStats`，這時剩下的 `HeapInuse` 幾乎都是**活著、收不掉的東西**。實際輸出：

```
$ go run ./tutorials/49-incident-memory-growth
=== 第 49 課：文章頁 API 模擬（有問題的版本）===
每輪 300 個請求（每個帶 32 KB payload），每輪結束連線全部斷開；每輪量測前先強制 GC

輪次        HeapInuse HeapObjects  NumGC  goroutine     快取筆數  token筆數
開始            1.0MB         655      1          1        0        0
第1輪          12.8MB        3443      4        301      300      300
第2輪          24.0MB        6110      6        601      600      600
第3輪          35.9MB        8857      7        901      900      900
第4輪          47.2MB       11544      8       1201     1200     1200
第5輪          58.9MB       14273      9       1501     1500     1500
第6輪          70.4MB       17057     10       1801     1800     1800
第7輪          82.0MB       19793     11       2101     2100     2100
第8輪          93.4MB       22461     12       2401     2400     2400

總結（有問題的版本）：GC 後 HeapInuse 1.0 → 93.4 MB（每輪約 +11.6 MB），goroutine 1 → 2401
⚠️  每輪都強制 GC 了，記憶體還是一路往上——這些不是垃圾，是有人還抓著。
```

讀法：

- **強制 GC 之後**還每輪 +11.6 MB → 不是垃圾，是洩漏。
- 每輪 300 個請求，快取 +300、token +300、goroutine +300 → **每個請求都留下東西**。
- 11.6 MB ÷ 300 ≈ 40 KB / 請求。快取每筆 4 KB、session 2 KB……那剩下的 30 多 KB 是誰？

> `NumGC` 這裡包含每輪手動呼叫的那一次。正式環境**不要**在熱路徑呼叫 `runtime.GC()`；這裡只是為了量得乾淨。

### 2. `GODEBUG=gctrace=1`：看「GC 後還活著多少」

```
$ GODEBUG=gctrace=1 go run ./tutorials/49-incident-memory-growth 2>&1 | grep '^gc '
gc 1 @0.003s 0%: 0.53+0+0 ms clock, 11+0/0/0+0 ms cpu, 1->1->0 MB, 4 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 2 @0.004s 3%: 0+1.0+0 ms clock, 0+1.0/4.0/0+0 ms cpu, 3->4->3 MB, 4 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 3 @0.006s 5%: 0+0.68+0 ms clock, 0+0.68/2.0/0+0 ms cpu, 6->6->5 MB, 6 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 4 @0.008s 8%: 0.52+0.52+0 ms clock, 11+0/0/0+0 ms cpu, 11->11->10 MB, 11 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 5 @0.280s 0%: 0+0+0 ms clock, 0+0/0/0+0 ms cpu, 12->12->11 MB, 21 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 6 @0.283s 0%: 0+0.64+0 ms clock, 0+0.64/1.2/0+0 ms cpu, 23->24->23 MB, 24 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 7 @0.555s 0%: 0+0+0 ms clock, 0+0/0/0+0 ms cpu, 23->23->23 MB, 46 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 8 @0.830s 0%: 0+0.52+0 ms clock, 0+0/2.6/0.52+0 ms cpu, 36->36->34 MB, 47 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 9 @1.105s 0%: 0+0.72+0 ms clock, 0+0/1.4/0+0 ms cpu, 47->47->46 MB, 70 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 10 @1.380s 0%: 0+0.71+0 ms clock, 0+0/2.8/0.71+0 ms cpu, 58->58->57 MB, 93 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 11 @1.655s 0%: 0+0.99+0 ms clock, 0+0/4.6/0.66+0 ms cpu, 70->70->69 MB, 116 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 12 @1.932s 0%: 0+1.0+0 ms clock, 0+0/3.2/1.1+0 ms cpu, 81->81->80 MB, 139 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 13 @2.206s 0%: 0+1.1+0 ms clock, 0+0/6.7/1.6+0 ms cpu, 92->92->92 MB, 162 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
```

重點只看 `A->B->C MB`：

| 數字 | 意思 |
|------|------|
| A | GC 開始時的 heap 大小 |
| B | GC 結束時的 heap 大小 |
| **C** | **GC 後仍然活著（被標記到）的大小** |

健康的服務，**C 會在一個範圍內上下跳**；這裡 C 是 0 → 3 → 5 → 10 → 11 → 23 → 34 → 46 → 57 → 69 → 80 → 92，**只漲不跌**——GC 有在做事，但能收的都收了，剩下的都還有人參考。`goal` 也跟著變大（Go 預設 `GOGC=100`：下次在 live heap 的 2 倍時 GC），所以記憶體上限會越來越高。

（行尾的 `(forced)` 是我們每輪手動呼叫的 `runtime.GC()`；第 44 課有 gctrace 每個欄位的完整說明。）

**為什麼加 `GOMEMLIMIT` 反而更糟？** 實測：

```
$ GOMEMLIMIT=60MiB go run ./tutorials/49-incident-memory-growth
...
第4輪          47.2MB       11622     16       1201     1200     1200
第5輪          58.8MB       14495     25       1501     1500     1500
第6輪          70.1MB       17163     34       1801     1800     1800
第7輪          81.7MB       19953     42       2101     2100     2100
第8輪          93.1MB       22608     47       2401     2400     2400
```

活著的 heap 超過 60 MiB 之後，GC 為了守住上限**拚命地跑**（NumGC 每輪 +9，不加 limit 時每輪 +1），但能收的東西本來就不多，記憶體照樣漲。`GOMEMLIMIT` 是軟上限，用來減少「垃圾」佔的空間；**對洩漏沒用，只會把記憶體問題變成 CPU 問題**。

### 3. heap profile：`inuse_space` vs `alloc_space`

```bash
go run ./tutorials/49-incident-memory-growth -pprof
# 另開終端機
go tool pprof -top -sample_index=inuse_space http://localhost:6060/debug/pprof/heap
go tool pprof -top -sample_index=alloc_space http://localhost:6060/debug/pprof/heap
```

有問題的版本，實際輸出（節錄）：

```
Type: inuse_space
Showing nodes accounting for 106.72MB, 98.61% of 108.23MB total
      flat  flat%   sum%        cum   cum%
   86.65MB 80.06% 80.06%    86.65MB 80.06%  main.newRequest
    8.53MB  7.88% 87.95%     8.53MB  7.88%  main.renderArticle (inline)
    8.03MB  7.42% 95.37%     8.03MB  7.42%  runtime.mallocgc
    3.51MB  3.24% 98.61%    12.54MB 11.59%  main.(*leakyServer).handle

Type: alloc_space
Showing nodes accounting for 107.75MB, 97.73% of 110.25MB total
      flat  flat%   sum%        cum   cum%
   86.65MB 78.59% 78.59%    86.65MB 78.59%  main.newRequest
    8.53MB  7.74% 86.33%     8.53MB  7.74%  main.renderArticle (inline)
    8.03MB  7.28% 93.62%     8.03MB  7.28%  runtime.mallocgc
    4.53MB  4.11% 97.73%    13.56MB 12.30%  main.(*leakyServer).handle
```

修好的版本：

```
Type: inuse_space
Showing nodes accounting for 6683.10kB, 100% of 6683.10kB total
      flat  flat%   sum%        cum   cum%
 5657.09kB 84.65% 84.65%  5657.09kB 84.65%  runtime.mallocgc
     514kB  7.69% 92.34%      514kB  7.69%  main.renderArticle (inline)
  512.02kB  7.66%   100%   512.02kB  7.66%  bytes.Clone (inline)

Type: alloc_space
Showing nodes accounting for 99.20MB, 97.54% of 101.71MB total
      flat  flat%   sum%        cum   cum%
   87.17MB 85.71% 85.71%    87.67MB 86.20%  main.newRequest
    6.01MB  5.91% 91.62%     8.01MB  7.88%  main.(*fixedServer).handle
```

| | 意思 | 什麼時候看 |
|---|------|-----------|
| `inuse_space` | **現在還活著**的記憶體，是在哪裡配置的 | 找洩漏、找「記憶體為什麼這麼高」 |
| `alloc_space` | 程式開始到現在**累計配置過**的記憶體（含已回收的） | 找 GC 壓力、找「哪裡配置太頻繁」 |

讀法：兩個版本的 `alloc_space` 幾乎一樣（約 100 MB，大部分是 `newRequest` 的 32 KB payload）——**配置量沒變**。差別在 `inuse_space`：有問題的版本 `newRequest` 配置的東西有 86 MB **還活著**，修好的版本幾乎全被回收。

> heap profile 告訴你的是「**在哪裡配置**」，不是「**誰抓著它**」。`newRequest` 本身沒問題——它配置的 body 本來應該請求結束就被回收。要回頭找「是誰把 body 的一部分存起來了」。heap profile 是取樣的（預設每 512 KB 取樣一次），數字是估計值。

其他常用：

```bash
go tool pprof -list 'leakyServer' http://localhost:6060/debug/pprof/heap   # 逐行顯示配置量
go tool pprof -http=:8080 http://localhost:6060/debug/pprof/heap           # 瀏覽器看火焰圖（需要 graphviz 才有 graph 頁）
# 比較兩個時間點：先存兩份，再用 -diff_base
curl -s http://localhost:6060/debug/pprof/heap > heap1.pb.gz   # 過一段時間再存 heap2.pb.gz
go tool pprof -top -diff_base heap1.pb.gz heap2.pb.gz
```

`-diff_base` 只顯示兩個時間點之間**增加**的部分，線上追洩漏最好用（`go tool pprof` 從 URL 抓的 profile 會另存一份在 `$HOME/pprof/`，用完可以刪）。

## 提示

<details>
<summary>提示 1</summary>

一共三個兇手。先從 `leakyServer` 的欄位看起：`pageCache` 和 `lastToken` 是兩個 map，找找看程式裡**有沒有任何地方會從它們刪東西**？

再看 `pageCache` 的 key 是什麼。同一篇文章被 1000 個人看，會產生幾個 key？

</details>

<details>
<summary>提示 2</summary>

`lastToken` 每筆只存 32 bytes，2400 筆應該不到 100 KB。可是 `inuse_space` 說 `newRequest` 配置的 86 MB 還活著。

`req.body[:tokenLen]` 產生的新 slice，`len` 是 32，`cap` 是多少？它指向的底層陣列有多大？GC 能只回收陣列的「後半段」嗎？

</details>

<details>
<summary>提示 3</summary>

goroutine 數也每輪 +300。看 `handle` 最後那段心跳：`for range t.C` 什麼時候會結束？

注意兩件事：(1) Go 1.23 之後，沒人參考的 Ticker 就算沒 `Stop` 也會被回收——但這裡有 goroutine 正在讀它；(2) `t.Stop()` **不會** close `t.C`，所以就算補上 Stop，`for range t.C` 也只會永遠卡住。

</details>

## 根因與修正

<details>
<summary>看解答（先自己追過再打開）</summary>

### 根因

| # | 兇手 | 每個請求留下 | 為什麼收不掉 |
|---|------|------------|------------|
| 1 | `pageCache` 無上限，而且 key 用完整網址（含 `?ts=...`） | 4 KB 頁面 | map 只進不出；每個網址都不同，快取命中率 0%，還一直長 |
| 2 | `lastToken[userID] = req.body[:32]` | **整個 32 KB 的 body** | 小 slice 跟原本的 body 共用同一個底層陣列，只要它活著，整塊 32 KB 都活著 |
| 3 | 心跳 goroutine `for range t.C` 沒有出口 | goroutine + Ticker + 2 KB session | goroutine 永遠不結束，它參考的東西都不能回收 |

算一下：32 KB + 4 KB + 2 KB + goroutine 相關 ≈ 40 KB / 請求，跟 MemStats 算出來的一致。**最大的兇手是 2，偏偏它的「筆數」最不起眼。**

### 修正

**1. 快取要有上限，key 要正規化**

```diff
 type fixedServer struct {
 	mu        sync.Mutex
-	pageCache map[string][]byte
+	pageCache *lruCache          // 上限 1000 筆，滿了淘汰最久沒用的
 	lastToken map[int][]byte
 }

 func (s *fixedServer) handle(ctx context.Context, req request) {
-	page, ok := s.pageCache[req.url]
+	key := cacheKey(req.url)     // "/articles/7?utm_source=line&ts=123" → "/articles/7"
+	page, ok := s.pageCache.Get(key)
```

本課的 `lruCache` 用 `map` + `container/list` 寫成，約 30 行。正式專案可以用 `hashicorp/golang-lru/v2`（支援 TTL 的 `expirable.LRU`）。修好後快取只剩 50 筆（只有 50 篇文章），命中率也上來了。

**2. 只要一小段，就複製出來**

```diff
-	s.lastToken[req.userID] = req.body[:tokenLen]
+	s.lastToken[req.userID] = bytes.Clone(req.body[:tokenLen])
```

`bytes.Clone`（或 `append([]byte(nil), b...)`）會配置一個只有 32 bytes 的新陣列，原本的 32 KB body 就能在請求結束後被回收。字串也一樣：`s[:10]` 會共用原字串的記憶體，要用 `strings.Clone`。

**3. 心跳 goroutine 要有出口，Ticker 要 Stop**

```diff
 	sess := make([]byte, sessionBufSize)
 	t := time.NewTicker(heartbeatEvery)
 	go func() {
-		for range t.C {
-			sess[0]++
-		}
+		defer t.Stop()
+		for {
+			select {
+			case <-ctx.Done():   // 連線斷了就結束
+				return
+			case <-t.C:
+				sess[0]++
+			}
+		}
 	}()
```

### 修好後

```
$ go run ./tutorials/49-incident-memory-growth -fixed
=== 第 49 課：文章頁 API 模擬（修好的版本 -fixed）===
每輪 300 個請求（每個帶 32 KB payload），每輪結束連線全部斷開；每輪量測前先強制 GC

輪次        HeapInuse HeapObjects  NumGC  goroutine     快取筆數  token筆數
開始            0.9MB         653      1          1        0        0
第1輪           2.1MB        2148      7          1       50      300
第2輪           2.6MB        3049     11          1       50      600
第3輪           2.4MB        3137     14          1       50      900
第4輪           2.8MB        4037     17          1       50     1200
第5輪           2.8MB        4737     20          1       50     1500
第6輪           2.5MB        4808     23          1       50     1800
第7輪           3.0MB        5548     26          1       50     2100
第8輪           2.7MB        5640     29          1       50     2400

總結（修好的版本 -fixed）：GC 後 HeapInuse 0.9 → 2.7 MB（每輪約 +0.2 MB），goroutine 1 → 1
✅ GC 後的 heap 停在固定範圍，沒有一直漲。
```

注意 `NumGC` 反而比有問題的版本**多**：因為記憶體真的被回收了，heap 一直很小，GC 的觸發門檻也小，所以跑得比較頻繁（每次都很快）。**GC 次數多不一定是壞事；GC 後的 live heap 一直漲才是。**

`token筆數` 還是每輪 +300：每個 token 現在只有 32 bytes，短期內沒問題，但「每個使用者一筆、永遠不刪」本質上還是無上限——練習 3 會處理它。

</details>

## 事後檢討（Postmortem）

### 範例（已填寫）

> **事件**：article-api 反覆 OOMKill
> **嚴重度**：SEV-2（間歇性 5xx，持續兩週）
> **撰寫人**：on-call 工程師　**審閱**：內容平台 Tech Lead

**摘要**
v3.2 加入的三個功能各自有「只進不出」的記憶體：網址為 key 的無上限渲染快取、從請求 body 切出來的 token（抓著整個 32 KB body）、沒有結束條件的心跳 goroutine。行銷活動的追蹤參數讓快取 key 爆增，洩漏速度加快到每 6 小時 OOM 一次。

**影響**
- 兩週內共 41 次 OOMKill；每次重啟期間約 30 秒，該 Pod 上的請求 5xx
- 加上 `GOMEMLIMIT` 後的 3 小時內，CPU 85%、p99 latency 3 倍

**時間軸**

| 時間 | 事件 |
|------|------|
| D-14 | v3.2 上線（引入根因） |
| D-7 | 第一次 OOMKill，判斷為流量尖峰，memory limit 512Mi → 1Gi（未找根因） |
| D-2 | 行銷活動開始，網址帶追蹤參數，OOM 頻率上升 |
| D-0 09:00 | 加 `GOMEMLIMIT=900MiB`，CPU 升高、latency 變差 |
| D-0 12:00 | 撤掉 `GOMEMLIMIT`；抓兩份間隔 1 小時的 heap profile 做 `-diff_base` |
| D-0 13:30 | 定位三個根因 |
| D-0 17:00 | 修正版上線（LRU + key 正規化、`bytes.Clone`、心跳聽 ctx） |
| D+1 17:00 | 觀察 24 小時，GC 後 live heap 穩定在 180 MB 上下 |

**根因**
1. 渲染快取用 `map` 無上限，且 key 含追蹤參數。
2. `lastToken` 存的是 `body[:32]`，與 32 KB body 共用底層陣列。
3. 心跳 goroutine 用 `for range t.C`，沒有任何結束條件。

**為什麼沒被提早發現**
- 第一次 OOM 時直接調大 limit，把訊號「靜音」了。
- 監控只有 container 記憶體，沒有 `go_memstats_heap_inuse_bytes` 或 GC 後 live heap 的趨勢圖。
- 快取的 code review 只看了「命中時回傳正確」，沒人問「什麼時候刪」。
- slice 共用底層陣列的陷阱沒有 linter 能抓。

**行動項目**

| # | 項目 | 負責人 | 期限 | 類型 |
|---|------|--------|------|------|
| 1 | 三個根因修正 | 內容平台 | D-0 | 修正 |
| 2 | 告警：`go_memstats_heap_inuse_bytes` 24 小時斜率 > 0（每天 GC 後低點持續上升） | SRE | 一週 | 偵測 |
| 3 | 開啟持續性 profiling（例如 Pyroscope / Grafana Profiles），保留 7 天 heap profile 以便比對 | SRE | 一個月 | 偵測 |
| 4 | 規範：in-process 快取一律用有上限的 LRU / TTL 套件，禁止裸 `map` 當快取 | 後端公會 | 兩週 | 預防 |
| 5 | Runbook：OOMKill 的第一步是抓 heap profile，**不是**調大 limit | SRE | 一週 | 流程 |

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

- 有上限的結構，就測它的上限：塞 10 倍容量的資料，`Len()` 不能超過上限（本課 `TestLRUHasUpperBound`）。
- 會「存一小段」的地方，測 `cap()` 而不只測 `len()`（本課 `TestFixedTokenDoesNotPinBody`）。
- 跑多輪後 GC，比較 `HeapInuse` 的成長（本課 `TestFixedServerMemoryIsBounded`），容忍值要寬鬆，避免測試不穩定。
- 用 `go test -bench . -benchmem` 盯住每次操作的配置量。

**監控告警**

```promql
# GC 後的 heap 一天比一天高（用每天的最低點近似 GC 後 live heap）
min_over_time(go_memstats_heap_inuse_bytes[1h]) > min_over_time(go_memstats_heap_inuse_bytes[1h] offset 1d) * 1.5
# goroutine 數也一起看（兇手 3）
deriv(go_goroutines[1h]) > 0
```

**Lint / 工具**

- 沒有 linter 能可靠抓到「slice 抓著大陣列」或「map 只進不出」，這兩個要靠 review。
- `go vet` 的 `lostcancel` 能抓「cancel 沒呼叫」，間接防止兇手 3 類的 goroutine 沒有出口。
- 持續性 profiling（continuous profiling）讓你在 OOM 之後還能回頭看「當時」的 heap profile。

**Code review checklist**

- [ ] 每個 `map` / slice 當快取或索引用時：**什麼時候刪？最多幾筆？** 說不出來就要換成 LRU / TTL
- [ ] 快取的 key 有沒有包含使用者可控、每次都不同的東西（query string、時間戳、request ID）？
- [ ] 從大 `[]byte` / `string` 切一小段**存起來**（放進 map、struct、全域變數）時，有沒有 `bytes.Clone` / `strings.Clone`？
- [ ] `time.NewTicker` 有沒有 `defer t.Stop()`？讀 `t.C` 的迴圈有沒有 `ctx.Done()` 出口？
- [ ] OOM 時第一個動作是抓 profile，不是調大 limit

## 在部落格 / 搶票專案中的對應

- **`ticket-system/internal/wal/wal.go`：記憶體只留 pending，檔案定期壓縮**。每次搶票都會寫一筆 WAL，如果完成的記錄一直留著，搶票一場 100 萬次請求就會有 100 萬筆 Entry 留在 heap 裡，檔案也只會變大。所以 `finish`（`Commit` / `Fail`）完成後就把記錄從記憶體移除；檔案在 `Open` 時、以及行數遠多於 pending 數時做 **compaction**：寫暫存檔 → fsync → rename 蓋過舊檔，像資料庫的 checkpoint。
- **`ticket-system/internal/idempotency/store.go` + `internal/usecase/ticket_usecase.go`：佔位有明確的刪除時機**。「每人每場限一筆」用 `TryMark(userKey, 0)` 佔位（ttl 為 0 代表不會自動過期），所以 `CompletePayment` 不論付款成功或失敗都會 `Unmark`：佔位只需要擋住「付款還沒結束」那段時間，之後由 DB 的 `HasActiveOrder` 擋住重搶。記憶體裡的 key 要先想好「什麼時候刪」，不能只想「什麼時候加」——否則人數、場次一多，就是本課的兇手 1。
- **`ticket-system/internal/mq/broker.go`：`subscribers` 只有 `Subscribe` 沒有 `Unsubscribe`**。目前只在啟動時呼叫，安全；若改成每條連線訂閱一次，每個 channel（含 `bufferSize` 格的緩衝）都會留在 map 裡。
- **寫對的範例**：
  - `ticket-system/internal/idempotency/store.go` 的 `cleanupLoop`：`time.NewTicker` + `defer ticker.Stop()` + `ctx.Done()` 出口，正是兇手 3 的正確寫法；`MarkWithTTL` 的註解也說明了為什麼不替每個 key 開一個 `time.AfterFunc`。
  - `internal/repository/article_cache_repository.go`：文章快取放在 Redis，`Set` 一律帶 `articleCacheTTL`（5 分鐘），`Update` / `Delete` 時主動刪 key；記憶體上限由 Redis 的 `maxmemory` 管，不會長在 Go process 的 heap 裡。

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|-------------------|----|
| 看記憶體 | `process.memoryUsage()`（`rss`、`heapUsed`、`external`、`arrayBuffers`） | `runtime.ReadMemStats`（`HeapInuse`、`HeapObjects`、`NumGC`…） |
| 手動 GC | `node --expose-gc` 後 `global.gc()` | `runtime.GC()`，不需旗標 |
| GC 日誌 | `node --trace-gc` | `GODEBUG=gctrace=1` |
| 記憶體上限 | `--max-old-space-size=900`（硬上限，超過就 crash） | `GOMEMLIMIT=900MiB`（軟上限，超過就更積極 GC） |
| heap 分析 | `--inspect` + Chrome DevTools heap snapshot（看 retainers 誰抓著誰） | `pprof` heap profile（看在哪裡配置；`inuse_space` / `alloc_space`） |
| 無上限快取 | `new Map()` 只 set 不 delete | `map[K]V` 只寫不 delete |
| 有上限快取 | `lru-cache` 套件 | `hashicorp/golang-lru`，或 `map` + `container/list` 手寫 |
| 切片共用記憶體 | `buf.subarray(0, 32)` 共用底層 `ArrayBuffer` | `b[:32]` 共用底層陣列；要獨立用 `bytes.Clone` |
| 定時器洩漏 | `setInterval` 沒 `clearInterval` | Ticker 的 goroutine 沒出口（Go 1.23+ 沒人參考的 Ticker 會被回收） |

```ts
// TS：同樣三個兇手
const pageCache = new Map<string, Buffer>();           // ❌ 只 set 不 delete
const lastToken = new Map<number, Buffer>();

function handle(req: { url: string; userId: number; body: Buffer }) {
  if (!pageCache.has(req.url)) pageCache.set(req.url, render(req.url));
  lastToken.set(req.userId, req.body.subarray(0, 32));  // ❌ 抓著整個 body 的 ArrayBuffer
  const sess = Buffer.alloc(2048);
  setInterval(() => sess[0]++, 100);                    // ❌ 沒有 clearInterval
}

// 修好
import { LRUCache } from "lru-cache";
const cache = new LRUCache<string, Buffer>({ max: 1000 });
lastToken.set(req.userId, Buffer.from(req.body.subarray(0, 32)));   // Buffer.from(buffer) 會複製
const timer = setInterval(() => sess[0]++, 100);
signal.addEventListener("abort", () => clearInterval(timer));
```

```go
// Go：對應的修法
s.pageCache.Put(cacheKey(req.url), page)                        // 有上限的 LRU + 正規化 key
s.lastToken[req.userID] = bytes.Clone(req.body[:tokenLen])      // 複製出獨立的小陣列

t := time.NewTicker(heartbeatEvery)
go func() {
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sess[0]++
		}
	}
}()
```

**心智轉換**：

- **兩邊的 GC 都只回收「沒人參考」的東西**。Node 的 heap snapshot 直接告訴你「誰抓著它」（retainers）；Go 的 heap profile 告訴你「在哪裡配置」，誰抓著要自己推理——所以 Go 更需要好好讀程式碼。
- **`subarray` / `b[:n]` 的陷阱兩邊一模一樣**。但 Go 的 `string` 切片也會共用記憶體（`s[:10]`），Node 的字串切片在 V8 內部也可能是 sliced string 抓著原字串——兩邊都要用「複製」來切斷。
- **`--max-old-space-size` 是硬上限，`GOMEMLIMIT` 是軟上限**。Node 碰到上限直接 crash；Go 會先用 GC 硬撐（CPU 飆高），最後還是被 container 的 OOMKill 收掉。兩個都不能取代修洩漏。
- **Go 的「定時器洩漏」其實是 goroutine 洩漏**。Go 1.23 起 Ticker / Timer 本身沒人參考就會被回收；真正留下來的是那條讀 `t.C` 的 goroutine（第 47 課）。

## 練習

1. 只修兇手 2（`bytes.Clone`），其他不動。GC 後 HeapInuse 每輪還漲多少？跟你算的「每請求 4 KB + 2 KB + goroutine」吻合嗎？
2. 在 `-pprof` 模式下，分別在第 3 輪和第 8 輪結束時各抓一份 heap profile，用 `go tool pprof -top -diff_base` 比較。（提示：可以把 `rounds` 調大、或在兩次 curl 之間等待）
3. 幫 `lastToken` 也加上上限：每個使用者最後上線超過 30 分鐘就刪掉。用 `time.NewTicker` 寫一個清理 goroutine，並確保它在 `ctx` 取消時結束。
4. 幫 `ticket-system/internal/wal/wal.go` 設計 compaction：什麼時候觸發？怎麼保證 compaction 期間崩潰不會遺失 pending 記錄？
5. 用 `GOMEMLIMIT=60MiB` 分別跑有問題和修好的版本，比較 `NumGC` 的變化，解釋為什麼修好的版本幾乎不受影響。

## 下一課預告

**第五十課：事故演練 — 死鎖** — CPU 0%、記憶體平穩、goroutine 數不變，可是服務完全不回應。goroutine dump 裡一堆 `sync.Mutex.Lock`——兩把鎖、兩個方向，誰在等誰？
