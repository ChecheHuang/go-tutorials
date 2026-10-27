// ==========================================================================
// 第四十四課：垃圾回收器（Garbage Collector）
// ==========================================================================
//
// Go 的 GC 一句話：並行（concurrent）、三色標記清除（tri-color mark & sweep）、
//                 不分代（non-generational）、不搬移物件（non-moving）。
//
//   標記（mark）：從「根」（全域變數、每個 goroutine 的 stack）出發，
//                 把還找得到的物件塗黑；找不到的就是垃圾
//   清除（sweep）：把沒被塗黑的物件所佔的空間收回來重複使用
//   並行：標記的大部分工作跟你的程式「同時」進行，只有兩次很短的 STW
//   write barrier：標記期間你的程式改了指標，runtime 會順手補記一筆，
//                  確保「還在用的物件」不會被誤當成垃圾
//
// （Go 1.26 預設啟用 Green Tea GC：以記憶體頁為單位批次掃描小物件，
//   改善 CPU 快取命中；但上面這些基本性質都沒變。）
//
// 你會學到什麼：
//   1. runtime.ReadMemStats 各欄位怎麼讀
//   2. GOGC（debug.SetGCPercent）對 GC 次數、停頓、heap 大小的影響
//   3. GOMEMLIMIT（debug.SetMemoryLimit）：記憶體軟上限
//   4. 物件沒人引用 → 被 GC 收走（weak.Pointer、runtime.AddCleanup）
//   5. 少製造垃圾 = 少 GC（為下一課逃逸分析鋪路）
//
// 執行方式：go run ./tutorials/44-garbage-collector
// 看 GC 日誌：go build -o gc44 ./tutorials/44-garbage-collector && GODEBUG=gctrace=1 ./gc44
// ==========================================================================

package main // 宣告這是 main 套件

import ( // 匯入需要的標準函式庫
	"fmt"             // 格式化輸出
	"runtime"         // ReadMemStats、GC、AddCleanup
	"runtime/debug"   // SetGCPercent、SetMemoryLimit
	"runtime/metrics" // 低成本讀取 heap 大小（不會 STW）
	"time"            // 計時
	"weak"            // 弱指標（Go 1.24+）：不會阻止物件被回收
)

// mb 把 byte 數轉成 MB（方便閱讀）
func mb(b uint64) float64 { // 輸入 byte 數
	return float64(b) / 1024 / 1024 // 回傳 MB
}

// ==========================================================================
// 1. ReadMemStats：GC 的體檢報告
// ==========================================================================

// demonstrateMemStats 印出 MemStats 中最常用的欄位
func demonstrateMemStats() { // 函式：示範 ReadMemStats
	fmt.Println("\n=== 1. runtime.ReadMemStats ===") // 印出標題

	garbage := make([][]byte, 0, 1000) // 先製造一些資料
	for i := 0; i < 1000; i++ {        // 1000 塊
		garbage = append(garbage, make([]byte, 4096)) // 每塊 4KB
	}
	_ = garbage // 避免未使用警告

	var m runtime.MemStats   // MemStats 結構
	runtime.ReadMemStats(&m) // 讀取（注意：這會短暫 STW，不要在熱路徑上高頻呼叫）

	// TS: Node 的 process.memoryUsage() 會給 rss / heapTotal / heapUsed / external，概念上對應下面幾欄
	fmt.Printf("HeapAlloc    = %6.2f MB  // heap 上「還活著＋還沒被清掉」的物件大小（≈ heapUsed）\n", mb(m.HeapAlloc))   // 目前 heap 物件
	fmt.Printf("HeapInuse    = %6.2f MB  // 正在使用中的 span（記憶體頁）總大小\n", mb(m.HeapInuse))                 // 使用中的 span
	fmt.Printf("HeapSys      = %6.2f MB  // 向作業系統要來給 heap 用的記憶體（≈ heapTotal）\n", mb(m.HeapSys))       // heap 向 OS 要的
	fmt.Printf("Sys          = %6.2f MB  // Go runtime 向 OS 要的全部記憶體（heap + stack + 其他）\n", mb(m.Sys)) // 全部
	fmt.Printf("NextGC       = %6.2f MB  // heap 長到這裡就觸發下一輪 GC（由 GOGC 決定）\n", mb(m.NextGC))           // 下一次 GC 目標
	fmt.Printf("NumGC        = %d          // 到目前為止完成幾輪 GC\n", m.NumGC)                               // GC 次數
	fmt.Printf("PauseTotalNs = %v      // 所有 STW 停頓加總\n", time.Duration(m.PauseTotalNs))              // 總停頓
	fmt.Printf("GCCPUFraction= %.4f      // 程式啟動以來 GC 用掉的 CPU 比例\n", m.GCCPUFraction)                 // GC CPU 比例
}

