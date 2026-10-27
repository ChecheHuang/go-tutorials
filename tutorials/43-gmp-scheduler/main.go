// ==========================================================================
// 第四十三課：GMP 排程器（The Go Scheduler）
// ==========================================================================
//
// 你寫 go f() 的時候，到底是「誰」在跑這段程式？
//   答案是 Go runtime 的排程器，它用三個角色來分工：
//
//   G（Goroutine）：一件要做的工作（有自己的 stack、程式計數器）
//   M（Machine）  ：一條真正的 OS 執行緒，負責「動手做」
//   P（Processor）：執行 Go 程式碼的「許可證」＋ 一條本地 run queue
//                   數量 = GOMAXPROCS，M 必須拿到 P 才能跑 Go 程式碼
//
// 你會學到什麼：
//   1. 用 runtime 看見 G / M / P 的數量
//   2. GOMAXPROCS 對 CPU 密集工作的影響（實際量耗時）
//   3. 搶佔式排程：死迴圈也搶不走 CPU（Go 1.14+ 非同步搶佔）
//   4. syscall 時 P 交接：GOMAXPROCS=1 也會長出更多執行緒
//   5. 十萬個 goroutine 到底花多少記憶體
//   6. work stealing 與 GODEBUG=schedtrace 怎麼看（見 README）
//
// 執行方式：go run ./tutorials/43-gmp-scheduler
// 觀察排程器：go build -o gmp43 ./tutorials/43-gmp-scheduler && GODEBUG=schedtrace=200 ./gmp43
// ==========================================================================

package main // 宣告這是 main 套件

import ( // 匯入需要的標準函式庫
	"fmt"             // 格式化輸出
	"os"              // 建立暫存檔，用來做 fsync（系統呼叫）
	"runtime"         // 讀取 / 設定排程器相關資訊
	"runtime/metrics" // 讀取排程器即時指標（Go 1.26 有 G 狀態、執行緒數）
	"runtime/pprof"   // 讀取 threadcreate profile（建立過幾條 OS 執行緒）
	"sync"            // WaitGroup 等待 goroutine
	"sync/atomic"     // 原子操作：讓死迴圈能安全地被叫停
	"time"            // 計時
)

// ==========================================================================
// 1. 看見 G / M / P
// ==========================================================================
//
//   G 的數量：runtime.NumGoroutine()
//   P 的數量：runtime.GOMAXPROCS(0)（傳 0 = 只查詢不修改）
//   M 的數量：沒有直接的 API，可以用 pprof 的 threadcreate profile
//             看「建立過幾條執行緒」

// threadCount 回傳到目前為止 runtime 建立過的 OS 執行緒數量（≈ M 的數量，只增不減）
func threadCount() int { // 用 pprof 的 threadcreate profile 計算
	return pprof.Lookup("threadcreate").Count() // 每建立一條 M 就會記一筆
}

