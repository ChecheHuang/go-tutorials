// ==========================================================================
// 第四十九課：事故演練 — 記憶體一直漲
// ==========================================================================
//
// 這是一堂「事故演練」：文章頁 API 的記憶體每小時都在漲，GC 一直跑卻收不回來。
// 程式裡藏了三個「只進不出」的 bug。請先跑有問題的版本、看 MemStats 的數字，
// 用 gctrace 和 heap profile 自己追出原因，最後再對照 README 的解答。
//
// 你會學到什麼：
//   1. 用 runtime.ReadMemStats 分辨「垃圾很多」和「活著的東西很多」
//   2. 讀 GODEBUG=gctrace=1：GC 之後還活著的 heap 一直變大，就是有東西被抓著不放
//   3. heap profile 的 inuse_space（現在佔多少）vs alloc_space（累計配置多少）
//   4. 三種常見兇手：無上限的快取、切一小段卻抓著整個大陣列、沒停掉的 Ticker + goroutine
//
// 執行方式：
//   go run ./tutorials/49-incident-memory-growth            # 有問題的版本（事故現場）
//   go run ./tutorials/49-incident-memory-growth -fixed     # 修好的版本
//   go run ./tutorials/49-incident-memory-growth -pprof     # 同時開 pprof 在 localhost:6060，跑完不結束，Ctrl+C 離開
//   GODEBUG=gctrace=1 go run ./tutorials/49-incident-memory-growth   # 看每次 GC 的前後大小
//   go test ./tutorials/49-incident-memory-growth
// ==========================================================================

package main

import (
	"bytes"
	"container/list"
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof" // 掛上 /debug/pprof/*（只有加 -pprof 時才真的開 port）
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ==========================================================================
// 模擬參數
// ==========================================================================

const (
	rounds           = 8
	requestsPerRound = 300
	roundGap         = 250 * time.Millisecond
	pageSize         = 4 << 10  // 渲染好的文章頁：4 KB
	rawBodySize      = 32 << 10 // 每個請求帶的原始 payload：32 KB
	tokenLen         = 32       // 我們真正需要的只有前 32 bytes
	sessionBufSize   = 2 << 10  // 每條連線的 session 緩衝：2 KB
	heartbeatEvery   = 100 * time.Millisecond
	cacheCapacity    = 1000 // 修好版快取上限
)

// request 一個模擬請求
type request struct {
	url    string // 例如 /articles/7?utm_source=line&ts=123
	userID int
	body   []byte // 原始 payload，前 32 bytes 是 session token
}

func newRequest(id int) request {
	body := make([]byte, rawBodySize)
	copy(body, fmt.Sprintf("token-%026d", id))
	return request{
		url:    fmt.Sprintf("/articles/%d?utm_source=line&ts=%d", id%50, id),
		userID: id, // 每個請求都是新的使用者（活動期間不斷有新訪客）
		body:   body,
	}
}

func renderArticle(url string) []byte {
	page := make([]byte, pageSize)
	copy(page, url)
	return page
}

// ==========================================================================
// 有問題的版本（線上正在跑的程式碼）
// ==========================================================================

// leakyServer 線上版本
type leakyServer struct {
	mu sync.Mutex
	// 渲染結果快取：key 是完整網址
	// TS: const cache = new Map<string, Buffer>()——Map 只 set 不 delete，V8 heap 一樣會一直長。
	// 差別：沒有差別，兩邊的 GC 都不會幫你清「還被 Map 參考著」的東西。
	pageCache map[string][]byte
	// 每個使用者最後一次的 session token（拿來做「最近上線」）
	lastToken map[int][]byte
}

func newLeakyServer() *leakyServer {
	return &leakyServer{pageCache: map[string][]byte{}, lastToken: map[int][]byte{}}
}

func (s *leakyServer) handle(_ context.Context, req request) {
	s.mu.Lock()
	page, ok := s.pageCache[req.url]
	if !ok {
		page = renderArticle(req.url)
		s.pageCache[req.url] = page
	}
	// TS: buf.subarray(0, 32)（Buffer.slice 也一樣）——Node 的 subarray 同樣共用底層 ArrayBuffer，
	// 只要這一小段還活著，整塊 32 KB 都不會被回收。差別：沒有差別，陷阱一模一樣。
	s.lastToken[req.userID] = req.body[:tokenLen]
	s.mu.Unlock()
	_ = page

	// 開一條心跳，連線期間每 100ms 更新 session
	sess := make([]byte, sessionBufSize)
	t := time.NewTicker(heartbeatEvery)
	// TS: const timer = setInterval(() => touch(sess), 100)——沒有 clearInterval，
	// timer 抓著 closure、closure 抓著 sess。差別：Go 1.23 起「沒人參考」的 Ticker 就算沒 Stop 也會被回收，
	// 但這裡有一條 goroutine 正在 range t.C，它活著，Ticker 和 sess 就跟著活著。
	go func() {
		for range t.C {
			sess[0]++
		}
	}()
}

func (s *leakyServer) stats() (cacheLen, tokenLen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pageCache), len(s.lastToken)
}

