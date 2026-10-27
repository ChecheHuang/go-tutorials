# 第四十三課：GMP 排程器（The Go Scheduler）

> **一句話總結**：Go runtime 用 G（goroutine）、M（OS 執行緒）、P（執行許可證 + 本地佇列）三個角色，把成千上萬個 goroutine 公平又有效率地分配到少數幾條執行緒上跑。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | 知道 goroutine 不是執行緒、`GOMAXPROCS` 是什麼、為什麼開十萬個 goroutine 沒事 |
| 🔴 資深工程師 | **必備**：能解釋 syscall 時 P 交接、搶佔式排程，會用 `schedtrace` 判斷「是 CPU 不夠還是在等 I/O」 |
| 🏢 SRE/效能工程師 | 容器裡的 `GOMAXPROCS` 設定、執行緒數暴增、排程延遲的排查 |

## 你會學到什麼？

- G、M、P 各是什麼，為什麼需要 P 這個中間層
- 本地 run queue、全域 run queue、`runnext`、work stealing
- 搶佔式排程：Go 1.14 以後死迴圈也搶不走 CPU
- syscall 時 P 交接（hand off）：為什麼 `GOMAXPROCS=1` 也會有很多執行緒
- `GOMAXPROCS`、`runtime.NumGoroutine`、`runtime/metrics` 的排程指標
- 用 `GODEBUG=schedtrace=1000` 讀懂排程器的「心電圖」

## 執行方式

```bash
# 直接執行，看各段觀察結果
go run ./tutorials/43-gmp-scheduler

# 觀察排程器：先 build 再執行（避免 go 指令本身也印出 trace）
go build -o gmp43 ./tutorials/43-gmp-scheduler
GODEBUG=schedtrace=200 ./gmp43

# Windows PowerShell
go build -o gmp43.exe ./tutorials/43-gmp-scheduler
$env:GODEBUG="schedtrace=200"; ./gmp43.exe; Remove-Item Env:GODEBUG
```

> `go build -o gmp43` 會在目前目錄產生執行檔，玩完記得刪掉（不要 commit 進 repo）。

## 生活比喻：安親班

```
作業（G）        ：一份一份要寫的作業，可能有幾千份
老師（M）        ：真正動手陪寫作業的人（OS 執行緒），請太多老師很貴
教室（P）        ：一間教室同時只能有一位老師在上課；教室數 = GOMAXPROCS
教室門口的籃子    ：每間教室自己的待辦作業籃（本地 run queue，最多 256 份）
大廳的大籃子      ：大家共用的待辦作業籃（全域 run queue）
去隔壁拿作業      ：自己籃子空了，去別間教室籃子拿一半（work stealing）
鬧鐘響了換人      ：同一份作業寫太久（約 10ms），被請到旁邊讓別人先寫（搶佔）
老師去影印室排隊  ：卡在 syscall；教室先交給別的老師用（P 交接）
```

## G、M、P 是什麼？

| 角色 | 全名 | 是什麼 | 數量 |
|------|------|--------|------|
| **G** | Goroutine | 一個要執行的函式 + 自己的 stack（起始幾 KB，會自動長大） | 想開多少開多少（十萬個很常見） |
| **M** | Machine | 一條 OS 執行緒，真正在 CPU 上跑指令的東西 | 按需建立，預設上限 10000（`debug.SetMaxThreads`） |
| **P** | Processor | 執行 Go 程式碼的「許可證」，身上帶一條本地 run queue 和記憶體配置快取 | 固定 = `GOMAXPROCS`（預設 = 可用 CPU 數） |

**規則只有一條：M 必須拿著 P，才能跑 G。**

