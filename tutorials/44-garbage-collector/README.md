# 第四十四課：垃圾回收器（Garbage Collector）

> **一句話總結**：Go 的 GC 是「邊跑邊掃」的並行三色標記清除，只在開頭和結尾停頓很短的時間；你能調的旋鈕只有兩個——`GOGC`（用空間換 CPU）和 `GOMEMLIMIT`（記憶體上限）——而最有效的優化永遠是「少製造垃圾」。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | 知道 Go 有 GC、什麼是 heap、`ReadMemStats` 能看什麼 |
| 🔴 資深工程師 | **必備**：讀得懂 `gctrace`、會設定 `GOGC` / `GOMEMLIMIT`、知道延遲抖動跟 GC 的關係 |
| 🏢 SRE/效能工程師 | 容器記憶體限制 vs `GOMEMLIMIT`、OOM 排查、GC CPU 佔比監控 |

## 你會學到什麼？

- 三色標記清除（tri-color mark & sweep）的運作方式
- 為什麼 GC 可以跟程式「並行」，write barrier 在做什麼
- STW（Stop The World）停頓發生在哪兩個時間點
- `GOGC`、`GOMEMLIMIT` 的意義與調整時機
- `GODEBUG=gctrace=1` 每一個欄位怎麼讀
- `runtime.ReadMemStats`、`runtime/metrics`、`debug.SetGCPercent`、`debug.SetMemoryLimit`
- `weak.Pointer`、`runtime.AddCleanup`：觀察物件被回收

## 執行方式

```bash
# 直接執行，看各段觀察結果
go run ./tutorials/44-garbage-collector

# 看 GC 日誌：先 build 再執行（避免 go 指令本身的 GC 也印出來）
go build -o gc44 ./tutorials/44-garbage-collector
GODEBUG=gctrace=1 ./gc44

# 用環境變數調 GOGC / GOMEMLIMIT（第 1、5 段會受影響）
GOGC=50 ./gc44
GOMEMLIMIT=64MiB ./gc44

# Windows PowerShell
go build -o gc44.exe ./tutorials/44-garbage-collector
$env:GODEBUG="gctrace=1"; ./gc44.exe; Remove-Item Env:GODEBUG
```

> `go build -o gc44` 會在目前目錄產生執行檔，玩完記得刪掉（不要 commit 進 repo）。

## 生活比喻：海灘清潔隊

```
海灘上的東西      ：heap 上的物件
遊客              ：你的程式（mutator），一直在丟新東西、撿東西
清潔隊            ：GC
從救生員塔出發    ：從「根」出發（全域變數、每個 goroutine 的 stack）
插綠旗（確定有人要）：標記為黑色（活著）
插黃旗（待檢查）   ：標記為灰色（找到了，但還沒看它指向誰）
沒插旗的          ：白色（最後還是白的 = 垃圾）
吹哨子請大家停一下  ：STW（只在開工和收工各吹一次，很短）
遊客移動東西時順手插旗：write barrier
```

## 三色標記清除

```
  開始：所有物件都是白色
  ① 根（全域變數、stack 上的指標）直接指到的物件 → 塗灰

  ┌─ 根 ─┐
  │ stack │──▶ (A 灰) ──▶ (B 白) ──▶ (C 白)
  │ 全域  │──▶ (D 灰)
  └───────┘                           (E 白) ──▶ (F 白)    ← 沒有任何人指到 E、F

  ② 重複：拿一個灰色物件，把它指到的白色物件塗灰，自己塗黑

        (A 黑) ──▶ (B 灰) ──▶ (C 白)
        (D 黑)

        (A 黑) ──▶ (B 黑) ──▶ (C 灰)   →   (C 黑)

  ③ 沒有灰色了 → 標記結束
        黑：A B C D（活著）
        白：E F（垃圾）→ 清除階段把它們的空間收回來
```

| 顏色 | 意思 |
|------|------|
| ⚪ 白 | 還沒被找到。標記結束時仍是白色 = 垃圾 |
| 🔘 灰 | 已經找到，但它指向的物件還沒檢查完（待辦清單） |
| ⚫ 黑 | 已經找到，而且它指向的物件都檢查過了（確定活著） |

### 為什麼需要 write barrier？

標記的同時，你的程式還在改指標。危險情況：