// ==========================================================================
// 修好的版本
// ==========================================================================

// lruCache 有上限的 LRU 快取（只用標準庫：map + container/list）
//
// TS: 生態系直接用 lru-cache 套件：new LRUCache({ max: 1000, ttl: 60_000 })。
// 差別：Go 標準庫沒有現成的 LRU，正式專案常用 hashicorp/golang-lru；這裡手寫 30 行示範原理。
type lruCache struct {
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

type lruEntry struct {
	key string
	val []byte
}

func newLRU(capacity int) *lruCache {
	return &lruCache{cap: capacity, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *lruCache) Get(key string) ([]byte, bool) {
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(*lruEntry).val, true
	}
	return nil, false
}

func (c *lruCache) Put(key string, val []byte) {
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		e.Value.(*lruEntry).val = val
		return
	}
	c.items[key] = c.ll.PushFront(&lruEntry{key, val})
	if c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		c.ll.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry).key)
	}
}

func (c *lruCache) Len() int { return c.ll.Len() }

// cacheKey 只用「路徑」當 key，把 utm_source、ts 這類每次都不同的參數拿掉
func cacheKey(url string) string {
	if i := strings.IndexByte(url, '?'); i >= 0 {
		return url[:i]
	}
	return url
}

type fixedServer struct {
	mu        sync.Mutex
	pageCache *lruCache
	lastToken map[int][]byte
}

func newFixedServer() *fixedServer {
	return &fixedServer{pageCache: newLRU(cacheCapacity), lastToken: map[int][]byte{}}
}

func (s *fixedServer) handle(ctx context.Context, req request) {
	key := cacheKey(req.url)
	s.mu.Lock()
	page, ok := s.pageCache.Get(key)
	if !ok {
		page = renderArticle(key)
		s.pageCache.Put(key, page)
	}
	// 複製出 32 bytes 的新陣列，原本 32 KB 的 body 就能被回收
	s.lastToken[req.userID] = bytes.Clone(req.body[:tokenLen])
	s.mu.Unlock()
	_ = page

	sess := make([]byte, sessionBufSize)
	t := time.NewTicker(heartbeatEvery)
	go func() {
		// 注意：t.Stop() 不會 close(t.C)，所以不能只靠 for range t.C 結束，要另外聽 ctx.Done()
		// TS: clearInterval(timer)。差別：Node 清掉就沒了；Go 要「停 Ticker」+「讓 goroutine 自己 return」兩件事都做。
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
}

func (s *fixedServer) stats() (cacheLen, tokenLen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageCache.Len(), len(s.lastToken)
}

// ==========================================================================
// 模擬流量 + 印指標
// ==========================================================================

type server interface {
	handle(ctx context.Context, req request)
	stats() (cacheLen, tokenLen int)
}

// runRound 模擬一輪請求。每個請求的「連線」在這輪結束時關閉（cancel ctx）。
func runRound(s server, startID, n int) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { s.handle(ctx, newRequest(startID+i)) })
	}
	wg.Wait()
	time.Sleep(roundGap) // 連線期間，心跳在跑
	cancel()             // 這輪的連線全部斷開
}