```
                       全域 run queue（大廳的大籃子）
                       ┌───┬───┬───┐
                       │ G │ G │ G │   ← 本地佇列滿了 / syscall 回來沒 P 的 G 會放這
                       └───┴───┴───┘
                             │ 偶爾（每 61 次排程）也會來這裡拿，避免餓死
        ┌────────────────────┼────────────────────┐
        ▼                    ▼                    ▼
   ┌─────────┐          ┌─────────┐          ┌─────────┐
   │   P0    │          │   P1    │          │   P2    │      ← GOMAXPROCS = 3
   │ runnext │          │ runnext │          │ runnext │      ← 「下一個就跑你」的插隊位
   │ [G G G] │          │ [G]     │  偷一半  │ [ ]     │      ← 本地 run queue（最多 256）
   └────┬────┘          └────┬────┘ ◀─────── └────┬────┘      ← P2 空了，去 P1 偷
        │                    │                    │
   ┌────▼────┐          ┌────▼────┐          ┌────▼────┐
   │   M0    │          │   M1    │          │   M2    │      ← OS 執行緒
   └────┬────┘          └────┬────┘          └────┬────┘
        ▼                    ▼                    ▼
      CPU 0                CPU 1                CPU 2

   另外還有：M3、M4 ……（卡在 syscall 或閒置中，身上沒有 P）
            sysmon（特殊的 M，不需要 P，負責搶佔、P 交接、喚醒 netpoller）
```

### 為什麼要有 P？只有 G 和 M 不行嗎？

Go 1.0 只有 G 和 M，所有 G 放在一個全域佇列、用一把全域鎖保護。核心數一多，大家都在搶那把鎖。Go 1.1 加入 P（Dmitry Vyukov 的設計）之後：

- 每個 P 有**自己的本地佇列**，取 G 大多不用搶鎖
- 記憶體配置快取（mcache）掛在 P 上，配置小物件也不用搶鎖
- M 卡在 syscall 時，**P 可以被拿走交給別的 M**，CPU 不會閒著

## 一個 G 怎麼被排到？

`go f()` 之後，排程器找下一個 G 的順序（`runtime.findRunnable` 的簡化版）：

```
1. 每 61 次排程，先從全域佇列拿一個（公平性，避免全域佇列的 G 餓死）
2. 看自己 P 的 runnext（剛 go 出來的 G 會放這裡，通常馬上就跑）
3. 看自己 P 的本地佇列
4. 看全域佇列（拿一批過來）
5. 問 netpoller：有沒有網路 I/O 已經就緒的 G？
6. Work stealing：隨機挑別的 P，偷走它本地佇列的一半
7. 都沒有 → M 放開 P，去睡覺（idle）
```

| 佇列 | 位置 | 容量 | 誰會放進來 |
|------|------|------|-----------|
| `runnext` | 每個 P 一格 | 1 | 剛被 `go` 出來 / 剛被喚醒的 G（讓 producer-consumer 交接更快） |
| 本地 run queue | 每個 P | 256 | 平常的 `go f()` |
| 全域 run queue | 全程式一條 | 無上限 | 本地滿了溢出的一半、從 syscall 回來找不到 P 的 G |

## 搶佔式排程（Preemption）

| 版本 | 怎麼讓出 CPU | 問題 |
|------|------------|------|
| Go 1.13 以前 | **協作式**：只有在函式呼叫的開頭（檢查 stack 時）才能被換下來 | `for { i++ }` 這種沒有函式呼叫的迴圈，會把 P 永遠佔住 |
| Go 1.14 以後 | **非同步搶佔**：sysmon 發現某個 G 連續跑超過約 10ms，就對那條 M 發訊號（Unix 用 `SIGURG`），在訊號處理裡把 G 換下來 | 幾乎沒有；可用 `GODEBUG=asyncpreemptoff=1` 關掉來對照 |

main.go 第 3 段：`GOMAXPROCS=1`，一個 goroutine 跑沒有函式呼叫的死迴圈，main 只是 `time.Sleep(20ms)`：

```
=== 3. 搶佔式排程（Preemption）===
main 想睡 20ms，實際 31ms 後拿回 CPU（死迴圈已轉了約 262811423 圈）
```

多出來的 ~10ms 就是 sysmon「發現它跑太久」的門檻。

> ⚠️ 想看看沒有搶佔會怎樣？`GODEBUG=asyncpreemptoff=1 ./gmp43` —— 第 3 段會**永遠卡住**，要按 Ctrl+C 結束。

## syscall 時 P 交接（Hand Off）

```
  時間 ──────────────────────────────────────────────────────▶

  M0  [P] 跑 G1 ── G1 呼叫 fsync ──┐ （M0 被 OS 卡住，等磁碟）
                                   │
  sysmon                           └─ 發現 M0 在 syscall 裡太久（約 20µs 起）
                                       → 把 P 從 M0 身上拿走

  M1  （閒置或新建）              [P] 接手，繼續跑 G2、G3 ……

  M0                                         fsync 回來了，但沒有 P
                                             → 試著搶一個閒置 P
                                             → 搶不到：G1 放進全域佇列，M0 去睡覺
```