```
  GC 已經把 A 塗黑（不會再看 A 了）
  程式執行：A.next = C        ← 黑色物件指向白色物件
           B.next = nil       ← 原本唯一指向 C 的灰色物件把指標拿掉
  結果：C 明明還被 A 用著，卻一直是白色 → 被當垃圾收掉 → 💥
```

**write barrier** 是編譯器在「標記期間的每一次指標寫入」插入的一小段程式碼：寫入指標時，把相關的物件塗灰，保證「黑色物件不會指向白色物件」這條規則不被破壞。Go 1.8 起用的是混合式 write barrier（Dijkstra 插入式 + Yuasa 刪除式），因此標記結束時**不需要重新掃描所有 goroutine 的 stack**，STW 才能縮到很短。

> 代價：GC 進行中，你的每一次指標寫入都會稍微變慢一點；不在 GC 期間時 write barrier 是關閉的。

## 一輪 GC 的四個階段

```
  時間 ────────────────────────────────────────────────────────────▶

  ┌─STW─┐┌────────── 並行標記（程式照跑）──────────┐┌─STW─┐┌── 並行清除 ──┐
  │ ①   ││ ② 背景 worker 用約 25% 的 CPU 做標記   ││ ③   ││ ④ 邊配置邊清 │
  │ 開工 ││   write barrier 開啟                    ││ 收工 ││   （lazy）   │
  │ <1ms ││   分配太快的 goroutine 要幫忙（assist） ││ <1ms ││              │
  └──────┘└─────────────────────────────────────────┘└──────┘└──────────────┘
```

| 階段 | STW？ | 做什麼 |
|------|-------|--------|
| ① Sweep termination | ✅ 很短 | 收尾上一輪的清除、開啟 write barrier |
| ② Concurrent mark | ❌ | 從根出發標記；預算約 25% 的 CPU（`GOMAXPROCS=4` 就是一個 P 專職標記）。程式分配太快時，分配的 goroutine 會被要求「先幫忙標記一點」（**mark assist**）——這是 GC 期間延遲變高的主因 |
| ③ Mark termination | ✅ 很短 | 確認標記完成、關閉 write barrier、計算下一輪目標 |
| ④ Concurrent sweep | ❌ | 把白色物件的空間收回；大多是「配置新物件時順便清一點」+ 背景清 |

> Go 1.26 預設啟用 **Green Tea GC**：標記時以「記憶體頁（span）」為單位批次掃描小物件，改善 CPU 快取命中、減少 GC CPU。但上面這些性質——並行、三色、非分代、不搬移——都沒有變。

## GOGC：用記憶體換 CPU

```
下一輪 GC 的目標 heap = 上一輪標記完存活的 heap × (1 + GOGC/100)
                       （再加上 stack 和全域變數的掃描量）

  存活 10MB，GOGC=100 → 長到約 20MB 時開始下一輪
  存活 10MB，GOGC=50  → 長到約 15MB（GC 更頻繁、記憶體更省）
  存活 10MB，GOGC=400 → 長到約 50MB（GC 更少、記憶體更多）
  GOGC=off            → 永遠不因比例觸發（只剩 GOMEMLIMIT 或手動 runtime.GC()）
```

```go
debug.SetGCPercent(50)  // 程式裡設定，回傳舊值；-1 = off
```

main.go 第 2 段：同樣分配約 150MB（存活約 8MB）的實驗：

```
=== 2. GOGC（debug.SetGCPercent）===
GOGC=25                  GC   57 輪 | STW 停頓合計 9.156ms    | heap 峰值   14.4 MB | 耗時 157ms
GOGC=100                 GC   12 輪 | STW 停頓合計 1.241ms    | heap 峰值   31.1 MB | 耗時 42ms
GOGC=400                 GC    3 輪 | STW 停頓合計 0s         | heap 峰值   59.0 MB | 耗時 32ms
GOGC=off                 GC    0 輪 | STW 停頓合計 0s         | heap 峰值  153.0 MB | 耗時 38ms
```

- GOGC 是**三方取捨**：記憶體 ↔ GC CPU ↔（間接）延遲
- 停頓時間主要跟「次數」有關，每次停頓本身都很短
- 在 Windows 上 runtime 的計時精度約 0.5ms，很短的停頓會顯示 `0s`；Linux / macOS 會看到微秒級數字

