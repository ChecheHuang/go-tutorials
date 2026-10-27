// ==========================================================================
// 第四十五課：逃逸分析與記憶體配置（Escape Analysis）
// ==========================================================================
//
// Go 的變數放在哪裡，不是你決定的，是「編譯器」決定的：
//
//   stack（堆疊）：函式回傳時整塊自動收掉，配置幾乎免費，GC 完全不用管
//   heap（堆積）  ：活得比函式久的東西放這裡，要等 GC 來掃、來回收
//
// 編譯器在編譯時做「逃逸分析」：如果它能證明某個值不會在函式結束後
// 還被別人用到，就放 stack；證明不了（逃逸了），就放 heap。
//
// 你會學到什麼：
//   1. 常見的逃逸原因：回傳指標、存進 interface、閉包捕獲、大小未知的 slice
//   2. 用 go build -gcflags=-m 看編譯器的決定（README 有輸出逐行解讀）
//   3. 減少配置的技巧：預先配置容量、strings.Builder、string↔[]byte、sync.Pool
//   4. 用 testing.Benchmark 量 allocs/op 驗證（不用另外寫 _test.go）
//
// 執行方式：go run ./tutorials/45-escape-analysis
// 看逃逸分析：go build -gcflags=-m -o /dev/null ./tutorials/45-escape-analysis（PowerShell 用 -o NUL）
// ==========================================================================

package main // 宣告這是 main 套件

import ( // 匯入需要的標準函式庫
	"bytes"   // bytes.Buffer：給 sync.Pool 示範用
	"flag"    // 設定 testing 的 benchtime 旗標
	"fmt"     // 格式化輸出
	"strconv" // 數字轉字串
	"strings" // strings.Builder
	"sync"    // sync.Pool
	"testing" // testing.Benchmark：在 main 裡直接跑 benchmark
)

// ==========================================================================
// 1. 逃逸的四種常見原因
// ==========================================================================

// Point 是一個小 struct（16 bytes）
type Point struct { // 兩個 int
	X, Y int // 座標
}

// newPointValue 回傳「值」：呼叫端拿到的是一份複製，原本的可以留在 stack
//
//go:noinline
func newPointValue(x, y int) Point { // 回傳值
	p := Point{X: x, Y: y} // 在 stack 上建立
	return p               // 複製一份給呼叫端
}

// newPointPtr 回傳「指標」：p 必須在函式結束後還活著 → 逃逸到 heap
//
//go:noinline
func newPointPtr(x, y int) *Point { // 回傳指標
	p := Point{X: x, Y: y} // -gcflags=-m 會說：moved to heap: p
	return &p              // 把位址交出去
}

// sinkAny 是全域的 interface 變數，存進去的東西一定活得比函式久
var sinkAny any // 全域變數

// storeInInterface 把 int 存進 interface：interface 需要一個指向資料的指標 → 值被「裝箱」到 heap
//
//go:noinline
func storeInInterface(n int) { // 參數 n
	sinkAny = n // -gcflags=-m 會說：n escapes to heap
}

// makeCounter 回傳一個閉包，閉包捕獲了 count → count 必須活得比 makeCounter 久 → 逃逸
//
//go:noinline
func makeCounter() func() int { // 回傳函式
	count := 0          // -gcflags=-m 會說：moved to heap: count
	return func() int { // 閉包捕獲 count（以參考方式）
		count++      // 修改外層變數
		return count // 回傳目前值
	}
}

// sumWithClosure 的閉包只在函式內部呼叫，不會逃逸 → 全部在 stack
//
//go:noinline
func sumWithClosure(n int) int { // 計算 0..n-1 的和
	total := 0                        // 不會逃逸
	add := func(v int) { total += v } // 閉包沒有被傳出去（-m 顯示它被 inline 掉了，total 也留在 stack）
	for i := 0; i < n; i++ {          // 迴圈
		add(i) // 呼叫閉包
	}
	return total // 回傳結果
}

// fixedSlice 用常數大小建立 slice：編譯器知道大小（64KB 以內），可以放 stack
//
//go:noinline
func fixedSlice() int { // 回傳總和
	buf := make([]int, 128) // 大小是常數：make([]int, 128) does not escape
	for i := range buf {    // 填值
		buf[i] = i // 寫入
	}
	return buf[127] // 回傳最後一個
}