// ==========================================================================
// 2. GOGC：用空間換時間的旋鈕
// ==========================================================================
//
// GOGC=100（預設）的意思：上一輪 GC 結束後活著的 heap 是 L，
//   等 heap 長到 L × (1 + 100/100) = 2L 時，開始下一輪 GC。
//   GOGC=50  → 長到 1.5L 就收（GC 更頻繁、記憶體更省）
//   GOGC=400 → 長到 5L 才收（GC 更少、記憶體更多）
//   GOGC=off → 不自動 GC（除非碰到 GOMEMLIMIT）

// liveSet 模擬「一直活著」的資料（像快取、連線池），讓 GC 每輪都要掃它
var liveSet [][]byte // 全域變數 = GC 的根，掛在這裡的東西一定活著

// heapObjects 用 runtime/metrics 讀目前 heap 物件大小（比 ReadMemStats 便宜，不會 STW）
func heapObjects(s []metrics.Sample) uint64 { // s 是重複使用的取樣 slice
	metrics.Read(s)            // 讀取指標
	return s[0].Value.Uint64() // 回傳 byte 數
}

// gcRun 是一次實驗的結果
type gcRun struct { // 每個欄位都是這次實驗量到的數字
	label    string        // 設定名稱
	numGC    uint32        // 這段期間跑了幾輪 GC
	pause    time.Duration // 這段期間 STW 停頓總和
	peakHeap uint64        // 這段期間看到的最大 heap
	elapsed  time.Duration // 總耗時
}

// churn 製造大量短命垃圾：一邊分配新東西，一邊替換 liveSet 裡的舊東西
func churn(label string) gcRun { // label 只是用來印出
	liveSet = make([][]byte, 8_000) // 約 8MB 的長命資料
	for i := range liveSet {        // 填滿
		liveSet[i] = make([]byte, 1024) // 每塊 1KB
	}
	runtime.GC() // 先做一次完整 GC，讓每組實驗起點相同

	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}} // 要讀的指標
	var before, after runtime.MemStats                                       // 前後快照
	runtime.ReadMemStats(&before)                                            // 實驗前

	var peak uint64                // 觀察到的最大 heap
	var sink []byte                // 讓短命垃圾不會被編譯器優化掉
	start := time.Now()            // 開始計時
	for i := 0; i < 150_000; i++ { // 總共分配約 150MB
		sink = make([]byte, 1024) // 1KB 短命垃圾（下一圈就沒人引用了）
		if i%10 == 0 {            // 每 10 次
			liveSet[i%len(liveSet)] = sink // 替換一塊長命資料（舊的那塊變垃圾）
		}
		if i%2_000 == 0 { // 每 2000 次取樣一次 heap 大小
			peak = max(peak, heapObjects(sample)) // 記錄最大值
		}
	}
	elapsed := time.Since(start) // 結束計時
	_ = sink                     // 使用 sink
	runtime.ReadMemStats(&after) // 實驗後

	return gcRun{ // 回傳差值
		label:    label,                                                   // 名稱
		numGC:    after.NumGC - before.NumGC,                              // GC 輪數
		pause:    time.Duration(after.PauseTotalNs - before.PauseTotalNs), // 停頓總和
		peakHeap: peak,                                                    // 最大 heap
		elapsed:  elapsed,                                                 // 耗時
	}
}

// printRun 印出一次實驗的結果
func printRun(r gcRun) { // 統一格式
	fmt.Printf("%-24s GC %4d 輪 | STW 停頓合計 %-10v | heap 峰值 %6.1f MB | 耗時 %v\n", // 一行一組
		r.label, r.numGC, r.pause.Round(time.Microsecond), mb(r.peakHeap), r.elapsed.Round(time.Millisecond)) // 欄位
}

// demonstrateGOGC 比較不同 GOGC 的效果
func demonstrateGOGC() { // 函式：示範 GOGC
	fmt.Println("\n=== 2. GOGC（debug.SetGCPercent）===") // 印出標題

	// TS: V8 沒有對應 GOGC 的單一旋鈕；它是分代 GC（新生代 Scavenger 頻繁小收、老生代 Mark-Compact），
	// 能調的主要是 --max-semi-space-size（新生代大小）與 --max-old-space-size（老生代上限）
	for _, pct := range []int{25, 100, 400, -1} { // 四種設定
		old := debug.SetGCPercent(pct)       // 設定 GOGC，回傳舊值
		label := fmt.Sprintf("GOGC=%d", pct) // 標籤
		if pct < 0 {                         // -1 代表關閉
			label = "GOGC=off" // 改成好讀的名字
		}
		printRun(churn(label))  // 跑實驗並印出
		debug.SetGCPercent(old) // 還原
	}
	liveSet = nil // 釋放長命資料
	runtime.GC()  // 收乾淨，避免影響下一段

	fmt.Println("👉 觀察：GOGC 越大 → GC 輪數越少、heap 峰值越高；GOGC=off 完全不收，heap 一路長上去")               // 結論
	fmt.Println("   STW 停頓通常只有微秒到毫秒等級：大部分標記工作是跟程式並行做的")                                    // 補充
	fmt.Println("   （Windows 上 runtime 的計時精度約 0.5ms，很短的停頓會顯示成 0s；Linux / macOS 會看到微秒級數字）") // 平台差異
}