## GOMEMLIMIT：記憶體軟上限（Go 1.19+）

```bash
GOMEMLIMIT=900MiB ./server     # 單位：B、KiB、MiB、GiB、TiB
```

```go
debug.SetMemoryLimit(900 << 20) // 程式裡設定，回傳舊值
```

- 算的是 **Go runtime 管理的全部記憶體**（heap + goroutine stack + runtime metadata），不含 cgo 配置的記憶體
- 接近上限時，GC 會比 GOGC 規定的更早、更頻繁地跑
- 是**軟**上限：活著的資料真的超過上限時，Go 不會主動崩潰，而是持續 GC；為了避免「GC 死亡螺旋」，GC 的 CPU 用量有上限保護（約 50%）。最後如果真的不夠，會被 OS / 容器 OOM kill

main.go 第 3 段：

```
=== 3. GOMEMLIMIT（debug.SetMemoryLimit）===
GOGC=off + 上限 40MiB      GC    8 輪 | STW 停頓合計 2.262ms    | heap 峰值   31.5 MB | 耗時 43ms
```

heap 峰值只有 31.5MB 而不是 40MiB：因為上限算的是 runtime 的全部記憶體，heap 物件只是其中一部分。

### 容器裡怎麼設？

| 做法 | 設定 | 適用 |
|------|------|------|
| **推薦預設** | `GOMEMLIMIT` = 容器 limit 的 80～90%，`GOGC` 不動 | 大部分服務 |
| 記憶體很寬裕、想省 CPU | `GOGC=off` + `GOMEMLIMIT` = limit 的 80～90% | 存活資料量穩定、可預測的服務 |
| 不要這樣 | `GOMEMLIMIT` 設得比「存活資料」還小 | GC 會一直跑，CPU 被吃掉一半 |

## GODEBUG=gctrace=1：每輪 GC 一行

```bash
go build -o gc44 ./tutorials/44-garbage-collector
GODEBUG=gctrace=1 ./gc44 2>&1 | grep "^gc "
```

實際輸出（Go 1.26、Windows、22 核心，節錄）：

```
gc 1 @0.000s 0%: 0.53+0+0 ms clock, 11+0/0/0+0 ms cpu, 3->4->3 MB, 4 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 9 @0.006s 0%: 0+0+0 ms clock, 0+0/0/0+0 ms cpu, 8->8->8 MB, 10 MB goal, 0 MB stacks, 0 MB globals, 22 P (forced)
gc 13 @0.008s 2%: 0+0.52+0 ms clock, 0+0.52/2.0/0+0 ms cpu, 10->11->8 MB, 10 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 22 @0.015s 1%: 0+1.0+0 ms clock, 0+0/0/0+0 ms cpu, 10->21->19 MB, 11 MB goal, 0 MB stacks, 0 MB globals, 22 P
gc 23 @0.017s 1%: 0+0.52+0 ms clock, 0+0/0.52/0+0 ms cpu, 22->23->9 MB, 23 MB goal, 0 MB stacks, 0 MB globals, 22 P
```

拿第 13 輪逐欄拆解：

| 片段 | 意思 |
|------|------|
| `gc 13` | 第 13 輪 GC |
| `@0.008s` | 程式啟動後 0.008 秒開始 |
| `2%` | 程式啟動到現在，GC 用掉的 CPU 比例 |
| `0+0.52+0 ms clock` | **牆上時間**：① STW 開工 + ② 並行標記 + ③ STW 收工。**第一和第三個數字就是停頓時間** |
| `0+0.52/2.0/0+0 ms cpu` | **CPU 時間**：① STW 開工 + ② 標記（assist / 背景 worker / 閒置 P 幫忙）+ ③ STW 收工。assist 高 = 程式分配太快，被抓去幫忙標記 |
| `10->11->8 MB` | GC **開始時** heap 10MB → **結束時** 11MB（標記期間程式還在分配）→ 其中**存活** 8MB |
| `10 MB goal` | 這輪原本的目標 heap 大小 |
| `0 MB stacks` | 需要掃描的 goroutine stack 大小 |
| `0 MB globals` | 需要掃描的全域變數大小 |
| `22 P` | 參與的 P 數量（= GOMAXPROCS） |
| `(forced)` | 這輪是 `runtime.GC()` 手動觸發的，不是自動 |