// demonstrateGMP 印出目前的 G / M / P 數量
func demonstrateGMP() { // 函式：示範 GMP 三個角色的數量
	fmt.Println("\n=== 1. 看見 G / M / P ===") // 印出標題

	// TS: 對應 os.availableParallelism()（或 os.cpus().length）；差別是 Node 的 JS 只會用到其中一顆，除非你自己開 worker
	fmt.Printf("CPU 核心數（runtime.NumCPU）     ：%d\n", runtime.NumCPU())      // 機器有幾個邏輯核心
	fmt.Printf("P 的數量（GOMAXPROCS）           ：%d\n", runtime.GOMAXPROCS(0)) // 預設 = 可用核心數
	// TS: Node 沒辦法列出「目前有幾個 pending Promise」；最接近的是 process.getActiveResourcesInfo()（列出 timer、socket 等資源）
	fmt.Printf("目前的 G（NumGoroutine）         ：%d\n", runtime.NumGoroutine()) // 只有 main 一個
	fmt.Printf("建立過的 M（threadcreate count）：%d\n", threadCount())            // runtime 自己會先開幾條（sysmon、GC 等）

	// TS: Node 的 JS 永遠只在「一條」主執行緒上跑；libuv 另外有一個 thread pool（預設 4 條，UV_THREADPOOL_SIZE）
	// 專門處理 fs、dns.lookup、部分 crypto/zlib。Go 則是 P 條執行緒「都在跑你的 Go 程式碼」
	var wg sync.WaitGroup          // 用來等 goroutine 結束
	release := make(chan struct{}) // 關閉這個 channel 就能一次放行所有 goroutine
	for i := 0; i < 1000; i++ {    // 開 1000 個 goroutine
		wg.Add(1)   // 登記一個
		go func() { // 啟動 G
			defer wg.Done() // 結束時通知
			<-release       // 卡在這裡等放行（G 進入等待狀態，不佔 M 也不佔 P）
		}()
	}
	fmt.Printf("開了 1000 個等待中的 goroutine 後 ：G=%d，但 M 只有 %d\n", runtime.NumGoroutine(), threadCount()) // G 暴增、M 不變
	close(release)                                                                                   // 放行
	wg.Wait()                                                                                        // 等全部結束
	fmt.Printf("全部結束後                       ：G=%d\n", runtime.NumGoroutine())                        // 回到 1
	fmt.Println("👉 觀察：G 可以有上千個，M 只有個位數；等待中的 G 不需要執行緒陪著等")                                            // 結論
}

// ==========================================================================
// 2. GOMAXPROCS 對 CPU 密集工作的影響
// ==========================================================================
//
// 同樣的計算量，切成 16 個 goroutine，分別在 P=1、P=2、P=4、P=NumCPU 下跑。
// P=1 時同一時間只有一個 G 在跑（並發但不平行）；P 越多，越能真正平行。

// burnCPU 做一段純 CPU 計算（不碰 I/O），回傳結果避免被編譯器優化掉
func burnCPU(n int) uint64 { // n 是迴圈次數
	var x uint64 = 1         // 初始值
	for i := 0; i < n; i++ { // 純計算迴圈
		x = x*6364136223846793005 + 1442695040888963407 // 線性同餘：便宜但不能被省略的運算
	}
	return x // 回傳結果
}

// runWithProcs 在指定的 GOMAXPROCS 下，用 16 個 goroutine 跑完固定工作量並回傳耗時
func runWithProcs(procs int) time.Duration { // procs = 這次要設定的 P 數量
	old := runtime.GOMAXPROCS(procs) // 設定新的 P 數量，回傳舊值
	defer runtime.GOMAXPROCS(old)    // 結束時還原

	const workers = 16             // 固定 16 個 goroutine
	const perWorker = 15_000_000   // 每個 goroutine 的工作量
	var wg sync.WaitGroup          // 等待全部完成
	var sink atomic.Uint64         // 收集結果，避免計算被優化掉
	start := time.Now()            // 開始計時
	for i := 0; i < workers; i++ { // 啟動 16 個 G
		wg.Add(1)   // 登記
		go func() { // 每個 G 做一樣多的事
			defer wg.Done()              // 完成通知
			sink.Add(burnCPU(perWorker)) // 做計算並累加結果
		}()
	}
	wg.Wait()                // 等全部做完
	_ = sink.Load()          // 讀一下結果（讓編譯器知道結果有被用到）
	return time.Since(start) // 回傳耗時
}

