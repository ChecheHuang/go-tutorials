// ==========================================================================
// 第四十六課：Go 常見陷阱（Go Gotchas）
// ==========================================================================
//
// 這些坑的共同點：程式「編譯會過、看起來也沒錯」，但跑起來行為跟你想的不一樣。
// 每一段都會先重現問題（❌），再示範正確寫法（✅）。
//
//   1. interface 包著 nil 指標，卻 != nil
//   2. loop 變數被閉包捕獲（Go 1.22 改了語意）
//   3. map 併發寫入 → fatal error（不實際執行，只說明）
//   4. slice 共用底層陣列 + append 的意外覆寫
//   5. defer 寫在迴圈裡，資源要等函式結束才釋放
//   6. range 拿到的是 struct 的「複製品」
//   7. time.After 寫在迴圈裡
//   8. 忘了關 resp.Body → 連線無法重用、goroutine 累積
//   9. string(int) 不是把數字變字串
//
// 執行方式：go run ./tutorials/46-go-gotchas
// ==========================================================================

package main // 宣告這是 main 套件

import ( // 匯入需要的標準函式庫
	"fmt"               // 格式化輸出
	"io"                // io.Copy / io.Discard：把 body 讀乾淨
	"net/http"          // HTTP client
	"net/http/httptest" // 測試用的本機 HTTP server（跑完就關）
	"runtime"           // NumGoroutine、ReadMemStats
	"strconv"           // 正確的數字轉字串
	"sync"              // Mutex、WaitGroup
	"time"              // time.After、Timer
)

// ==========================================================================
// 1. interface 包著 nil 指標 != nil
// ==========================================================================
//
// interface 值其實是兩個欄位：(型別, 值)。
//   var err error            → (nil, nil)           → err == nil ✅
//   var p *MyError = nil
//   var err error = p        → (*MyError, nil)      → err != nil ❗（型別欄位有東西）

// MyError 是自訂錯誤型別
type MyError struct { // 一個普通的 struct
	Code int // 錯誤代碼
}

// Error 讓 *MyError 實作 error 介面
func (e *MyError) Error() string { // 指標接收者
	return "code " + strconv.Itoa(e.Code) // 回傳錯誤訊息
}

// validateBad 回傳具體型別的 nil 指標，再被轉成 error → 陷阱！
func validateBad(ok bool) error { // 回傳 error 介面
	var e *MyError // 具體型別的 nil 指標
	if !ok {       // 驗證失敗
		e = &MyError{Code: 400} // 才建立錯誤
	}
	return e // ❌ 就算 e 是 nil，回傳出去也變成 (*MyError, nil)
}

// validateGood 成功時直接回傳 nil（字面上的 nil）
func validateGood(ok bool) error { // 回傳 error 介面
	if !ok { // 驗證失敗
		return &MyError{Code: 400} // 回傳錯誤
	}
	return nil // ✅ 回傳「沒有型別、沒有值」的 nil 介面
}

// demonstrateNilInterface 示範 nil interface 陷阱
func demonstrateNilInterface() { // 函式：坑 1
	fmt.Println("\n=== 1. interface 包著 nil 指標 ===") // 印出標題

	err := validateBad(true)                                                       // 驗證「成功」
	fmt.Printf("❌ validateBad(true)  : err == nil ? %v（型別 %T）\n", err == nil, err) // false！型別是 *main.MyError
	err = validateGood(true)                                                       // 驗證「成功」
	fmt.Printf("✅ validateGood(true) : err == nil ? %v（型別 %T）\n", err == nil, err) // true，型別是 <nil>

	// TS: JS / TS 沒有這種「有型別的 null」：值就是 null 或 undefined，=== null 一定判斷得出來
	fmt.Println("👉 規則：回傳 error 的函式，成功時一律寫 return nil，不要回傳「具體型別的 nil 變數」") // 結論
}