// dynamicSlice 用變數大小建立 slice：編譯時不知道多大，stack frame 沒辦法預留空間
//
// Go 1.24 以前：-gcflags=-m 直接說 make([]int, n) escapes to heap
// Go 1.25 以後：-m 會說 does not escape，因為編譯器在 stack 上預留一塊 32 bytes 的小緩衝，
//
//	執行時 n 夠小（≤ 32 bytes）就用它；超過還是得向 heap 要 → allocs/op 仍是 1
//
// 所以「does not escape」不等於「一定 0 配置」，最後還是要用 benchmark 驗證。
//
//go:noinline
func dynamicSlice(n int) int { // n 在執行期才知道
	buf := make([]int, n) // Go 1.26 的 -m：make([]int, n) does not escape（但 n 大時仍在 heap）
	for i := range buf {  // 填值
		buf[i] = i // 寫入
	}
	return buf[n-1] // 回傳最後一個
}

// ==========================================================================
// 2. 減少配置的技巧
// ==========================================================================

// appendNoCap 不預先配置容量：append 一路擴容，每次擴容都要重新配置 + 複製
//
//go:noinline
func appendNoCap(n int) []int { // 回傳 slice（會逃逸，這是必要的）
	var s []int              // 容量 0
	for i := 0; i < n; i++ { // 逐一 append
		s = append(s, i) // 容量不夠就擴容（約 1.25～2 倍）
	}
	return s // 回傳
}

// appendWithCap 預先配置容量：只配置一次
//
//go:noinline
func appendWithCap(n int) []int { // 回傳 slice
	s := make([]int, 0, n)   // 一次要足夠的容量
	for i := 0; i < n; i++ { // 逐一 append
		s = append(s, i) // 不會擴容
	}
	return s // 回傳
}

// concatPlus 用 += 串字串：Go 字串不可變，每次都產生新字串
//
//go:noinline
func concatPlus(n int) string { // 串 n 個數字
	s := ""                  // 空字串
	for i := 0; i < n; i++ { // 迴圈
		s += strconv.Itoa(i) // 每次都配置一個新字串並複製舊內容
	}
	return s // 回傳
}

// concatBuilder 用 strings.Builder 並先 Grow：通常只要配置一次
//
//go:noinline
func concatBuilder(n int) string { // 串 n 個數字
	var b strings.Builder    // Builder 內部是 []byte
	b.Grow(n * 3)            // 預估長度，先要好空間
	for i := 0; i < n; i++ { // 迴圈
		b.WriteString(strconv.Itoa(i)) // 寫進 buffer（小數字的 Itoa 不配置）
	}
	return b.String() // String() 不複製，直接把 buffer 當字串回傳
}

// lookupTable 用來示範 map[string] 查詢
var lookupTable = map[string]int{"ticket-0001": 1, "ticket-0002": 2} // 兩筆資料

// lookupWithCopy 先把 []byte 轉成 string 變數再查：轉換會複製一份（這裡會逃逸到 heap）
//
//go:noinline
func lookupWithCopy(key []byte) int { // key 是 []byte
	k := string(key)      // 複製 bytes → 新字串（存起來就需要配置）
	sinkString = k        // 模擬「把字串存起來」，強迫它配置在 heap
	return lookupTable[k] // 查詢
}

// sinkString 讓字串逃逸（示範用）
var sinkString string // 全域變數

// lookupNoCopy 直接寫 m[string(b)]：編譯器認得這個寫法，不會配置
//
//go:noinline
func lookupNoCopy(key []byte) int { // key 是 []byte
	return lookupTable[string(key)] // 特例優化：map 查詢時的轉換不複製
}

// bufPool 是共用的 bytes.Buffer 回收箱
var bufPool = sync.Pool{ // sync.Pool：暫存可重複使用的物件
	New: func() any { return new(bytes.Buffer) }, // 池子空了就新建一個
}

// renderNoPool 每次都 new 一個 buffer
//
//go:noinline
func renderNoPool(id int) int { // 回傳長度
	buf := new(bytes.Buffer) // 每次新的 buffer（內部的 []byte 也要從頭長大）
	writeTicket(buf, id)     // 寫入內容
	sinkBuf = buf            // 模擬把 buffer 交給別人（例如寫到 response）
	return buf.Len()         // 回傳長度
}

// writeTicket 把一張票的內容寫進 buffer（兩個版本共用，確保比較公平）
func writeTicket(buf *bytes.Buffer, id int) { // buf 是要寫入的 buffer
	buf.WriteString("ticket-")        // 寫入前綴
	buf.WriteString(strconv.Itoa(id)) // 寫入編號
	for i := 0; i < 200; i++ {        // 加一些內容，讓 buffer 需要長大
		buf.WriteByte('-') // 逐字寫入
	}
}

// sinkBuf 讓 buffer 逃逸（示範用）
var sinkBuf *bytes.Buffer // 全域變數

// renderWithPool 從 sync.Pool 借 buffer，用完還回去
//
//go:noinline
func renderWithPool(id int) int { // 回傳長度
	buf := bufPool.Get().(*bytes.Buffer) // 借一個（可能是之前還回來的）
	buf.Reset()                          // 一定要清空！上一個人留下的內容還在
	writeTicket(buf, id)                 // 寫入內容（buffer 之前長大過，容量夠就不用再配置）
	n := buf.Len()                       // 記下長度
	bufPool.Put(buf)                     // 還回去（之後不能再用 buf）
	return n                             // 回傳長度
}

