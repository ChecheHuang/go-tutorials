// ==========================================================================
// 第四十七課：事故演練 — Goroutine 洩漏
// ==========================================================================
//
// 這是一堂「事故演練」：程式裡藏著一個線上服務很常見的 bug。
// 請先跑有問題的版本、觀察症狀、用 pprof 追查，最後再對照 README 的解答。
//
// 你會學到什麼：
//   1. 從「goroutine 數只增不減、記憶體跟著線性成長」判斷是 goroutine 洩漏
//   2. 用 runtime.NumGoroutine 看趨勢，用 /debug/pprof/goroutine?debug=1 找出卡在哪一行
//   3. 兩種最常見的洩漏：送不出去的無緩衝 channel、沒人通知它結束的背景 goroutine
//   4. 用「前後比對 goroutine 數」寫測試（goleak 的概念），把洩漏擋在 CI
//
// 執行方式：
//   go run ./tutorials/47-incident-goroutine-leak            # 有問題的版本（事故現場）
//   go run ./tutorials/47-incident-goroutine-leak -fixed     # 修好的版本
//   go run ./tutorials/47-incident-goroutine-leak -pprof     # 同時開 pprof 在 localhost:6060，跑完不結束，Ctrl+C 離開
//   go test ./tutorials/47-incident-goroutine-leak
// ==========================================================================

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof" // 掛上 /debug/pprof/*（只有加 -pprof 時才真的開 port）
	"os"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// ==========================================================================
// 模擬參數
// ==========================================================================

const (
	rounds           = 8                     // 模擬幾輪（每輪約 0.4 秒）
	requestsPerRound = 400                   // 每輪同時進來幾個請求
	requestTimeout   = 45 * time.Millisecond // handler 願意等下游多久
	settleTime       = 150 * time.Millisecond
	responseSize     = 64 << 10 // 下游回應大小：64 KB
)

// progressTicks 只是讓背景 goroutine 有事可做（每 20ms 加一）
var progressTicks atomic.Int64

// downstreamLatency 模擬下游「推薦服務」的延遲：0ms ~ 90ms。
// 用請求編號決定延遲，讓每次執行結果都一樣（大約一半的請求會逾時）。
func downstreamLatency(id int) time.Duration {
	return time.Duration(id%10) * 10 * time.Millisecond
}

// ==========================================================================
// 有問題的版本（線上正在跑的程式碼）
// ==========================================================================

// fetchRecommendation 呼叫下游推薦服務（舊的 SDK，不吃 context）
//
// TS: 很像 Promise.race([fetch(url), timeout(45)]) 但 fetch 沒傳 AbortSignal——
// race 輸了的那個 fetch 其實還在跑。差別：Node 的「還在跑」只是一個掛著的 Promise；
// Go 這裡是一條真的 goroutine，帶著自己的 stack 和它抓住的變數。
func fetchRecommendation(id int) []byte {
	time.Sleep(downstreamLatency(id))
	return make([]byte, responseSize)
}

// watchProgress 背景回報進度，直到 done 被關掉
//
// TS: 像在 handler 裡 const timer = setInterval(report, 20)，然後只在成功路徑 clearInterval(timer)。
// 差別：Node 忘了 clearInterval，事件迴圈會一直活著、callback 一直被呼叫；
// Go 忘了通知，這條 goroutine 就永遠停在 select 裡，pprof 數得到它。
func watchProgress(done <-chan struct{}) {
	t := time.NewTicker(20 * time.Millisecond)
	for {
		select {
		case <-done:
			t.Stop()
			return
		case <-t.C:
			progressTicks.Add(1)
		}
	}
}

// handleLeaky 是線上版本的 handler：查推薦，最多等 45ms
func handleLeaky(ctx context.Context, id int) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	done := make(chan struct{})
	go watchProgress(done)

	ch := make(chan []byte)
	go func() {
		body := fetchRecommendation(id)
		ch <- body
	}()

	select {
	case body := <-ch:
		close(done)
		_ = body // 正常情況：把推薦結果寫回 response
		return nil
	case <-ctx.Done():
		return ctx.Err() // 逾時：回 504 給使用者
	}
}

// ==========================================================================
// 修好的版本
// ==========================================================================

// fetchRecommendationCtx 下游呼叫改成吃 ctx：呼叫端放棄時就提早收工
//
// TS: fetch(url, { signal })。差別：Go 生態幾乎所有 I/O 函式第一個參數都是 ctx，
// 只要一路傳下去，逾時就能一路傳到 DB / HTTP client。
func fetchRecommendationCtx(ctx context.Context, id int) ([]byte, error) {
	timer := time.NewTimer(downstreamLatency(id))
	defer timer.Stop()
	select {
	case <-timer.C:
		return make([]byte, responseSize), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// watchProgressFixed 背景回報進度，聽 ctx.Done() 決定何時結束
//
// TS: const ac = new AbortController(); ac.signal.addEventListener("abort", () => clearInterval(timer))。
// 差別：Go 不用註冊事件，直接在 select 多聽一個 <-ctx.Done() 就好。
func watchProgressFixed(ctx context.Context) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			progressTicks.Add(1)
		}
	}
}