**重點**：卡在 syscall 的是 **M**，不是 P。P 會被交出去，所以其他 goroutine 不受影響。代價是：執行緒數可能遠大於 `GOMAXPROCS`。

> 網路 I/O 不一樣：`net` 套件的 socket 是非阻塞的，讀不到資料時 G 會「停車」（park）到 netpoller（Linux 的 epoll、macOS 的 kqueue、Windows 的 IOCP），**M 和 P 都不會被卡住**。會讓 P 交接的是「真的阻塞的 syscall」：檔案讀寫、`fsync`、cgo 呼叫等。

main.go 第 4 段在 `GOMAXPROCS=1` 下比較「一個 goroutine 依序做 80 次寫入 + fsync」和「16 個 goroutine 同時做」：

```
=== 4. syscall 時 P 交接 ===
GOMAXPROCS=1，16 個檔 × 5 次（寫入 + fsync）
  一個 goroutine 依序做：103ms
  16 個 goroutine 同時做：41ms（2.5 倍快）
  目前 OS 執行緒（M）數量：18
```

如果 G 進 syscall 時還抱著唯一的 P 不放，其他 15 個 G 根本跑不了，兩種寫法耗時就會一樣。並發版比較快 = 多個 fsync 真的「同時」在等磁碟 = P 有被交出去。

## GOMAXPROCS

```go
runtime.GOMAXPROCS(0)  // 傳 0：只查詢，不修改
runtime.GOMAXPROCS(4)  // 設成 4，回傳舊值
```

```bash
GOMAXPROCS=4 ./gmp43   # 用環境變數設定
```

main.go 第 2 段：同樣的 CPU 計算切成 16 個 goroutine（22 核心的機器）：

```
=== 2. GOMAXPROCS 對 CPU 密集工作的影響 ===
GOMAXPROCS=1   耗時 209ms       （約 P=1 的 1.0 倍快）
GOMAXPROCS=2   耗時 107ms       （約 P=1 的 2.0 倍快）
GOMAXPROCS=4   耗時 59ms        （約 P=1 的 3.5 倍快）
GOMAXPROCS=22  耗時 24ms        （約 P=1 的 8.8 倍快）
```

| 情境 | 建議 |
|------|------|
| 一般伺服器 / 筆電 | 不用設，預設就是可用 CPU 數 |
| Linux 容器（Go 1.25+） | 預設會讀 cgroup 的 CPU 限制（例如 `limits.cpu: 2` → `GOMAXPROCS=2`），並定期更新；可用 `GODEBUG=containermaxprocs=0` 關掉 |
| Linux 容器（Go 1.24 以前） | 預設看的是**整台主機**的核心數，容器只給 2 顆 CPU 卻開 64 個 P → 被 CFS 限流、延遲飆高。舊版本常用 `go.uber.org/automaxprocs` |
| 想把 CPU 留給同機其他程序 | 手動調低 |

> **GOMAXPROCS 限制的是「同時在跑 Go 程式碼的執行緒數」，不是執行緒總數**。卡在 syscall、cgo 的 M 不算在內。

## goroutine 到底多輕？

main.go 第 1、5 段：

```
=== 1. 看見 G / M / P ===
CPU 核心數（runtime.NumCPU）     ：22
P 的數量（GOMAXPROCS）           ：22
目前的 G（NumGoroutine）         ：1
建立過的 M（threadcreate count）：6
開了 1000 個等待中的 goroutine 後 ：G=1001，但 M 只有 9
全部結束後                       ：G=1

=== 5. 十萬個 goroutine ===
建立 100000 個 goroutine 花了 284ms，同時存在的 G=100001，M 只有 24 條
stack 增加約 773.6 MB，平均每個 goroutine 7.9 KB
```

- 等待中的 G（卡在 channel、mutex、網路 I/O）**不佔 M、也不佔 P**，只佔它自己的 stack
- 最小 stack 是 2KB；Go 1.19 起 runtime 會依「歷史平均用量」決定起始大小，所以實測每個可能是幾 KB 不等
- 相比之下，OS 執行緒的 stack 通常是 1～8 MB 的保留空間，建立 / 切換都要進核心