// ==========================================================================
// 3. GOMEMLIMIT：記憶體軟上限（Go 1.19+）
// ==========================================================================
//
// GOMEMLIMIT 告訴 runtime：「整個 Go runtime 的記憶體盡量不要超過這個數字」。
// 接近上限時 GC 會變得更積極（就算 GOGC 說還不用收）。
// 常見組合：容器記憶體 1GiB → GOMEMLIMIT=900MiB（留餘裕），GOGC 維持預設或調大。
// 經典技巧：GOGC=off + GOMEMLIMIT=X → 「平常不 GC，快滿了才收」。
//
// 注意：它是「軟」上限。活著的資料真的超過上限時，Go 不會像 V8 一樣直接崩潰，
// 而是持續努力 GC（GC 的 CPU 用量有上限保護，約 50%），最後可能被 OS / 容器 OOM kill。

// demonstrateMemoryLimit 示範 GOGC=off + GOMEMLIMIT
func demonstrateMemoryLimit() { // 函式：示範 GOMEMLIMIT
	fmt.Println("\n=== 3. GOMEMLIMIT（debug.SetMemoryLimit）===") // 印出標題

	// TS: node --max-old-space-size=512 是「硬」上限：老生代超過就 FATAL ERROR: ... JavaScript heap out of memory，
	// 程式直接結束；GOMEMLIMIT 是「軟」目標，runtime 會更努力 GC 來守住它，而不是主動讓程式崩潰
	oldPct := debug.SetGCPercent(-1)           // 關掉比例觸發
	oldLimit := debug.SetMemoryLimit(40 << 20) // 設定上限 40MiB（會回傳舊值）
	printRun(churn("GOGC=off + 上限 40MiB"))     // 跑同樣的實驗
	debug.SetMemoryLimit(oldLimit)             // 還原上限（預設是 math.MaxInt64 = 不限制）
	debug.SetGCPercent(oldPct)                 // 還原 GOGC
	liveSet = nil                              // 釋放
	runtime.GC()                               // 收乾淨

	fmt.Println("👉 觀察：GOGC=off 但有上限時，平常不收，快碰到上限才收；GC 輪數比 GOGC=25 少很多")                         // 結論
	fmt.Println("   heap 峰值會比 40MiB 低一截：上限算的是 runtime 全部記憶體（heap、stack、metadata…），不只 heap 物件") // 補充
	fmt.Println("   適合「記憶體預算固定、想把 GC CPU 降到最低」的服務；上限設太小會讓 GC 跑不停")                             // 補充
}

// ==========================================================================
// 4. 沒人引用的物件會被收走
// ==========================================================================

// Ticket 模擬一張票（只是用來示範回收）
type Ticket struct { // 一個普通的 struct
	ID      int        // 票號
	payload [4096]byte // 讓物件大一點，一定會配置在 heap
}

// demonstrateReachability 用弱指標和 AddCleanup 觀察「物件被回收」
func demonstrateReachability() { // 函式：示範可達性
	fmt.Println("\n=== 4. 可達性：找不到的物件才是垃圾 ===") // 印出標題

	t := &Ticket{ID: 42}         // 建立一張票（強引用）
	wp := weak.Make(t)           // 建立弱指標：記得它在哪，但「不算」引用它
	cleaned := make(chan int, 1) // 收到清理通知的 channel
	// AddCleanup：物件被回收後，runtime 會在背景呼叫這個函式（Go 1.24+，取代 SetFinalizer）
	runtime.AddCleanup(t, func(id int) { cleaned <- id }, t.ID) // 注意：第三個參數不能是 t 本身，否則永遠回收不了

	// TS: 對應 global.gc()，但 Node 要用 node --expose-gc 啟動才有；Go 的 runtime.GC() 隨時可呼叫（會阻塞到這輪完成）
	runtime.GC()                                                     // 第一次 GC
	fmt.Printf("還有強引用時 GC 後：weak.Value() = %v\n", wp.Value() != nil) // t 還在用 → 不會被收
	runtime.KeepAlive(t)                                             // 明確告訴編譯器：t 至少活到這一行

	t = nil                                                          // 拿掉唯一的強引用 → 從根出發再也找不到它
	runtime.GC()                                                     // 第二次 GC
	fmt.Printf("拿掉強引用後 GC 後：weak.Value() = %v\n", wp.Value() != nil) // 已被回收 → nil

	// TS: 對應 JS 的 WeakRef 與 FinalizationRegistry：new WeakRef(obj).deref() 回收後變 undefined；
	// registry.register(obj, heldValue) 回收後收到 heldValue。兩邊都不保證「何時」執行，不能拿來關檔案或釋放鎖
	select { // 等清理函式執行（它在背景 goroutine 跑，不是 GC 當下立刻跑）
	case id := <-cleaned: // 收到通知
		fmt.Printf("AddCleanup 收到通知：Ticket #%d 已被回收\n", id) // 印出
	case <-time.After(time.Second): // 最多等 1 秒
		fmt.Println("AddCleanup 還沒執行（它不保證一定會跑，正式程式不要依賴它）") // 說明
	}
	fmt.Println("👉 觀察：GC 只看「從根出發找不找得到」，跟你有沒有 nil 掉每個欄位無關") // 結論
}