怎麼判讀：

- **第 22 輪 `10->21->19 MB`**：這輪標記拖了約 1ms，期間程式又配置了 11MB，heap 衝到 21MB、遠超過 goal 11MB。而且**標記期間新配置的物件一律直接塗黑（算活的）**，所以這輪的「存活」被高估成 19MB，下一輪（第 23 輪 `22->23->9 MB`）才回到真正的 9MB。實務上常看到「中間數字遠大於 goal」，代表分配速度快到 GC 跟不太上
- 百分比（`2%`）長期超過 10～20% → GC 太頻繁，考慮調大 GOGC、設 GOMEMLIMIT，或減少分配
- 存活量（第三個 MB 數字）一直上升不回落 → 可能有記憶體洩漏，用第 36 課的 heap profile 找
- 在 Windows 上時間會以約 0.5ms 為單位跳動，很多會顯示 `0`；Linux 上會看到像 `0.021+0.35+0.004 ms clock` 這樣的微秒級數字（格式相同）

## runtime.ReadMemStats 與 runtime/metrics

main.go 第 1 段：

```
=== 1. runtime.ReadMemStats ===
HeapAlloc    =   4.37 MB  // heap 上「還活著＋還沒被清掉」的物件大小（≈ heapUsed）
HeapInuse    =   4.77 MB  // 正在使用中的 span（記憶體頁）總大小
HeapSys      =   7.66 MB  // 向作業系統要來給 heap 用的記憶體（≈ heapTotal）
Sys          =  10.83 MB  // Go runtime 向 OS 要的全部記憶體（heap + stack + 其他）
NextGC       =   7.65 MB  // heap 長到這裡就觸發下一輪 GC（由 GOGC 決定）
NumGC        = 1          // 到目前為止完成幾輪 GC
PauseTotalNs = 0s      // 所有 STW 停頓加總
GCCPUFraction= 0.0000      // 程式啟動以來 GC 用掉的 CPU 比例
```

| 欄位 | 用途 |
|------|------|
| `HeapAlloc` | 最常看的「目前 heap 用量」 |
| `TotalAlloc` / `Mallocs` | 累計分配的 bytes / 次數 → 算「分配速度」 |
| `NextGC` | 下一輪 GC 的觸發點 |
| `NumGC`、`PauseTotalNs`、`PauseNs[]` | GC 次數與停頓（`PauseNs` 是最近 256 次的環狀緩衝） |
| `Sys` | 接近 RSS（但不完全等於，OS 層級還有其他東西） |

> ⚠️ `ReadMemStats` 本身會短暫 STW。監控請改用 `runtime/metrics`（不 STW），例如 `/gc/heap/live:bytes`、`/gc/heap/goal:bytes`、`/gc/pauses:seconds`、`/gc/gogc:percent`、`/gc/gomemlimit:bytes`。Prometheus 的 Go client（`client_golang` 的 Go collector）也是讀這些來源匯出 `go_gc_*`、`go_memstats_*` 指標（第 35 課）。

## 物件什麼時候會被收走？

main.go 第 4 段用 `weak.Pointer`（Go 1.24+）和 `runtime.AddCleanup`（Go 1.24+）觀察：

```
=== 4. 可達性：找不到的物件才是垃圾 ===
還有強引用時 GC 後：weak.Value() = true
拿掉強引用後 GC 後：weak.Value() = false
AddCleanup 收到通知：Ticket #42 已被回收
```

- GC 只看「從根出發找不找得到」。循環引用（A 指 B、B 指 A）只要根找不到，一樣會被收
- `AddCleanup` 取代舊的 `runtime.SetFinalizer`；**不保證執行時機**，不能拿來關檔案、釋放鎖

## 少製造垃圾 = 少 GC

main.go 第 5 段：

```
=== 5. 少製造垃圾 = 少 GC ===
每次 make 新 buffer：分配  781.3 MB，GC 282 輪
重複使用同一塊     ：分配    0.0 MB，GC 1 輪
```

GC 的頻率由「分配速度」決定，GC 的單輪成本由「存活物件量」決定。下一課（逃逸分析）會教你怎麼讓東西留在 stack、根本不進 heap。