// ==========================================================================
// 2. loop 變數捕獲（Go 1.22 的語意改變）
// ==========================================================================
//
// Go 1.21 以前：for i := ... 的 i 整個迴圈「只有一個」，每圈改它的值。
//               閉包 / goroutine 捕獲的是同一個 i → 全部看到最後的值。
// Go 1.22 以後：每一圈都有「自己的」i（go.mod 的 go 版本 >= 1.22 才生效）。
// 這個 repo 的 go.mod 是 go 1.26，所以已經是新語意。

// demonstrateLoopVar 示範 loop 變數捕獲
func demonstrateLoopVar() { // 函式：坑 2
	fmt.Println("\n=== 2. loop 變數捕獲 ===") // 印出標題

	// ✅ Go 1.22+：每圈都是新的 i
	var fns []func() int     // 收集閉包
	for i := 0; i < 3; i++ { // 三圈
		fns = append(fns, func() int { return i }) // 每個閉包捕獲「這一圈」的 i
	}
	fmt.Print("Go 1.22+ 每圈新的 i     ：") // 前綴
	for _, f := range fns {            // 逐一呼叫
		fmt.Print(f(), " ") // 印出 0 1 2
	}
	fmt.Println() // 換行

	// ❌ 模擬 Go 1.21 以前的行為：變數宣告在迴圈外，所有閉包共用同一個
	var shared int                         // 只有一個變數
	fns = fns[:0]                          // 清空
	for shared = 0; shared < 3; shared++ { // 每圈改同一個變數
		fns = append(fns, func() int { return shared }) // 全部捕獲同一個 shared
	}
	fmt.Print("模擬舊語意（共用變數）  ：") // 前綴
	for _, f := range fns {     // 逐一呼叫
		fmt.Print(f(), " ") // 印出 3 3 3
	}
	fmt.Println() // 換行

	// TS: 這跟 JS 的 var / let 一模一樣：for (var i...) 所有 callback 看到同一個 i（印 3 3 3），
	// for (let i...) 每圈有自己的綁定（印 0 1 2）。Go 1.22 等於把 for 迴圈從 var 語意改成 let 語意
	fmt.Println("👉 新程式不用再寫 i := i；但舊專案（go.mod < 1.22）或「變數宣告在迴圈外」時，坑還在") // 結論
}

// ==========================================================================
// 3. map 併發寫入 → fatal error（這段不實際執行！）
// ==========================================================================
//
// 兩個 goroutine 同時寫同一個 map，runtime 偵測到會直接：
//
//   fatal error: concurrent map writes
//
// 這是 fatal error，不是 panic：recover() 接不住，整個程式立刻結束（所有請求一起陪葬）。
// 所以這裡只放「錯誤示範」的程式碼在註解裡，實際執行的是安全版本。
//
//   m := map[int]int{}
//   for i := 0; i < 100; i++ {
//       go func() { m[i] = i }() // ❌ 多個 goroutine 同時寫
//   }

// SafeCounter 用 Mutex 保護的 map
type SafeCounter struct { // 一把鎖 + 一個 map
	mu sync.Mutex     // 保護 m
	m  map[string]int // 共享的 map
}

// Inc 安全地加 1
func (c *SafeCounter) Inc(key string) { // 指標接收者
	c.mu.Lock()         // 加鎖
	defer c.mu.Unlock() // 解鎖
	c.m[key]++          // 修改 map
}