// handleFixed 修好的 handler
func handleFixed(ctx context.Context, id int) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	// TS: try { ... } finally { ac.abort() }。差別：defer 保證「不管從哪個 return 離開」都會執行，
	// 背景 goroutine 一定收得到結束通知。
	defer cancel()

	go watchProgressFixed(ctx)

	ch := make(chan []byte, 1) // 留 1 格：就算沒人收，送的人也能放下就走
	go func() {
		body, err := fetchRecommendationCtx(ctx, id)
		if err != nil {
			return
		}
		ch <- body
	}()

	select {
	case body := <-ch:
		_ = body
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ==========================================================================
// 模擬流量 + 印指標
// ==========================================================================

type handlerFunc func(ctx context.Context, id int) error

// runRound 同時打 n 個請求，等全部回應後回傳逾時數
func runRound(h handlerFunc, startID, n int) (timeouts int) {
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for i := range n {
		wg.Go(func() {
			if err := h(context.Background(), startID+i); errors.Is(err, context.DeadlineExceeded) {
				mu.Lock()
				timeouts++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return timeouts
}

func heapMB() float64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapInuse) / (1 << 20)
}

func main() {
	fixed := flag.Bool("fixed", false, "執行修好的版本")
	withPprof := flag.Bool("pprof", false, "開啟 pprof 在 localhost:6060，模擬結束後保持開著直到 Ctrl+C")
	flag.Parse()

	h, mode := handlerFunc(handleLeaky), "有問題的版本"
	if *fixed {
		h, mode = handleFixed, "修好的版本 -fixed"
	}

	if *withPprof {
		go func() {
			log.Println("pprof 已開啟：http://localhost:6060/debug/pprof/goroutine?debug=1")
			if err := http.ListenAndServe("localhost:6060", nil); err != nil {
				log.Println("pprof 啟動失敗：", err)
			}
		}()
		time.Sleep(50 * time.Millisecond) // 讓 pprof 的 goroutine 先算進基準值
	}

	fmt.Printf("=== 第 47 課：推薦 API 模擬（%s）===\n", mode)
	fmt.Printf("每輪 %d 個請求，逾時 %v，下游延遲 0~90ms\n\n", requestsPerRound, requestTimeout)

	// TS: process.memoryUsage().heapUsed 看記憶體；Node 沒有「goroutine 數」可看，
	// 最接近的是 process.getActiveResourcesInfo()（Node 17+）列出還活著的 timer / socket。
	startG, startHeap := runtime.NumGoroutine(), heapMB()
	fmt.Printf("%-6s %10s %12s %8s\n", "輪次", "goroutine", "HeapInuse", "逾時數")
	fmt.Printf("%-6s %10d %10.1fMB %8s\n", "開始", startG, startHeap, "-")

	for r := 1; r <= rounds; r++ {
		timeouts := runRound(h, (r-1)*requestsPerRound, requestsPerRound)
		time.Sleep(settleTime) // 等還在路上的下游呼叫跑完，再量
		fmt.Printf("%-6s %10d %10.1fMB %8d\n",
			fmt.Sprintf("第%d輪", r), runtime.NumGoroutine(), heapMB(), timeouts)
	}

	endG, endHeap := runtime.NumGoroutine(), heapMB()
	fmt.Printf("\n總結（%s）：goroutine %d → %d（%+d），HeapInuse %.1f → %.1f MB\n",
		mode, startG, endG, endG-startG, startHeap, endHeap)
	if endG-startG > 10 {
		fmt.Printf("⚠️  每輪約多出 %d 個 goroutine 沒有回來——流量越大、跑越久，就漲越多。\n", (endG-startG)/rounds)
	} else {
		fmt.Println("✅ 每輪結束 goroutine 都回到基準值，沒有洩漏。")
	}

	if *withPprof {
		fmt.Println("\npprof 還開著（模擬留下來的 goroutine 也還在）。另開終端機試試：")
		fmt.Println("  curl -s \"http://localhost:6060/debug/pprof/goroutine?debug=1\" | head -40")
		fmt.Println("按 Ctrl+C 結束。")
		// TS: 像 node --inspect 開著 DevTools 讓你慢慢看。差別：pprof 是普通 HTTP 端點，curl 就能拿。
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
	}
}