// demonstrateGOMAXPROCS 比較不同 P 數量下的耗時
func demonstrateGOMAXPROCS() { // 函式：示範 GOMAXPROCS 的效果
	fmt.Println("\n=== 2. GOMAXPROCS 對 CPU 密集工作的影響 ===") // 印出標題

	// TS: Node 要用多核心跑 CPU 計算，只能開 worker_threads（每個都是獨立 V8 isolate，資料用 postMessage 複製）
	// 或 cluster 多進程；Go 只要 P > 1，同一個程式的 goroutine 就會自動分到多個核心
	candidates := []int{1, 2, 4, runtime.NumCPU()} // 要測試的 P 數量
	base := time.Duration(0)                       // P=1 的耗時當基準
	for _, p := range candidates {                 // 逐一測試
		d := runWithProcs(p) // 跑一次並量時間
		if base == 0 {       // 第一次（P=1）
			base = d // 記下基準
		}
		fmt.Printf("GOMAXPROCS=%-3d 耗時 %-12v（約 P=1 的 %.1f 倍快）\n", p, d.Round(time.Millisecond), float64(base)/float64(d)) // 印出比較
	}
	fmt.Println("👉 觀察：CPU 密集工作的速度大致跟著 P 的數量成長，直到碰到實體核心數上限")                         // 結論
	fmt.Println("   （容器裡要注意：Go 1.25+ 在 Linux 會依 cgroup 的 CPU 限制自動調整預設 GOMAXPROCS）") // 補充
}

// ==========================================================================
// 3. 搶佔式排程：死迴圈也搶不走 CPU
// ==========================================================================
//
// 只有一個 P（GOMAXPROCS=1），讓一個 goroutine 跑「沒有任何函式呼叫的死迴圈」。
// Go 1.14 以前：這個迴圈沒有讓出點，main 會永遠拿不回 CPU（程式卡死）。
// Go 1.14 以後：runtime 的 sysmon 發現某個 G 連續跑超過約 10ms，
//              就送訊號（Unix 是 SIGURG，Windows 是暫停執行緒）強迫它讓出 P。

// demonstratePreemption 示範非同步搶佔
func demonstratePreemption() { // 函式：示範搶佔式排程
	fmt.Println("\n=== 3. 搶佔式排程（Preemption）===") // 印出標題

	old := runtime.GOMAXPROCS(1)  // 只留一個 P：同一時間只能跑一個 G
	defer runtime.GOMAXPROCS(old) // 結束時還原

	var stop atomic.Bool        // 叫停死迴圈用的旗標
	var spins atomic.Uint64     // 死迴圈最後轉了幾圈
	done := make(chan struct{}) // 死迴圈結束的通知

	go func() { // 霸佔 CPU 的 goroutine
		var n uint64       // 本地計數器
		for !stop.Load() { // 沒有任何函式呼叫的緊密迴圈（atomic.Load 會被編譯成單一指令）
			n++ // 一直加
		}
		spins.Store(n) // 被叫停後記下圈數
		close(done)    // 通知結束
	}()

	start := time.Now()               // 開始計時
	time.Sleep(20 * time.Millisecond) // main 去睡覺 → 唯一的 P 交給死迴圈
	waited := time.Since(start)       // 能執行到這行，代表 main 被排回來了
	stop.Store(true)                  // 叫停死迴圈
	<-done                            // 等它真的結束

	// TS: JS 沒有搶佔：while (true) {} 會讓整個 event loop 永遠卡住，setTimeout 的 callback 永遠不會執行
	fmt.Printf("main 想睡 20ms，實際 %v 後拿回 CPU（死迴圈已轉了約 %d 圈）\n", waited.Round(time.Millisecond), spins.Load()) // 印出結果
	fmt.Println("👉 觀察：即使只有一個 P、對手是死迴圈，main 還是被排回來了 → 這就是非同步搶佔")                                            // 結論
	fmt.Println("   延遲可能比 20ms 多一點：要等 sysmon 發現死迴圈跑太久（約 10ms 門檻）再把它踢下來")                                   // 補充
}

// ==========================================================================
// 4. syscall 時 P 交接（hand off）
// ==========================================================================
//
// G 呼叫會阻塞的系統呼叫（例如 fsync）時，整條 M 會被作業系統卡住。
// 如果 P 也跟著卡住，其他 G 就沒人跑了。所以 runtime 會：
//   1. M 進入 syscall 前標記「我要去等作業系統了」
//   2. sysmon 發現它卡太久（約 20µs 起跳），就把 P 從這條 M 身上拿走
//   3. 把 P 交給另一條（閒置或新建的）M，繼續跑其他 G
//   4. syscall 回來的 M 先試著搶回 P；搶不到就把 G 放進全域 run queue，自己去休息
// 結果：即使 GOMAXPROCS=1，同一時間也可能有很多 G 卡在 syscall、很多條 M 存在。