// ==========================================================================
// 5. 少製造垃圾 = 少 GC
// ==========================================================================

// demonstrateLessGarbage 比較「每次分配新的」vs「重複使用同一塊」
func demonstrateLessGarbage() { // 函式：示範減少分配
	fmt.Println("\n=== 5. 少製造垃圾 = 少 GC ===") // 印出標題

	var before, after runtime.MemStats // 前後快照
	var sink byte                      // 讓計算結果被使用

	runtime.ReadMemStats(&before)  // 開始前
	for i := 0; i < 100_000; i++ { // 十萬次
		buf := make([]byte, 8192) // 每次都要新的 8KB（逃逸到 heap 就是垃圾）
		buf[i%8192] = byte(i)     // 用一下
		sink += buf[0]            // 讀一下
		keep = buf                // 存到全域，確保真的配置在 heap（模擬真實程式把 buf 傳出去）
	}
	runtime.ReadMemStats(&after)                                                                                           // 結束後
	fmt.Printf("每次 make 新 buffer：分配 %6.1f MB，GC %d 輪\n", mb(after.TotalAlloc-before.TotalAlloc), after.NumGC-before.NumGC) // 印出

	runtime.ReadMemStats(&before)  // 開始前
	buf := make([]byte, 8192)      // 只配置一次
	for i := 0; i < 100_000; i++ { // 十萬次
		clear(buf)            // 清掉重用（Go 1.21+ 內建 clear）
		buf[i%8192] = byte(i) // 用一下
		sink += buf[0]        // 讀一下
		keep = buf            // 同樣存到全域
	}
	runtime.ReadMemStats(&after)                                                                                       // 結束後
	fmt.Printf("重複使用同一塊     ：分配 %6.1f MB，GC %d 輪\n", mb(after.TotalAlloc-before.TotalAlloc), after.NumGC-before.NumGC) // 印出
	_ = sink                                                                                                           // 使用 sink

	// TS: V8 的新生代 Scavenger 對「很快死掉的小物件」非常便宜（只複製活的）；Go 沒有分代，
	// 每輪 GC 都要標記整個 heap 的活物件，所以「少分配」在 Go 是更直接的優化手段
	fmt.Println("👉 觀察：GC 的工作量跟「分配速度」成正比；少分配 → GC 輪數直接下降（下一課教你怎麼做到）") // 結論
}

// keep 讓 buffer 逃逸到 heap（示範用）
var keep []byte // 全域變數

// ==========================================================================
// 主程式
// ==========================================================================

func main() { // 程式進入點
	fmt.Println("==========================================") // 分隔線
	fmt.Println(" 第四十四課：垃圾回收器（GC）")                           // 標題
	fmt.Println("==========================================") // 分隔線

	demonstrateMemStats()     // 示範 1：ReadMemStats
	demonstrateGOGC()         // 示範 2：GOGC
	demonstrateMemoryLimit()  // 示範 3：GOMEMLIMIT
	demonstrateReachability() // 示範 4：可達性與回收
	demonstrateLessGarbage()  // 示範 5：少製造垃圾

	fmt.Println("\n==========================================") // 分隔線
	fmt.Println(" 教學完成！")                                       // 結尾
	fmt.Println("==========================================")   // 分隔線
	// TS: 對應 node --trace-gc app.js（每次 Scavenge / Mark-Compact 印一行）
	fmt.Println("💡 進階：go build -o gc44 ./tutorials/44-garbage-collector && GODEBUG=gctrace=1 ./gc44") // 提示 gctrace
	fmt.Println("   每輪 GC 印一行：耗時、CPU、heap 前→後→存活、下一輪目標（README 有逐欄解釋）")                                // 說明
}