## GODEBUG=schedtrace：排程器的心電圖

```bash
go build -o gmp43 ./tutorials/43-gmp-scheduler
GODEBUG=schedtrace=200 ./gmp43    # 每 200ms 印一行到 stderr
```

實際輸出（Go 1.26，22 核心，節錄）：

```
SCHED 0ms: gomaxprocs=22 idleprocs=19 threads=6 spinningthreads=1 needspinning=0 idlethreads=0 runqueue=0 [ 1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ] schedticks=[ 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ]
SCHED 205ms: gomaxprocs=1 idleprocs=0 threads=9 spinningthreads=0 needspinning=1 idlethreads=6 runqueue=0 [ 5 ] schedticks=[ 360 ]
SCHED 413ms: gomaxprocs=1 idleprocs=0 threads=19 spinningthreads=0 needspinning=1 idlethreads=16 runqueue=0 [ 0 ] schedticks=[ 382 ]
SCHED 623ms: gomaxprocs=22 idleprocs=0 threads=24 spinningthreads=2 needspinning=0 idlethreads=0 runqueue=0 [ 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ] schedticks=[ 442 84 41 47 61 3306 254 2656 270 429 984 196 889 122 1840 1659 729 1580 1137 5524 4745 3329 ]
```

| 欄位 | 意思 | 怎麼判讀 |
|------|------|---------|
| `SCHED 205ms` | 程式啟動後經過的時間 | |
| `gomaxprocs=1` | 目前 P 的數量 | 205ms、413ms 那兩行剛好在跑 `GOMAXPROCS(1)` 的示範 |
| `idleprocs=0` | 閒置的 P | 長期 = 0 → CPU 全滿；長期 ≈ gomaxprocs → 程式大多在等 I/O |
| `threads=19` | 目前的 M 總數 | 遠大於 gomaxprocs → 很多 M 卡在 syscall / cgo（413ms 那行剛好在跑 fsync 示範） |
| `spinningthreads` | 正在「找工作」（自旋）的 M | 短暫有值很正常 |
| `needspinning` | 是否需要再叫醒一個 M 來找工作 | |
| `idlethreads=16` | 閒置的 M | syscall 回來後沒拿到 P 的 M 會在這裡休息，之後重用 |
| `runqueue=0` | **全域** run queue 長度 | 持續很大 → G 產生得比消化得快 |
| `[ 5 ]` | **每個 P 的本地** run queue 長度 | 205ms 那行有 5 個 G 在排隊等唯一的 P；分布很不均 → 看 work stealing 有沒有跟上 |
| `schedticks=[...]` | 每個 P 累計排程次數（較新版本才有這欄） | 數字差很多 → 工作集中在少數 P |

想看每個 G、M、P 的細節：`GODEBUG=schedtrace=1000,scheddetail=1`（輸出非常多）。

> 💡 為什麼建議先 `go build` 再執行？`GODEBUG` 環境變數也會被 `go` 指令本身讀到，直接 `GODEBUG=schedtrace=1000 go run ...` 會把 go 工具（編譯器、連結器）的 trace 也混進來。

## 用 runtime/metrics 在程式裡看排程狀態

Go 1.26 的 `runtime/metrics` 可以直接讀 goroutine 狀態，比 `schedtrace` 更適合接到 Prometheus：

| 指標 | 意思 |
|------|------|
| `/sched/goroutines:goroutines` | 目前 goroutine 總數（= `runtime.NumGoroutine()`） |
| `/sched/goroutines/running:goroutines` | 正在跑 Go 程式碼的 G（≤ GOMAXPROCS） |
| `/sched/goroutines/runnable:goroutines` | 準備好、在佇列裡排隊的 G → **持續很多 = CPU 不夠** |
| `/sched/goroutines/waiting:goroutines` | 在等 channel / 鎖 / I/O 的 G |
| `/sched/goroutines/not-in-go:goroutines` | 在 syscall 或 cgo 裡的 G |
| `/sched/threads/total:threads` | 目前的 OS 執行緒數 |
| `/sched/latencies:seconds` | G 從「可以跑」到「真的開始跑」等了多久（直方圖） |