// demonstrateSyscallHandoff 示範 syscall 造成的 P 交接與 M 增加
func demonstrateSyscallHandoff() { // 函式：示範 syscall 時的 P 交接
	fmt.Println("\n=== 4. syscall 時 P 交接 ===") // 印出標題

	old := runtime.GOMAXPROCS(1)  // 只留一個 P，讓效果更明顯
	defer runtime.GOMAXPROCS(old) // 結束時還原

	const files = 16             // 16 個 WAL 檔
	const syncsPerFile = 5       // 每個檔寫入 + fsync 5 次
	buf := make([]byte, 256<<10) // 每次寫 256KB，讓 fsync 有東西要真的刷到磁碟

	// (a) 一個 goroutine 依序做完全部：所有 syscall 一個接一個
	start := time.Now()          // 開始計時
	for i := 0; i < files; i++ { // 依序處理 16 個檔
		writeAndSync(buf, syncsPerFile) // 寫入 + fsync
	}
	sequential := time.Since(start) // 依序版的耗時

	// (b) 16 個 goroutine 同時做（模擬很多筆訂單同時寫 WAL）
	var wg sync.WaitGroup        // 等待所有 goroutine
	start = time.Now()           // 重新計時
	for i := 0; i < files; i++ { // 啟動 16 個 G
		wg.Add(1)   // 登記
		go func() { // 每個 G 處理一個檔
			defer wg.Done()                 // 完成通知
			writeAndSync(buf, syncsPerFile) // 寫入 + fsync
		}()
	}
	wg.Wait()                       // 等全部做完
	concurrent := time.Since(start) // 並發版的耗時

	threads := []metrics.Sample{{Name: "/sched/threads/total:threads"}} // Go 1.26 的指標：目前存在的 OS 執行緒數
	metrics.Read(threads)                                               // 讀取指標

	// TS: Node 的 fs.fsync 會丟到 libuv thread pool（預設只有 4 條），pool 滿了後面的 fs 操作就排隊；
	// Go 是「哪個 M 卡在 syscall，就把它的 P 交給別的 M」，需要時才長新執行緒（上限預設 10000，debug.SetMaxThreads）
	fmt.Printf("GOMAXPROCS=1，%d 個檔 × %d 次（寫入 + fsync）\n", files, syncsPerFile)                                                    // 說明工作量
	fmt.Printf("  一個 goroutine 依序做：%v\n", sequential.Round(time.Millisecond))                                                     // 依序耗時
	fmt.Printf("  16 個 goroutine 同時做：%v（%.1f 倍快）\n", concurrent.Round(time.Millisecond), float64(sequential)/float64(concurrent)) // 並發耗時
	fmt.Printf("  目前 OS 執行緒（M）數量：%d\n", threads[0].Value.Uint64())                                                                // M 的數量
	fmt.Println("👉 觀察：P 只有 1 個，並發版卻比較快 → 代表多個 fsync 有「同時」在等磁碟")                                                                   // 結論
	fmt.Println("   如果 G 進 syscall 時還抱著 P 不放，其他 G 根本跑不了，兩種寫法的耗時就會一樣")                                                             // 反證
	fmt.Println("   （倍數取決於磁碟；很快的 SSD 差距較小，傳統硬碟或網路磁碟差距較大）")                                                                        // 補充
}

// writeAndSync 建立一個暫存檔，寫入 n 次並各 fsync 一次（模擬 WAL 落盤）
func writeAndSync(buf []byte, n int) { // buf = 每次要寫的資料
	f, err := os.CreateTemp("", "gmp-fsync-*.log") // 建立暫存檔
	if err != nil {                                // 建立失敗就略過
		return // 結束
	}
	defer os.Remove(f.Name()) // 結束時刪除暫存檔
	defer f.Close()           // 結束時關閉檔案（defer 後進先出：先關檔再刪除）
	for j := 0; j < n; j++ {  // 寫 n 次
		_, _ = f.Write(buf) // write 是 syscall
		_ = f.Sync()        // fsync：要等磁碟確認，是典型的阻塞 syscall
	}
}