// ==========================================================================
// 3. 用 testing.Benchmark 驗證
// ==========================================================================

// sinkInt 讓結果被使用，避免編譯器把整個呼叫優化掉
var sinkInt int // 全域變數

// benchCase 是一組 benchmark
type benchCase struct { // 名稱 + 函式
	name string             // 顯示名稱
	fn   func(b *testing.B) // benchmark 本體
}

// runBenchmarks 執行一組 benchmark 並印成表格
func runBenchmarks(title string, cases []benchCase) { // title 是段落標題
	fmt.Printf("\n--- %s ---\n", title)                                   // 小標題
	fmt.Printf("%10s %8s %10s  %s\n", "ns/op", "B/op", "allocs/op", "名稱") // 表頭（名稱放最後，中文才不會把欄位擠歪）
	for _, c := range cases {                                             // 逐一執行
		r := testing.Benchmark(c.fn)        // 執行 benchmark（會自動決定跑幾次）
		fmt.Printf("%10.1f %8d %10d  %s\n", // 一行一個結果
			float64(r.T.Nanoseconds())/float64(r.N), // 每次耗時
			r.AllocedBytesPerOp(),                   // 每次配置幾 bytes
			r.AllocsPerOp(),                         // 每次配置幾次
			c.name)                                  // 名稱
	}
}

// demonstrateEscapes 比較會逃逸 / 不會逃逸的寫法
func demonstrateEscapes() { // 函式：示範逃逸原因
	fmt.Println("\n=== 1. 逃逸的常見原因（allocs/op = 每次呼叫配置幾次 heap）===") // 印出標題

	// TS: V8 也有逃逸分析（TurboFan 會把不逃逸的物件「純量替換」掉），但那是 JIT 執行期的優化，
	// 你無法事先查詢、也無法保證；Go 是編譯期決定，用 -gcflags=-m 就能看到每個變數的去向
	// TS: JS 的物件一律是參考、一定在 heap（只有小整數 Smi 直接存在值裡）；
	// Go 的 struct 是「值」，回傳值就是複製一份，可以完全不碰 heap
	runBenchmarks("回傳值 vs 回傳指標", []benchCase{ // 第一組
		{"newPointValue（回傳值）", func(b *testing.B) { // 回傳值
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // Go 1.24+ 的 benchmark 迴圈寫法
				p := newPointValue(1, 2) // 呼叫
				sinkInt += p.X           // 使用結果
			}
		}},
		{"newPointPtr（回傳指標）", func(b *testing.B) { // 回傳指標
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				p := newPointPtr(1, 2) // 呼叫
				sinkInt += p.X         // 使用結果
			}
		}},
	})

	runBenchmarks("存進 interface", []benchCase{ // 第二組
		{"storeInInterface(1000)", func(b *testing.B) { // 存進 interface
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				storeInInterface(1000) // 1000 會被裝箱到 heap
			}
		}},
		{"storeInInterface(7)（0～255 特例）", func(b *testing.B) { // 小整數
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				storeInInterface(7) // runtime 內建 0～255 的靜態表，不用配置
			}
		}},
	})

	runBenchmarks("閉包捕獲", []benchCase{ // 第三組
		{"makeCounter（閉包被回傳）", func(b *testing.B) { // 閉包逃逸
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				c := makeCounter() // count 和閉包本身都在 heap
				sinkInt += c()     // 呼叫一次
			}
		}},
		{"sumWithClosure（閉包只在內部用）", func(b *testing.B) { // 閉包不逃逸
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += sumWithClosure(10) // 全在 stack
			}
		}},
	})

	runBenchmarks("slice 大小已知 vs 未知", []benchCase{ // 第四組
		{"fixedSlice（make 常數 128）", func(b *testing.B) { // 常數大小
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += fixedSlice() // 在 stack
			}
		}},
		{"dynamicSlice（make 變數 n=128）", func(b *testing.B) { // 變數大小
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += dynamicSlice(128) // 1024 bytes，超過 32 bytes 小緩衝 → heap
			}
		}},
		{"dynamicSlice（make 變數 n=4）", func(b *testing.B) { // 變數大小但很小
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += dynamicSlice(4) // 32 bytes，剛好放得進 stack 小緩衝（Go 1.25+）
			}
		}},
	})
}