// demonstrateConcurrentMap 示範安全的併發 map 寫入
func demonstrateConcurrentMap() { // 函式：坑 3
	fmt.Println("\n=== 3. map 併發寫入（只示範安全版）===") // 印出標題

	c := &SafeCounter{m: map[string]int{}} // 建立計數器
	var wg sync.WaitGroup                  // 等待全部完成
	for i := 0; i < 1000; i++ {            // 1000 個 goroutine
		wg.Add(1)   // 登記
		go func() { // 同時寫
			defer wg.Done()     // 完成通知
			c.Inc("ticket-001") // 有鎖保護
		}()
	}
	wg.Wait()                                                     // 等全部完成
	fmt.Printf("✅ 1000 個 goroutine 加鎖寫入：%d\n", c.m["ticket-001"]) // 一定是 1000

	// TS: JS 是單執行緒，同一個 Map 不可能被兩段 JS「同時」寫，所以根本沒有這個問題；
	// Go 的 map 不是併發安全的，要嘛加 Mutex / RWMutex，要嘛用 sync.Map（適合讀多寫少、key 固定的情境）
	fmt.Println("❌ 沒加鎖的版本會 fatal error: concurrent map writes，recover 也救不了（所以不執行）") // 說明
	fmt.Println("👉 開發時用 go run -race / go test -race，在壞掉之前就抓到資料競爭")                 // 結論
}

// ==========================================================================
// 4. slice 共用底層陣列 + append
// ==========================================================================
//
// slice = (指向底層陣列的指標, 長度 len, 容量 cap)。
// b := a[:2] 不會複製資料，a 和 b 指向同一塊陣列。
// 如果 b 的 cap 還有空間，append(b, x) 會「直接寫進」那塊共用陣列 → 改到 a！

// demonstrateSliceAppend 示範 slice 共用底層陣列
func demonstrateSliceAppend() { // 函式：坑 4
	fmt.Println("\n=== 4. slice 共用底層陣列 + append ===") // 印出標題

	seats := []string{"A1", "A2", "A3", "A4"}     // 全部座位
	vip := seats[:2]                              // 前兩個給 VIP（len=2，cap=4！）
	vip = append(vip, "VIP-加座")                   // ❌ cap 還夠 → 直接寫進共用陣列的第 3 格
	fmt.Printf("❌ seats = %v（A3 被蓋掉了！）\n", seats) // A3 不見了

	seats = []string{"A1", "A2", "A3", "A4"}          // 重新來
	vip = seats[:2:2]                                 // ✅ 完整切片運算式：cap 限制為 2
	vip = append(vip, "VIP-加座")                       // cap 不夠 → 配置新陣列，不影響 seats
	fmt.Printf("✅ seats = %v，vip = %v\n", seats, vip) // seats 完好

	// TS: JS 的 arr.slice(0, 2) 一定會複製出新陣列，所以沒有這個坑；
	// 唯一類似的是 TypedArray.subarray()，它跟原陣列共用同一個 ArrayBuffer
	fmt.Println("👉 要把 slice 的一部分交出去又怕被 append 改到，用 s[lo:hi:hi] 或 slices.Clone") // 結論
}

// ==========================================================================
// 5. defer 寫在迴圈裡
// ==========================================================================
//
// defer 是「函式結束時」才執行，不是「這一圈結束時」。
// 迴圈裡開檔案 + defer Close → 全部檔案要等整個函式跑完才關。

// fakeFile 模擬一個需要關閉的資源
type fakeFile struct { // 只記錄開關次數
	tracker *openTracker // 共用的計數器
}

// Close 關閉檔案
func (f *fakeFile) Close() { // 模擬關閉
	f.tracker.open-- // 開著的數量 -1
}

// openTracker 追蹤目前開著幾個、最多同時開過幾個
type openTracker struct { // 兩個計數
	open, peak int // 目前 / 峰值
}

// Open 開一個新檔案
func (t *openTracker) Open() *fakeFile { // 回傳檔案
	t.open++                     // 開著的數量 +1
	t.peak = max(t.peak, t.open) // 更新峰值
	return &fakeFile{tracker: t} // 回傳
}

// processAllBad 在迴圈裡 defer：所有檔案都等函式結束才關
func processAllBad(t *openTracker, n int) { // n 個檔案
	for i := 0; i < n; i++ { // 逐一處理
		f := t.Open()   // 開檔
		defer f.Close() // ❌ 不是這圈結束關，是 processAllBad 結束才關
	}
}