type memSnapshot struct {
	heapInuseMB float64
	heapObjects uint64
	numGC       uint32
	goroutines  int
}

// snapshot 先強制 GC 再讀 MemStats：這時 HeapInuse 幾乎都是「還活著、收不掉」的東西
//
// TS: 像 node --expose-gc 後呼叫 global.gc() 再看 process.memoryUsage().heapUsed。
// 差別：Go 不需要特別旗標，runtime.GC() 隨時可以呼叫（但正式環境別在熱路徑上呼叫）。
func snapshot() memSnapshot {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return memSnapshot{
		heapInuseMB: float64(m.HeapInuse) / (1 << 20),
		heapObjects: m.HeapObjects,
		numGC:       m.NumGC,
		goroutines:  runtime.NumGoroutine(),
	}
}

func main() {
	fixed := flag.Bool("fixed", false, "執行修好的版本")
	withPprof := flag.Bool("pprof", false, "開啟 pprof 在 localhost:6060，模擬結束後保持開著直到 Ctrl+C")
	flag.Parse()

	var s server = newLeakyServer()
	mode := "有問題的版本"
	if *fixed {
		s, mode = newFixedServer(), "修好的版本 -fixed"
	}

	if *withPprof {
		go func() {
			log.Println("pprof 已開啟：http://localhost:6060/debug/pprof/heap")
			if err := http.ListenAndServe("localhost:6060", nil); err != nil {
				log.Println("pprof 啟動失敗：", err)
			}
		}()
		time.Sleep(50 * time.Millisecond)
	}

	fmt.Printf("=== 第 49 課：文章頁 API 模擬（%s）===\n", mode)
	fmt.Printf("每輪 %d 個請求（每個帶 %d KB payload），每輪結束連線全部斷開；每輪量測前先強制 GC\n\n",
		requestsPerRound, rawBodySize>>10)

	// TS: process.memoryUsage() 回傳 { rss, heapTotal, heapUsed, external, arrayBuffers }。
	// 差別：Go 的 MemStats 欄位更多；最常看的是 HeapInuse（heap 實際佔用）、HeapObjects、NumGC。
	fmt.Printf("%-6s %12s %11s %6s %10s %8s %8s\n",
		"輪次", "HeapInuse", "HeapObjects", "NumGC", "goroutine", "快取筆數", "token筆數")
	start := snapshot()
	fmt.Printf("%-6s %10.1fMB %11d %6d %10d %8d %8d\n", "開始",
		start.heapInuseMB, start.heapObjects, start.numGC, start.goroutines, 0, 0)

	var end memSnapshot
	for r := 1; r <= rounds; r++ {
		runRound(s, (r-1)*requestsPerRound, requestsPerRound)
		time.Sleep(20 * time.Millisecond) // 讓剛斷線的心跳 goroutine 有機會結束
		end = snapshot()
		cl, tl := s.stats()
		fmt.Printf("%-6s %10.1fMB %11d %6d %10d %8d %8d\n", fmt.Sprintf("第%d輪", r),
			end.heapInuseMB, end.heapObjects, end.numGC, end.goroutines, cl, tl)
	}

	fmt.Printf("\n總結（%s）：GC 後 HeapInuse %.1f → %.1f MB（每輪約 %+.1f MB），goroutine %d → %d\n",
		mode, start.heapInuseMB, end.heapInuseMB, (end.heapInuseMB-start.heapInuseMB)/rounds,
		start.goroutines, end.goroutines)
	if end.heapInuseMB-start.heapInuseMB > 20 {
		fmt.Println("⚠️  每輪都強制 GC 了，記憶體還是一路往上——這些不是垃圾，是有人還抓著。")
	} else {
		fmt.Println("✅ GC 後的 heap 停在固定範圍，沒有一直漲。")
	}

	if *withPprof {
		fmt.Println("\npprof 還開著。另開終端機試試：")
		fmt.Println("  go tool pprof -top -sample_index=inuse_space http://localhost:6060/debug/pprof/heap")
		fmt.Println("  go tool pprof -top -sample_index=alloc_space http://localhost:6060/debug/pprof/heap")
		fmt.Println("按 Ctrl+C 結束。")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
	}
}