// ==========================================================================
// 5. 十萬個 goroutine 要花多少記憶體？
// ==========================================================================

// demonstrateManyGoroutines 開十萬個 goroutine，量 stack 用掉多少記憶體
func demonstrateManyGoroutines() { // 函式：示範 goroutine 有多輕量
	fmt.Println("\n=== 5. 十萬個 goroutine ===") // 印出標題

	var before, after runtime.MemStats // 前後兩次記憶體快照
	runtime.ReadMemStats(&before)      // 記錄開始前的狀態

	const n = 100_000              // 十萬個
	var wg sync.WaitGroup          // 等待全部結束
	release := make(chan struct{}) // 放行用的 channel
	start := time.Now()            // 開始計時
	for i := 0; i < n; i++ {       // 啟動十萬個 G
		wg.Add(1)   // 登記
		go func() { // 每個 G 只是等著
			defer wg.Done() // 完成通知
			<-release       // 卡在 channel 上（不佔 M、不佔 P）
		}()
	}
	spawn := time.Since(start)     // 建立十萬個 G 花的時間
	runtime.ReadMemStats(&after)   // 記錄全部開好之後的狀態
	peak := runtime.NumGoroutine() // 當下的 G 數量
	threads := threadCount()       // 當下建立過的 M 數量
	close(release)                 // 全部放行
	wg.Wait()                      // 等全部結束

	stackMB := float64(after.StackInuse-before.StackInuse) / 1024 / 1024 // stack 增加的 MB
	perG := float64(after.StackInuse-before.StackInuse) / n              // 平均每個 G 的 stack 大小
	// TS: 十萬個 pending Promise 在 V8 裡也只是十萬個小物件，很便宜；但 Promise 沒有自己的 stack，
	// 不能「卡在函式中間」等待。goroutine 有自己的可成長 stack（起始只有幾 KB），所以能寫成同步阻塞的樣子
	fmt.Printf("建立 %d 個 goroutine 花了 %v，同時存在的 G=%d，M 只有 %d 條\n", n, spawn.Round(time.Millisecond), peak, threads) // 印出數量
	fmt.Printf("stack 增加約 %.1f MB，平均每個 goroutine %.1f KB\n", stackMB, perG/1024)                                  // 印出記憶體
	fmt.Println("👉 觀察：OS 執行緒的 stack 通常以 MB 計；goroutine 起始只要幾 KB，而且會依需要自動長大 / 縮小")                                 // 結論
}

// ==========================================================================
// 主程式
// ==========================================================================

func main() { // 程式進入點
	fmt.Println("==========================================") // 分隔線
	fmt.Println(" 第四十三課：GMP 排程器")                             // 標題
	fmt.Println("==========================================") // 分隔線

	demonstrateGMP()            // 示範 1：看見 G / M / P
	demonstrateGOMAXPROCS()     // 示範 2：GOMAXPROCS 與耗時
	demonstratePreemption()     // 示範 3：搶佔式排程
	demonstrateSyscallHandoff() // 示範 4：syscall 時 P 交接
	demonstrateManyGoroutines() // 示範 5：十萬個 goroutine

	fmt.Println("\n==========================================")                                          // 分隔線
	fmt.Println(" 教學完成！")                                                                                // 結尾
	fmt.Println("==========================================")                                            // 分隔線
	fmt.Println("💡 進階：go build -o gmp43 ./tutorials/43-gmp-scheduler && GODEBUG=schedtrace=200 ./gmp43") // 提示 schedtrace
	fmt.Println("   每秒印一行排程器狀態（P 數、閒置 P、執行緒數、全域與各 P 的 run queue 長度）")                                    // 說明
}