```go
s := []metrics.Sample{{Name: "/sched/goroutines/runnable:goroutines"}}
metrics.Read(s)
fmt.Println("排隊中的 G：", s[0].Value.Uint64())
```

## 在部落格 / 搶票專案中的應用

| 場景 | 對應到 GMP |
|------|-----------|
| **Gin 每個請求一個 goroutine** | 部落格 API 同時 5000 個連線 = 5000 個 G，大多卡在讀 socket（netpoller），不佔 M 也不佔 P；真正在跑的最多 `GOMAXPROCS` 個 |
| **搶票瞬間湧入** | 開賣那一秒可能有上萬個請求 G。用 `/sched/goroutines/runnable` 或 `schedtrace` 的 `runqueue` 判斷：排隊的 G 很多 → CPU 不夠（加機器 / 優化熱點）；排隊很少但回應很慢 → 卡在 DB、Redis 或鎖 |
| **WAL 的 fsync**（`ticket-system/internal/wal/wal.go` 的 `persist()` 呼叫 `w.file.Sync()`） | fsync 是阻塞的 syscall，會讓 M 卡住、P 被交接。高併發下單時執行緒數上升是**正常的**；但如果每筆訂單都 fsync，瓶頸會在磁碟，可以考慮批次 fsync（group commit） |
| **支付 Worker Pool**（`ticket-system/internal/worker/payment_worker.go` 啟動 `workerCount` 個 goroutine） | worker 數不用等於 CPU 數：如果 worker 大多在等外部支付 API（網路 I/O），可以開比 `GOMAXPROCS` 多很多 |
| **K8s 部署**（第 38 課） | 確認 Go 版本 ≥ 1.25，或用 `automaxprocs`，否則 `limits.cpu: 1` 的 Pod 可能開出幾十個 P |

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|-----------|-----|
| 執行你的程式碼的執行緒 | **1 條**（主執行緒 + event loop） | `GOMAXPROCS` 條同時在跑 |
| 並發單位 | Promise / callback（沒有自己的 stack） | goroutine（有自己的可成長 stack） |
| 排程方式 | event loop 依階段（timers → poll → check …）逐一執行 callback | 工作竊取的 M:N 排程器 |
| 檔案 I/O、DNS、部分 crypto | 丟到 **libuv thread pool**（預設 4 條，`UV_THREADPOOL_SIZE`，上限 1024） | 直接在 G 裡做阻塞 syscall，P 交接給別的 M |
| 網路 I/O | libuv 用 epoll / kqueue / IOCP，不佔 thread pool | netpoller 用 epoll / kqueue / IOCP，G 停車、不佔 M |
| 搶佔 | **沒有**：一段同步程式碼跑多久，整個 event loop 就卡多久 | 有：Go 1.14+ 約 10ms 強制換人 |
| 多核心 CPU 計算 | `worker_threads`（獨立 isolate、`postMessage` 複製資料）或 `cluster` | 直接 `go`，共享記憶體 |
| 查看平行度 | `os.availableParallelism()` | `runtime.NumCPU()`、`runtime.GOMAXPROCS(0)` |
| 診斷排程延遲 | `perf_hooks.monitorEventLoopDelay()` | `GODEBUG=schedtrace`、`/sched/latencies:seconds` |

```ts
// TS（Node）：同步的死迴圈會卡死整個程式，setTimeout 永遠不會觸發
setTimeout(() => console.log("你永遠看不到我"), 20);
const end = Date.now() + 60_000;
while (Date.now() < end) {} // 這 60 秒內 event loop 完全停擺，所有請求一起卡住

// 要用多核心算東西，得開 worker
import { Worker } from "node:worker_threads";
new Worker("./heavy.js", { workerData: input }); // 資料會被結構化複製過去
```

```go
// Go：死迴圈只會佔住一個 P，而且約 10ms 後就會被搶佔
go func() {
	for {
	} // 就算 GOMAXPROCS=1，其他 goroutine 和 timer 還是會被排到
}()
time.Sleep(20 * time.Millisecond)
fmt.Println("我還是會印出來")

// 要用多核心算東西，直接 go 就好，共享同一份記憶體
for _, chunk := range chunks {
	go compute(chunk)
}
```

**心智轉換**：