## 在部落格 / 搶票專案中的應用

| 場景 | 對應到 GC |
|------|----------|
| **部落格文章列表 API** | 每次請求 `json.Marshal` 大量文章會產生很多短命垃圾 → 高流量時 `gctrace` 的 GC% 上升。先用第 36 課的 `alloc_space` 找出分配熱點 |
| **搶票開賣瞬間** | 分配速度暴增 → mark assist 讓請求延遲出現尖刺（P99 變差）。Grafana 上同時看 `/gc/pauses:seconds` 和請求延遲，確認是不是 GC 造成 |
| **冪等鍵儲存**（`ticket-system/internal/idempotency`）、記憶體快取 | 這些是「長命資料」，會讓每輪 GC 要掃的存活 heap 變大。要設 TTL / 上限，否則存活量只增不減 |
| **K8s 部署**（第 38 課） | Pod `limits.memory: 512Mi` → 設 `GOMEMLIMIT=450MiB`。沒設的話，GOGC=100 時 heap 可能長到存活量的兩倍才 GC，瞬間就被 OOM kill |
| **WAL 寫入**（`ticket-system/internal/wal/wal.go`） | 每筆 entry 都序列化成新的 `[]byte` → 用 `bytes.Buffer` + `sync.Pool` 重用可以降低分配（下一課） |

## 對照 TypeScript

| 概念 | TypeScript / Node（V8） | Go |
|------|-----------|-----|
| GC 演算法 | **Orinoco**：分代式。新生代用 Scavenger（半空間複製，平行），老生代用 Mark-Compact（並行標記 + 增量 + 平行整理） | **非分代、不搬移**的並行三色標記清除（Go 1.26 預設 Green Tea 版本） |
| 會不會搬移物件 | 會（新生代複製、老生代 compaction） | 不會，指標位址永遠不變（所以可以安全地傳給 cgo） |
| 短命小物件的成本 | 很便宜：Scavenger 只複製活的，死掉的不用碰 | 要經過配置器 + 下一輪 GC 才回收，所以 Go 更重視「別讓它上 heap」 |
| 主要調整旋鈕 | `--max-old-space-size`、`--max-semi-space-size` | `GOGC`、`GOMEMLIMIT` |
| 記憶體上限行為 | **硬**上限：超過就 `FATAL ERROR: ... JavaScript heap out of memory`，程序結束 | **軟**上限：更積極 GC，不主動崩潰（最後可能被 OS OOM kill） |
| 看 GC 日誌 | `node --trace-gc app.js` | `GODEBUG=gctrace=1` |
| 手動觸發 | `node --expose-gc` 後 `global.gc()` | `runtime.GC()` |
| 看記憶體 | `process.memoryUsage()`、`v8.getHeapStatistics()` | `runtime.ReadMemStats`、`runtime/metrics` |
| 弱引用 / 回收通知 | `WeakRef`、`FinalizationRegistry` | `weak.Pointer`、`runtime.AddCleanup` |

```ts
// TS（Node）：觀察 GC
// node --expose-gc --max-old-space-size=512 --trace-gc app.js
let ticket: { id: number } | null = { id: 42 };
const ref = new WeakRef(ticket);
const registry = new FinalizationRegistry((id: number) => console.log(`#${id} 被回收`));
registry.register(ticket, ticket.id);

ticket = null;
global.gc?.();              // 需要 --expose-gc
console.log(process.memoryUsage().heapUsed);
setTimeout(() => console.log(ref.deref()), 0); // 很可能是 undefined
```

```go
// Go：觀察 GC
// GODEBUG=gctrace=1 GOMEMLIMIT=512MiB ./app
t := &Ticket{ID: 42}
wp := weak.Make(t)
runtime.AddCleanup(t, func(id int) { fmt.Printf("#%d 被回收\n", id) }, t.ID)