// processAllGood 把每一圈包成一個函式，defer 就在每圈結束時執行
func processAllGood(t *openTracker, n int) { // n 個檔案
	for i := 0; i < n; i++ { // 逐一處理
		func() { // ✅ 每圈一個匿名函式
			f := t.Open()   // 開檔
			defer f.Close() // 這個匿名函式結束就關
		}()
	}
}

// demonstrateDeferInLoop 示範 defer 在迴圈裡
func demonstrateDeferInLoop() { // 函式：坑 5
	fmt.Println("\n=== 5. defer 寫在迴圈裡 ===") // 印出標題

	bad := &openTracker{}                                 // 計數器
	processAllBad(bad, 1000)                              // 處理 1000 個檔案
	good := &openTracker{}                                // 計數器
	processAllGood(good, 1000)                            // 處理 1000 個檔案
	fmt.Printf("❌ 迴圈裡直接 defer：最多同時開著 %d 個檔案\n", bad.peak) // 1000
	fmt.Printf("✅ 每圈包一層函式 ：最多同時開著 %d 個檔案\n", good.peak)   // 1

	// TS: 最接近的是 try { ... } finally { close() } 或 TS 5.2 的 using 宣告——它們綁的是「區塊」，
	// 離開這圈就會執行；Go 的 defer 綁的是「函式」，這是最常見的誤解
	fmt.Println("👉 真實情境：一次處理上萬個檔案或 DB rows，會撞到「too many open files」或連線池耗盡") // 結論
}

// ==========================================================================
// 6. range 拿到的是複製品
// ==========================================================================

// Order 是一筆訂單
type Order struct { // 訂單
	ID   int    // 編號
	Paid bool   // 是否已付款
	Note string // 備註
}

// demonstrateRangeCopy 示範 range 複製 struct
func demonstrateRangeCopy() { // 函式：坑 6
	fmt.Println("\n=== 6. range 複製 struct 值 ===") // 印出標題

	orders := []Order{{ID: 1}, {ID: 2}, {ID: 3}} // 三筆未付款訂單
	for _, o := range orders {                   // o 是每個元素的「複製品」
		o.Paid = true // ❌ 改的是複製品，原本的 slice 沒變
	}
	fmt.Printf("❌ for _, o := range：%+v\n", orders) // 全部還是 false

	for i := range orders { // 用索引
		orders[i].Paid = true // ✅ 直接改 slice 裡的元素
	}
	fmt.Printf("✅ for i := range  ：%+v\n", orders) // 全部 true

	// TS: for (const o of orders) { o.paid = true } 在 JS 會生效，因為物件是參考；
	// Go 的 struct 是值，range 每圈都複製一份（struct 很大時還會浪費效能）
	fmt.Println("👉 要修改元素：用索引 orders[i]，或讓 slice 存指標 []*Order") // 結論
}

// ==========================================================================
// 7. time.After 寫在迴圈裡
// ==========================================================================
//
// for { select { case msg := <-ch: ...; case <-time.After(5 * time.Second): ... } }
//
// 問題一（語意）：每圈都建立一個「新的 5 秒計時器」→ 只要 5 秒內有任何訊息，
//                 逾時永遠不會觸發。你要的通常是「整體 5 秒」或「閒置 5 秒」，要自己想清楚。
// 問題二（資源）：每圈都配置一個新的 Timer + channel。
//   Go 1.22 以前：還沒觸發的 Timer 不會被 GC，在高頻迴圈裡會「累積」到逾時才釋放 → 記憶體暴漲
//   Go 1.23 以後：沒人引用的 Timer 可以被 GC 回收，不會累積了；但每圈配置的成本還在