- **「阻塞」在 Go 不是壞事**。Node 裡同步阻塞 = 整個程式停擺，所以一切都要 async；Go 裡阻塞的只是那個 G（最多連帶它的 M），排程器會把 P 交給別人，所以可以放心寫同步風格的程式碼。
- **Node 的 thread pool 是固定大小的瓶頸，Go 的 M 是按需長出來的**。Node 同時 100 個 `fs.readFile` 只有 4 個真的在跑；Go 同時 100 個檔案讀取可能開出上百條執行緒——好處是不排隊，壞處是要注意執行緒數暴增（極端情況會碰到 10000 上限而 crash）。
- **CPU 密集工作在 Go 不需要特別處理**。不用 `worker_threads`、不用 `cluster`、不用序列化資料，但也因為真的平行，共享資料一定要加鎖（第 25 課）。
- **觀察指標要換**：Node 看 event loop lag；Go 看 runnable goroutine 數量和排程延遲。

## 常見問題

### Q：GOMAXPROCS 設越大越好嗎？

不是。P 多於實際可用的 CPU，只會增加 context switch 和 work stealing 的成本；在容器裡還會被 CFS 限流，延遲反而變差。CPU 密集服務設成「可用核心數」最好；大部分 I/O 密集服務，預設值就夠了（I/O 等待不佔 P）。

### Q：開十萬個 goroutine 會不會太多？

記憶體上通常沒問題（每個幾 KB），真正的風險是：**它們最後都去打同一個 DB**。goroutine 很便宜，但下游資源不是。用 worker pool、semaphore（`golang.org/x/sync/semaphore` 或有緩衝的 channel）限制「同時在做事」的數量。

### Q：`runtime.Gosched()` 什麼時候要用？

幾乎不用。它讓目前的 G 主動讓出 P、放回全域佇列。Go 1.14 有了非同步搶佔之後，已經不需要手動在迴圈裡插 `Gosched` 來避免餓死別人。

### Q：`runtime.LockOSThread()` 是什麼？

把目前的 G 綁死在目前的 M 上（例如呼叫某些要求「同一條執行緒」的 C 函式庫、OpenGL）。一般 Web 服務用不到。

### Q：執行緒數一直漲，是洩漏嗎？

先看是不是大量阻塞 syscall 或 cgo 呼叫（`schedtrace` 的 `threads` 很高、`idlethreads` 也很高 → 多半只是用過留著）。Go 的 M 建立後很少被銷毀，會留在 idle 列表重用。真的擔心可以看 `/debug/pprof/threadcreate` 是哪裡建立的。

## 練習

1. 用 `GOMAXPROCS=1 ./gmp43` 執行：第 1 段的 P 數量變成多少？第 2 段的表格為什麼幾乎沒變？（提示：程式裡的 `runtime.GOMAXPROCS(n)` 會覆蓋環境變數）再用自己的話解釋為什麼 P=1 時是「並發但不平行」。
2. 用 `GODEBUG=schedtrace=100 ./gmp43` 執行，找出第 4 段（fsync）期間 `threads` 和 `idlethreads` 的變化，對照「syscall 時 P 交接」那張圖說明。
3. 用 `GODEBUG=asyncpreemptoff=1 ./gmp43` 執行，觀察第 3 段會發生什麼事，再把死迴圈裡加一行 `runtime.Gosched()` 重試，解釋差別。（記得 Ctrl+C）
4. 寫一個小程式：用 `runtime/metrics` 每 100ms 讀一次 `/sched/goroutines/runnable:goroutines`，同時開 1000 個做 CPU 計算的 goroutine，畫出 runnable 數量的變化。
5. 打開 `ticket-system/internal/worker/payment_worker.go`，如果支付 API 平均要 200ms 回應、目標是每秒處理 500 筆，`workerCount` 大概要設多少？跟 `GOMAXPROCS` 有關嗎？

## 下一課預告

**第四十四課：垃圾回收器（Garbage Collector）** —— 排程器負責「誰來跑」，GC 負責「跑完的垃圾誰來收」。下一課會看到 Go 的 GC 怎麼在你的程式**還在跑**的時候同時打掃，`GOGC`、`GOMEMLIMIT` 這兩個旋鈕怎麼調，以及 `GODEBUG=gctrace=1` 每個數字代表什麼。