t = nil
runtime.GC()
var m runtime.MemStats
runtime.ReadMemStats(&m)
fmt.Println(m.HeapAlloc, wp.Value()) // wp.Value() == nil
```

**心智轉換**：

- **V8 的世界裡「短命物件幾乎免費」，Go 不是**。V8 的新生代 GC 只複製活物件，所以 JS 習慣隨手建物件；Go 沒有分代，每個 heap 物件都要經過配置器和 GC 標記週期，所以 Go 社群特別在意 allocs/op。
- **不搬移 = 沒有 compaction**。Go 用 size class（固定大小的格子）降低碎片；好處是指標穩定、不用在 GC 時更新所有指標，壞處是長時間執行後可能有一些碎片。
- **`--max-old-space-size` 是「超過就死」，`GOMEMLIMIT` 是「快到了就多掃」**。從 Node 轉過來要記得：Go 不設 `GOMEMLIMIT` 的話，runtime 根本不知道容器有記憶體限制。
- **兩邊的 GC 時機都不可預測**，`FinalizationRegistry` 和 `AddCleanup` 都不能拿來做「一定要做」的清理——那是 `defer` / `try...finally` 的工作。

## 常見問題

### Q：GC 停頓會不會讓我的 API 卡住？

STW 本身通常在 1ms 以下。真正讓延遲變差的通常是 **mark assist**（分配很快的 goroutine 被抓去幫忙標記）和**標記期間佔用 25% CPU**。如果 P99 延遲跟 GC 週期對得起來，優先減少分配量，其次再調 GOGC / GOMEMLIMIT。

### Q：應該在程式裡呼叫 `runtime.GC()` 嗎？

幾乎不應該。它會做一次完整的、阻塞呼叫者的 GC。只有在測試、benchmark 前「清場」，或批次工作結束後想立刻歸還記憶體時才用（後者可用 `debug.FreeOSMemory()`）。

### Q：記憶體用量看起來沒有下降，是不是 GC 沒在做事？

GC 回收的空間會先留在 Go runtime 裡重複使用，不會立刻還給作業系統；runtime 的 scavenger 會在背景慢慢把閒置的頁還回去。所以 RSS 下降得比 `HeapAlloc` 慢是正常的。要判斷洩漏，看**存活量**（gctrace 的第三個 MB 數字、`/gc/heap/live:bytes`）有沒有一直漲。

### Q：Go 為什麼不做分代 GC？

Go 團隊實驗過，但 Go 的逃逸分析已經把大量短命物件留在 stack 上，分代的收益比 Java / JS 小；而分代需要額外的 write barrier 成本和搬移物件，跟 Go「不搬移、低延遲」的目標衝突。

### Q：GOGC 和 GOMEMLIMIT 同時設，誰說了算？

兩個條件**哪個先到就觸發 GC**。GOGC 決定「正常情況下多久收一次」，GOMEMLIMIT 是「快撞牆時的煞車」。

## 練習

1. 用 `GODEBUG=gctrace=1 ./gc44` 執行，找出第 2 段 `GOGC=25` 和 `GOGC=400` 期間的 gc 行，比較 `goal` 和存活量的倍數關係，驗證公式 `goal ≈ 存活 × (1 + GOGC/100)`。
2. 用 `GOMEMLIMIT=16MiB ./gc44` 執行，第 2 段四種 GOGC 的 GC 輪數為什麼變得幾乎一樣（都兩百多輪）？第 3 段又為什麼不受影響？（提示：程式只改了 GOGC，環境變數設的上限一直都在；第 3 段自己暫時把上限換成 40MiB）
3. 修改 `churn()`，把 `liveSet` 從 8,000 塊改成 80,000 塊（約 80MB 存活），重跑第 2 段，看 GC 輪數和每輪 CPU 時間怎麼變。
4. 在部落格 API 加上一個 `/debug/gc` handler，用 `runtime/metrics` 回傳 `/gc/heap/live:bytes`、`/gc/heap/goal:bytes`、`/gc/cycles/total:gc-cycles`，壓測時觀察數字變化。
5. 寫一個會「洩漏」的程式（全域 map 只加不刪），用 gctrace 觀察存活量持續上升的樣子。

## 下一課預告

**第四十五課：逃逸分析與記憶體配置（Escape Analysis）** —— 這課學到「少製造垃圾 = 少 GC」，下一課教你怎麼做到：編譯器怎麼決定變數放 stack 還是 heap、怎麼用 `go build -gcflags=-m` 看它的決定、以及 `strings.Builder`、預先配置容量、`sync.Pool` 這些技巧到底省了多少 allocs/op。