// demonstrateTimeAfter 比較 time.After vs 重複使用 Timer
func demonstrateTimeAfter() { // 函式：坑 7
	fmt.Println("\n=== 7. time.After 寫在迴圈裡 ===") // 印出標題

	const n = 100_000                  // 處理十萬筆訊息
	msgs := make(chan int, n)          // 有緩衝的訊息 channel
	var before, after runtime.MemStats // 前後快照

	for i := 0; i < n; i++ { // 先塞滿
		msgs <- i // 放入訊息
	}
	runtime.ReadMemStats(&before) // 開始前
	for i := 0; i < n; i++ {      // ❌ 每圈都 time.After
		select { // 等訊息或逾時
		case <-msgs: // 有訊息
		case <-time.After(time.Minute): // 每圈都建立新的 1 分鐘計時器
		}
	}
	runtime.ReadMemStats(&after)                                           // 結束後
	fmt.Printf("❌ 每圈 time.After  ：%d 次配置\n", after.Mallocs-before.Mallocs) // 大約每圈數次

	for i := 0; i < n; i++ { // 再塞滿
		msgs <- i // 放入訊息
	}
	timer := time.NewTimer(time.Minute) // ✅ 只建立一個 Timer
	defer timer.Stop()                  // 用完停掉
	runtime.ReadMemStats(&before)       // 開始前
	for i := 0; i < n; i++ {            // 每圈重設同一個 Timer
		timer.Reset(time.Minute) // Go 1.23+ 的 Reset 會自動清掉舊的到期訊號，不用再手動 drain
		select {                 // 等訊息或逾時
		case <-msgs: // 有訊息
		case <-timer.C: // 逾時
		}
	}
	runtime.ReadMemStats(&after)                                         // 結束後
	fmt.Printf("✅ 重複使用同一個 Timer：%d 次配置\n", after.Mallocs-before.Mallocs) // 接近 0

	// TS: Node 迴圈裡 setTimeout 不 clearTimeout，timer 會一直留在 event loop 直到觸發（而且會讓程序不能結束）；
	// 常見的 Promise.race([p, sleep(5000)]) 也是同樣的坑：每次都留下一個沒被清掉的 timer
	fmt.Println("👉 高頻迴圈裡：用 time.NewTimer + Reset；需要整體逾時的話用 context.WithTimeout") // 結論
}

// ==========================================================================
// 8. 忘了關 resp.Body
// ==========================================================================
//
// http.Client 會重用 TCP 連線（keep-alive）。但前提是：你把 body 讀完並 Close。
// 不關的話：這條連線一直被佔著 → 下一個請求只好開新連線 →
//          每條連線在 client 端都有讀 / 寫兩個 goroutine 在背景等著 → goroutine 一直累積。

// demonstrateRespBody 示範沒關 resp.Body 的後果
func demonstrateRespBody() { // 函式：坑 8
	fmt.Println("\n=== 8. 忘了關 resp.Body ===") // 印出標題

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // 本機測試 server
		fmt.Fprint(w, `{"stock":42}`) // 回一小段 JSON
	}))
	defer srv.Close() // 結束時關閉 server

	client := &http.Client{Transport: &http.Transport{}} // 獨立的 client，不影響其他程式
	base := runtime.NumGoroutine()                       // 起始 goroutine 數

	var leaked []*http.Response // 先留著，最後再清理
	for i := 0; i < 20; i++ {   // ❌ 發 20 個請求，都不關 body
		resp, err := client.Get(srv.URL) // 發請求
		if err != nil {                  // 先檢查錯誤
			fmt.Println("請求失敗：", err) // 印出錯誤
			return                    // 結束
		}
		leaked = append(leaked, resp) // 忘了 resp.Body.Close()
	}
	time.Sleep(50 * time.Millisecond)                                                // 讓背景 goroutine 都啟動
	fmt.Printf("❌ 20 個請求都不關 body ：goroutine 多了 %d 個\n", runtime.NumGoroutine()-base) // 每條連線 2 個（client）+ 1 個（server）

	for _, r := range leaked { // 清理剛剛的爛攤子
		r.Body.Close() // 關掉
	}
	client.Transport.(*http.Transport).CloseIdleConnections() // 關掉閒置連線
	time.Sleep(50 * time.Millisecond)                         // 等 goroutine 結束
	base = runtime.NumGoroutine()                             // 重新記錄起點

	for i := 0; i < 20; i++ { // ✅ 發 20 個請求，每個都讀完 + 關閉
		resp, err := client.Get(srv.URL) // 發請求
		if err != nil {                  // 先檢查錯誤
			fmt.Println("請求失敗：", err) // 印出錯誤
			return                    // 結束
		}
		_, _ = io.Copy(io.Discard, resp.Body) // 把 body 讀完（沒讀完的連線不能重用）
		resp.Body.Close()                     // 關閉（實務上寫 defer resp.Body.Close()）
	}
	time.Sleep(50 * time.Millisecond)                                                     // 讓狀態穩定
	fmt.Printf("✅ 20 個請求都讀完並關閉：goroutine 多了 %d 個（只用一條連線）\n", runtime.NumGoroutine()-base) // 只有一條連線的 goroutine
	client.Transport.(*http.Transport).CloseIdleConnections()                             // 收尾

	// TS: Node 18+ 的 fetch（undici）也有類似問題：沒有讀完或 cancel response.body，連線不會回到連線池，
	// 而且要等 GC 才可能被清掉；undici 文件建議一律讀完 body 或呼叫 body.cancel()
	fmt.Println("👉 規則：先檢查 err，再 defer resp.Body.Close()；需要重用連線就把 body 讀完") // 結論
}