// demonstrateTechniques 比較減少配置的技巧
func demonstrateTechniques() { // 函式：示範優化技巧
	fmt.Println("\n=== 2. 減少配置的技巧 ===") // 印出標題

	// TS: JS 習慣直接 push；new Array(n) 會建立「有洞的」(holey) 陣列，V8 對它的優化反而較差。
	// Go 的 make([]T, 0, n) 只是先要好容量、長度仍是 0，是標準做法
	runBenchmarks("slice 預先配置容量（1000 個元素）", []benchCase{ // 第一組
		{"appendNoCap", func(b *testing.B) { // 沒有預先配置
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += len(appendNoCap(1000)) // 會擴容很多次
			}
		}},
		{"appendWithCap", func(b *testing.B) { // 預先配置
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += len(appendWithCap(1000)) // 只配置一次
			}
		}},
	})

	// TS: V8 的字串 += 內部用 rope（ConsString）延後複製，所以 JS 迴圈裡 += 通常不慢；
	// Go 字串不可變、沒有 rope，+= 每次都配置新字串並複製全部內容
	runBenchmarks("字串串接（100 個數字）", []benchCase{ // 第二組
		{"concatPlus（+=）", func(b *testing.B) { // +=
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkString = concatPlus(100) // 每圈 + 一次配置
			}
		}},
		{"concatBuilder（Builder+Grow）", func(b *testing.B) { // Builder
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkString = concatBuilder(100) // 約一次配置
			}
		}},
	})

	// TS: JS 的 string 和 Uint8Array 是兩種完全不同的東西，互轉要 TextEncoder / TextDecoder，一定會複製；
	// Go 的 string ↔ []byte 一般也會複製，但編譯器對幾種寫法有免複製的特例
	runBenchmarks("string ↔ []byte 轉換", []benchCase{ // 第三組
		{"lookupWithCopy（k := string(b)）", func(b *testing.B) { // 先轉再查
			key := []byte("ticket-0002") // 查詢用的 key
			b.ReportAllocs()             // 回報配置
			for b.Loop() {               // 迴圈
				sinkInt += lookupWithCopy(key) // 每次複製一份
			}
		}},
		{"lookupNoCopy（m[string(b)]）", func(b *testing.B) { // 直接查
			key := []byte("ticket-0002") // 查詢用的 key
			b.ReportAllocs()             // 回報配置
			for b.Loop() {               // 迴圈
				sinkInt += lookupNoCopy(key) // 不複製
			}
		}},
	})

	// TS: JS 沒有內建的物件池，要自己用陣列實作；而且 V8 新生代回收短命物件很便宜，通常不值得。
	// Go 的 sync.Pool 跟 GC 整合（GC 時會清掉部分暫存），適合「頻繁建立、大小相近」的 buffer
	runBenchmarks("sync.Pool 重複使用 buffer", []benchCase{ // 第四組
		{"renderNoPool", func(b *testing.B) { // 每次新建
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += renderNoPool(42) // 每次新的 buffer
			}
		}},
		{"renderWithPool", func(b *testing.B) { // 用 Pool
			b.ReportAllocs() // 回報配置
			for b.Loop() {   // 迴圈
				sinkInt += renderWithPool(42) // 借用、歸還
			}
		}},
	})
}

// ==========================================================================
// 主程式
// ==========================================================================

func main() { // 程式進入點
	fmt.Println("==========================================") // 分隔線
	fmt.Println(" 第四十五課：逃逸分析與記憶體配置")                          // 標題
	fmt.Println("==========================================") // 分隔線

	// TS: Node 沒有內建「每次操作配置幾次」的量測；只能從 --trace-gc 或 DevTools 的 allocation sampling 間接觀察
	testing.Init()                                                // 註冊 testing 的旗標（在 main 裡用 testing.Benchmark 時需要）
	_ = flag.Set("test.benchtime", "100ms")                       // 每個 benchmark 只跑約 100ms（預設 1 秒太久）
	fmt.Println("（每個 benchmark 跑約 100ms，數字會有些許浮動；重點看 allocs/op）") // 說明

	demonstrateEscapes()    // 示範 1：逃逸原因
	demonstrateTechniques() // 示範 2：優化技巧

	fmt.Println("\n👉 觀察：allocs/op 變 0 = 東西留在 stack（或像 sync.Pool 重複使用舊的），GC 就少一份工作")      // 結論
	fmt.Println("   但別為了 0 allocs 犧牲可讀性：先用 pprof 找到熱點，再針對熱點這樣優化")                        // 提醒
	fmt.Println("\n==========================================")                          // 分隔線
	fmt.Println(" 教學完成！")                                                                // 結尾
	fmt.Println("==========================================")                            // 分隔線
	fmt.Println("💡 進階：go build -gcflags=-m -o /dev/null ./tutorials/45-escape-analysis") // 提示（PowerShell 用 -o NUL）
	fmt.Println("   編譯器會逐行告訴你：哪些變數 moved to heap、哪些 does not escape")                    // 說明
}