// ==========================================================================
// 9. string(int) 不是數字轉字串
// ==========================================================================
//
// string(65) 的結果是 "A"，不是 "65"！
// 它把整數當成 Unicode 碼位（rune），轉成那個字元。
// go vet 的 stringintconv 檢查會擋下 string(intVar)，所以這裡用 string(rune(n)) 呈現它「實際做的事」。

// demonstrateStringInt 示範 string(int) 的陷阱
func demonstrateStringInt() { // 函式：坑 9
	fmt.Println("\n=== 9. string(int) ===") // 印出標題

	n := 65                                                                         // 想把 65 變成 "65"
	fmt.Printf("❌ string(rune(%d)) = %q（這就是 string(n) 會做的事）\n", n, string(rune(n))) // "A"
	fmt.Printf("✅ strconv.Itoa(%d) = %q\n", n, strconv.Itoa(n))                     // "65"
	fmt.Printf("✅ fmt.Sprint(%d)   = %q（較慢，有配置）\n", n, fmt.Sprint(n))               // "65"

	// TS: String(65) 或 `${65}` 得到 "65"；String.fromCharCode(65) 才是 "A"。
	// Go 的 string(65) 對應的是後者，這對 TS 開發者特別反直覺
	fmt.Println("👉 數字轉字串一律用 strconv.Itoa / strconv.FormatInt；go vet 會幫你抓 string(int)") // 結論
}

// ==========================================================================
// 主程式
// ==========================================================================

func main() { // 程式進入點
	fmt.Println("==========================================") // 分隔線
	fmt.Println(" 第四十六課：Go 常見陷阱")                             // 標題
	fmt.Println("==========================================") // 分隔線

	demonstrateNilInterface()  // 坑 1
	demonstrateLoopVar()       // 坑 2
	demonstrateConcurrentMap() // 坑 3
	demonstrateSliceAppend()   // 坑 4
	demonstrateDeferInLoop()   // 坑 5
	demonstrateRangeCopy()     // 坑 6
	demonstrateTimeAfter()     // 坑 7
	demonstrateRespBody()      // 坑 8
	demonstrateStringInt()     // 坑 9

	fmt.Println("\n==========================================")                     // 分隔線
	fmt.Println(" 教學完成！")                                                           // 結尾
	fmt.Println("==========================================")                       // 分隔線
	fmt.Println("💡 很多坑 go vet 會幫你抓：go vet ./tutorials/46-go-gotchas")               // 提示 vet
	fmt.Println("   併發相關的坑要靠 race detector：go run -race ./tutorials/46-go-gotchas") // 提示 race
}
