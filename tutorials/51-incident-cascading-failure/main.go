// ==========================================================================
// 第五十一課：事故演練 — 連鎖失敗與容量估算（Cascading Failure）
// ==========================================================================
//
// 這一課是一場「事故演練」：下游的庫存服務只是「變慢」，
// 上游 API 卻因為沒設逾時、重試沒有退避也沒有上限，把自己和下游一起拖垮。
//
// 你會學到什麼：
//   1. 連鎖失敗怎麼發生：下游變慢 → 上游 goroutine / 連線堆積 → 重試風暴 → 全部掛掉
//   2. 修法：逾時 + 指數退避 + jitter + 重試預算、熔斷、bulkhead（限制併發）、load shedding（快速回 503）
//   3. 容量估算：Little's Law（L = λ × W）、自己寫一個固定 RPS 的小壓測器找出拐點
//   4. 搶票系統（ticket-system）的 gobreaker 設定與 WAL fsync 對吞吐量的影響
//
// 執行方式：
//   go run ./tutorials/51-incident-cascading-failure           # 有問題的版本（約 6 秒結束）
//   go run ./tutorials/51-incident-cascading-failure -fixed    # 修好的版本
//   go run ./tutorials/51-incident-cascading-failure -pprof    # 跑完後保留 localhost:6060（Ctrl+C 結束）
// ==========================================================================

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	_ "net/http/pprof" // 只在 -pprof 時才真的開 :6060
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ==========================================================================
// 1. 下游：庫存服務（模擬）
// ==========================================================================

var (
	errOverloaded  = errors.New("下游 503：排隊的人太多")
	errShed        = errors.New("上游 503：忙碌中，請稍後再試（load shedding）")
	errBreakerOpen = errors.New("上游 503：熔斷中，暫停呼叫下游")
	errStopped     = errors.New("演練結束")
)

// downstream 模擬一個遠端的庫存服務
//
//   - 只有 10 個處理槽（像 DB 連線池）：同時最多處理 10 個請求
//   - 最多 30 個人排隊，再多就直接回 503
//   - 每個請求要花 latency 這麼久（事故時從 5ms 變成 80ms、250ms）
type downstream struct {
	slots      chan struct{}
	waiting    atomic.Int32
	maxWaiting int32
	latency    atomic.Int64 // time.Duration
	calls      atomic.Int64 // 收到的呼叫總數（含被拒絕的）
	inFlight   atomic.Int32 // 正在處理 + 排隊中的呼叫（≈ 開著的連線數）
	stop       chan struct{}
}

func newDownstream() *downstream {
	d := &downstream{slots: make(chan struct{}, 10), maxWaiting: 30, stop: make(chan struct{})}
	d.latency.Store(int64(5 * time.Millisecond))
	return d
}

// Call 呼叫下游。ctx 被取消時，排隊或處理中的請求都會放棄（下游有把 ctx 往下傳）
func (d *downstream) Call(ctx context.Context) error {
	d.calls.Add(1)
	d.inFlight.Add(1)
	defer d.inFlight.Add(-1)

	if d.waiting.Add(1) > d.maxWaiting {
		d.waiting.Add(-1)
		time.Sleep(2 * time.Millisecond) // 網路來回也要時間
		return errOverloaded
	}
	select {
	case d.slots <- struct{}{}:
		d.waiting.Add(-1)
	case <-ctx.Done():
		d.waiting.Add(-1)
		return ctx.Err()
	case <-d.stop:
		d.waiting.Add(-1)
		return errStopped
	}
	defer func() { <-d.slots }()

	select {
	case <-time.After(time.Duration(d.latency.Load())):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.stop:
		return errStopped
	}
}

// ==========================================================================
// 2. 上游 API：錯誤版
// ==========================================================================

// buggyAPI ❌ 三個錯誤疊在一起
//  1. 沒有把使用者的 ctx 往下傳，也沒設逾時：使用者早就關掉網頁了，這裡還在等
//  2. 失敗就「立刻」重試：沒有退避、沒有 jitter
//  3. 重試沒有上限：for {} 直到成功為止
//
// TS: 等於 while (true) { try { return await fetch(url) } catch {} }——沒有 signal、沒有 await sleep(backoff)。
//
//	差別：Node 裡這樣寫會是一堆永遠 pending 的 Promise 和 socket；Go 裡是一堆永遠不結束的 goroutine。兩邊都會把記憶體和連線吃光。
type buggyAPI struct{ down *downstream }

func (a *buggyAPI) Handle(_ context.Context) error {
	ctx := context.Background() // ❌ 使用者的 ctx 被丟掉了
	for {                       // ❌ 無上限
		err := a.down.Call(ctx)
		if err == nil || errors.Is(err, errStopped) {
			return err
		}
		// ❌ 沒有退避：馬上再打一次
	}
}

// ==========================================================================
// 3. 上游 API：修正版
// ==========================================================================

// fixedAPI ✅
//   - load shedding + bulkhead：同時最多 12 個請求在呼叫下游，滿了「立刻」回 503，不排隊
//   - 每次呼叫下游都有 150ms 逾時，而且是從使用者的 ctx 衍生（使用者離開就一起取消）
//   - 最多重試 2 次，指數退避 + full jitter，且受重試預算限制
//   - 熔斷器：連續失敗 5 次就開啟 200ms，期間直接回 503
type fixedAPI struct {
	down     *downstream
	bulkhead chan struct{}
	breaker  *breaker
	budget   *retryBudget
	shed     atomic.Int64
}

func newFixedAPI(d *downstream) *fixedAPI {
	return &fixedAPI{
		down:     d,
		bulkhead: make(chan struct{}, 12),
		breaker:  &breaker{threshold: 5, cooldown: 100 * time.Millisecond},
		budget:   &retryBudget{ratio: 0.1, max: 10},
	}
}

func (a *fixedAPI) Handle(ctx context.Context) error {
	// TS: p-limit 只會「排隊」，不會拒絕；要 load shedding 得自己判斷 limit.activeCount >= N 就直接回 503。
	select {
	case a.bulkhead <- struct{}{}:
		defer func() { <-a.bulkhead }()
	default:
		a.shed.Add(1)
		return errShed
	}

	a.budget.onRequest()
	const maxRetries = 2
	for attempt := 0; ; attempt++ {
		if !a.breaker.Allow() {
			return errBreakerOpen
		}
		// TS: fetch(url, { signal: AbortSignal.any([req.signal, AbortSignal.timeout(150)]) })
		//     差別：Go 的 context.WithTimeout(ctx, ...) 天生就同時繼承「使用者取消」和「自己的逾時」。
		attemptCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		err := a.down.Call(attemptCtx)
		cancel()
		a.breaker.Record(err == nil)
		if err == nil || errors.Is(err, errStopped) {
			return err
		}
		if attempt >= maxRetries || ctx.Err() != nil || !a.budget.tryRetry() {
			return err
		}
		// TS: p-retry 的 { retries: 2, factor: 2, minTimeout: 20, randomize: true }
		backoff := 20 * time.Millisecond << attempt                            // 20ms、40ms
		sleep := time.Duration(rand.Int64N(int64(backoff))) + time.Millisecond // full jitter：0 ~ backoff 之間隨機
		select {
		case <-time.After(sleep):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// breaker 極簡熔斷器（Closed → Open → Half-Open）
//
// 正式專案請用 sony/gobreaker（第 39 課、ticket-system/pkg/circuitbreaker）。
// TS: opossum 的 new CircuitBreaker(fn, { timeout, errorThresholdPercentage, resetTimeout })。
//
//	差別：opossum 自帶單次呼叫逾時；gobreaker 和這個極簡版都沒有，逾時要自己用 context.WithTimeout 包。
type breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	failures  int
	openUntil time.Time
	probing   bool
	trips     int
}

func (b *breaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true // Closed
	}
	if time.Now().Before(b.openUntil) {
		return false // Open
	}
	if b.probing {
		return false // Half-Open：已經有一個探路的請求了
	}
	b.probing = true
	return true
}

func (b *breaker) Record(ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok {
		b.failures, b.openUntil, b.probing = 0, time.Time{}, false
		return
	}
	b.failures++
	if b.probing || b.failures >= b.threshold {
		b.openUntil = time.Now().Add(b.cooldown)
		b.failures, b.probing = 0, false
		b.trips++
	}
}

// retryBudget 重試預算：重試次數最多只能是請求數的 ratio 倍（例如 10%）
// 下游出事時，就算每個請求都想重試，總重試量也不會超過正常流量的一成
type retryBudget struct {
	mu     sync.Mutex
	tokens float64
	ratio  float64
	max    float64
}

func (b *retryBudget) onRequest() {
	b.mu.Lock()
	b.tokens = min(b.tokens+b.ratio, b.max)
	b.mu.Unlock()
}

func (b *retryBudget) tryRetry() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tokens < 1-1e-9 { // 0.1 加十次在浮點數裡是 0.9999999999999999，留一點誤差
		return false
	}
	b.tokens--
	return true
}

// ==========================================================================
// 4. 事故模擬：固定 200 RPS 的使用者流量
// ==========================================================================

type phase struct {
	name    string
	latency time.Duration
}

var phases = []phase{
	{"正常 5ms", 5 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"變慢 100ms", 100 * time.Millisecond},
	{"恢復 5ms", 5 * time.Millisecond},
	{"恢復 5ms", 5 * time.Millisecond},
}

// slowRounds 下游變慢的那幾輪（phases 的索引範圍 [from, to)）
var slowRounds = [2]int{1, 7}

// summaryRounds 對比總結用的輪次：使用者「整段等待時間」都落在下游變慢期間的那幾輪
// （最後一兩輪的使用者還沒等完下游就恢復了，數字會被灌水）
var summaryRounds = [2]int{1, 5}

const (
	userRPS     = 200
	roundLength = 200 * time.Millisecond
	userTimeout = 300 * time.Millisecond // 使用者最多等 300ms 就關掉網頁 / 前面的閘道就逾時
)

type roundStat struct {
	phase      string
	sent, ok   int
	timeouts   int
	latencies  []time.Duration
	downCalls  int64
	goroutines int
	inFlight   int32
}

func (r roundStat) errRate() float64 {
	if r.sent == 0 {
		return 0
	}
	return float64(r.sent-r.ok) / float64(r.sent)
}

type simResult struct {
	rounds       []roundStat
	shed         int64
	breakerTrips int
}

// runIncident 跑一次事故模擬
// TS: Node 的「goroutine 數」最接近的指標是 event loop lag（perf_hooks.monitorEventLoopDelay）
//
//	和 process._getActiveHandles().length；Go 直接看 runtime.NumGoroutine()。
func runIncident(fixed bool) simResult {
	d := newDownstream()
	var handle func(context.Context) error
	var api *fixedAPI
	if fixed {
		api = newFixedAPI(d)
		handle = api.Handle
	} else {
		handle = (&buggyAPI{down: d}).Handle
	}

	stats := make([]roundStat, len(phases))
	var mu sync.Mutex
	var users sync.WaitGroup

	user := func(round int) {
		defer users.Done()
		ctx, cancel := context.WithTimeout(context.Background(), userTimeout)
		defer cancel()
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- handle(ctx) }() // 像 net/http：每個請求一個 handler goroutine，使用者走了它不一定會停
		var err error
		select {
		case err = <-done:
		case <-ctx.Done():
			err = ctx.Err()
		}
		elapsed := time.Since(start)
		mu.Lock()
		s := &stats[round]
		s.latencies = append(s.latencies, elapsed)
		if err == nil {
			s.ok++
		} else if errors.Is(err, context.DeadlineExceeded) {
			s.timeouts++
		}
		mu.Unlock()
	}

	interval := time.Second / userRPS
	for r, ph := range phases {
		d.latency.Store(int64(ph.latency))
		callsBefore := d.calls.Load()
		roundStart := time.Now()
		n := int(roundLength / interval)
		for i := range n {
			time.Sleep(time.Until(roundStart.Add(time.Duration(i) * interval)))
			users.Add(1)
			mu.Lock()
			stats[r].sent++
			mu.Unlock()
			go user(r)
		}
		time.Sleep(time.Until(roundStart.Add(roundLength)))
		mu.Lock()
		stats[r].phase = ph.name
		stats[r].downCalls = d.calls.Load() - callsBefore
		stats[r].goroutines = runtime.NumGoroutine()
		stats[r].inFlight = d.inFlight.Load()
		mu.Unlock()
	}
	users.Wait() // 每個使用者最多等 userTimeout

	// 演練用的緊急停止開關：真實事故裡沒有這個，只能重啟服務
	close(d.stop)
	waitGoroutinesBelow(50, time.Second)

	res := simResult{rounds: stats}
	if api != nil {
		res.shed = api.shed.Load()
		api.breaker.mu.Lock()
		res.breakerTrips = api.breaker.trips
		api.breaker.mu.Unlock()
	}
	return res
}

func waitGoroutinesBelow(n int, max time.Duration) {
	deadline := time.Now().Add(max)
	for runtime.NumGoroutine() > n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

func printRounds(res simResult) {
	fmt.Println("  輪次 下游狀態      送出  成功/秒  錯誤率  逾時   p50     p99   下游呼叫/秒  下游連線  goroutine")
	for i, r := range res.rounds {
		p50, _, p99 := percentiles(r.latencies)
		fmt.Printf("  %2d   %-10s %4d  %6.0f  %5.0f%%  %4d  %5s  %5s  %10.0f  %8d  %9d\n",
			i+1, r.phase, r.sent, float64(r.ok)/roundLength.Seconds(), r.errRate()*100, r.timeouts,
			ms(p50), ms(p99), float64(r.downCalls)/roundLength.Seconds(), r.inFlight, r.goroutines)
	}
}

type summary struct {
	okRate         float64
	p50, p99       time.Duration
	amplify        float64 // 下游呼叫數 / 使用者請求數
	peakGoroutines int
}

// summarize 統計 summaryRounds 那幾輪；goroutine 高峰看整場事故（slowRounds）
func summarize(res simResult) summary {
	var s summary
	var sent, ok int
	var calls int64
	var lats []time.Duration
	for _, r := range res.rounds[summaryRounds[0]:summaryRounds[1]] {
		sent += r.sent
		ok += r.ok
		calls += r.downCalls
		lats = append(lats, r.latencies...)
	}
	for _, r := range res.rounds[slowRounds[0]:slowRounds[1]] {
		s.peakGoroutines = max(s.peakGoroutines, r.goroutines)
	}
	s.p50, _, s.p99 = percentiles(lats)
	if sent > 0 {
		s.okRate = float64(ok) / float64(sent)
		s.amplify = float64(calls) / float64(sent)
	}
	return s
}

func percentiles(ds []time.Duration) (p50, p95, p99 time.Duration) {
	if len(ds) == 0 {
		return
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	at := func(p float64) time.Duration { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return at(0.50), at(0.95), at(0.99)
}

func ms(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

// ==========================================================================
// 5. 容量估算：Little's Law + 固定 RPS 小壓測器
// ==========================================================================

// capacityServer 一個「8 個處理槽、每個請求 10ms、最多排 40 人」的服務
// 理論上限 = 8 / 0.010s = 800 RPS
func capacityServer() *httptest.Server {
	slots := make(chan struct{}, 8)
	var waiting atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if waiting.Add(1) > 40 {
			waiting.Add(-1)
			http.Error(w, "busy", http.StatusServiceUnavailable) // load shedding：排太長就直接拒絕
			return
		}
		select {
		case slots <- struct{}{}:
			waiting.Add(-1)
		case <-r.Context().Done():
			waiting.Add(-1)
			return
		}
		defer func() { <-slots }()
		time.Sleep(10 * time.Millisecond)
		io.WriteString(w, "ok")
	}))
}

type loadResult struct {
	rps           int
	sent, ok      int
	p50, p95, p99 time.Duration
}

// loadTest 開放式（open-loop）壓測：不管回應多慢，都照固定節奏送出請求
// 這跟 k6 的 constant-arrival-rate、vegeta 的 -rate 是同一種模式；
// 「等上一個回來才送下一個」的 closed-loop 壓測會在系統變慢時自動減速，看不到真正的崩潰。
func loadTest(client *http.Client, url string, rps int, dur time.Duration) loadResult {
	var mu sync.Mutex
	var wg sync.WaitGroup
	res := loadResult{rps: rps}
	var lats []time.Duration
	interval := time.Second / time.Duration(rps)
	start := time.Now()
	for i := 0; ; i++ {
		at := start.Add(time.Duration(i) * interval)
		if at.Sub(start) >= dur {
			break
		}
		time.Sleep(time.Until(at))
		res.sent++
		wg.Go(func() {
			t0 := time.Now()
			resp, err := client.Get(url)
			ok := false
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				ok = resp.StatusCode == http.StatusOK
			}
			mu.Lock()
			lats = append(lats, time.Since(t0))
			if ok {
				res.ok++
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	res.p50, res.p95, res.p99 = percentiles(lats)
	return res
}

func runCapacity() []loadResult {
	srv := capacityServer()
	defer srv.Close()
	client := &http.Client{
		Timeout:   300 * time.Millisecond,
		Transport: &http.Transport{MaxIdleConnsPerHost: 256},
	}
	var out []loadResult
	for _, rps := range []int{200, 400, 600, 800, 1000} {
		out = append(out, loadTest(client, srv.URL, rps, 300*time.Millisecond))
	}
	client.CloseIdleConnections()
	return out
}

// measureFsync 量測這台機器上「寫一行 + fsync」要多久（ticket-system 的 WAL 每筆都這樣做）
func measureFsync() (avg, worst time.Duration, err error) {
	dir, err := os.MkdirTemp("", "ch51-wal-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(dir)
	f, err := os.OpenFile(filepath.Join(dir, "ticket.wal"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	line := []byte(`{"id":1,"operation":"grab_ticket","payload":"{\"event_id\":1,\"user_id\":\"alice\",\"quantity\":2}","status":"pending"}` + "\n")
	const n = 30
	var total time.Duration
	for range n {
		t0 := time.Now()
		if _, err := f.Write(line); err != nil {
			return 0, 0, err
		}
		if err := f.Sync(); err != nil {
			return 0, 0, err
		}
		d := time.Since(t0)
		total += d
		worst = max(worst, d)
	}
	return total / n, worst, nil
}

// ==========================================================================
// 主程式
// ==========================================================================

func main() {
	fixed := flag.Bool("fixed", false, "跑修好的版本")
	withPprof := flag.Bool("pprof", false, "開 localhost:6060 的 pprof，跑完不結束（Ctrl+C 離開）")
	flag.Parse()

	fmt.Println("==========================================")
	fmt.Println(" 第五十一課：事故演練 — 連鎖失敗與容量估算")
	fmt.Println("==========================================")

	if *withPprof {
		go func() {
			if err := http.ListenAndServe("localhost:6060", nil); err != nil {
				fmt.Println("pprof 啟動失敗：", err)
			}
		}()
		fmt.Println("pprof：http://localhost:6060/debug/pprof/goroutine?debug=1")
	}

	fmt.Printf("\n使用者流量固定 %d RPS，每人最多等 %v；下游庫存服務 10 個處理槽、最多排隊 30 人。\n", userRPS, userTimeout)
	fmt.Printf("每輪 %v，第 %d 輪起下游變慢，第 %d 輪恢復。\n", roundLength, slowRounds[0]+1, slowRounds[1]+1)

	// 先跑修正版、再跑錯誤版：錯誤版留下的重試風暴不會干擾修正版的數字
	good := runIncident(true)
	bad := runIncident(false)

	if *fixed {
		fmt.Println("\n=== 1. ✅ 修好的版本：逾時 + 退避 + 重試預算 + 熔斷 + bulkhead + load shedding ===")
		printRounds(good)
		fmt.Printf("  被 load shedding 快速拒絕：%d 次；熔斷器開啟：%d 次\n", good.shed, good.breakerTrips)
	} else {
		fmt.Println("\n=== 1. ❌ 有問題的版本：沒逾時、沒退避、重試沒上限 ===")
		printRounds(bad)
		fmt.Println("  看點：goroutine 和下游連線一路往上堆、下游呼叫量是使用者流量的幾十倍；成功率掉到 0。")
		fmt.Println("  最後一兩輪變慢期間的數字回升，是因為下游一恢復，積壓的重試被一口氣消化——")
		fmt.Println("  真實世界通常撐不到那時候：goroutine 和連線會先把記憶體、檔案描述符吃光。")
	}

	fmt.Printf("\n=== 2. 對比總結（第 %d～%d 輪：使用者整段等待都落在下游變慢期間）===\n", summaryRounds[0]+1, summaryRounds[1])
	b, g := summarize(bad), summarize(good)
	fmt.Printf("  • 成功率：          ❌ %4.0f%%  → ✅ %4.0f%%\n", b.okRate*100, g.okRate*100)
	fmt.Printf("  • p50 / p99 延遲：  ❌ %s / %s → ✅ %s / %s（被拒絕的人幾毫秒就拿到 503）\n", ms(b.p50), ms(b.p99), ms(g.p50), ms(g.p99))
	fmt.Printf("  • 下游呼叫 / 請求：  ❌ %5.1f 倍 → ✅ %4.1f 倍（重試放大倍數）\n", b.amplify, g.amplify)
	fmt.Printf("  • goroutine 高峰：   ❌ %5d   → ✅ %5d（整場事故期間）\n", b.peakGoroutines, g.peakGoroutines)
	fmt.Println("  修正版不是「全部成功」：下游只剩一半處理能力時，它快速拒絕一部分人（幾毫秒就回 503），")
	fmt.Println("  保住其他人的回應時間，也不讓自己的 goroutine 和連線堆起來。")

	fmt.Println("\n=== 3. 容量估算：Little's Law（L = λ × W）===")
	fmt.Println("  L = 系統裡同時在處理的請求數、λ = 每秒進來幾個、W = 每個請求待多久")
	fmt.Printf("  下游 10 個處理槽、每個 100ms → 最多 λ = L / W = 10 / 0.1 = %.0f RPS\n", 10/0.1)
	fmt.Printf("  要撐住 %d RPS、每個 100ms → 需要 L = %d × 0.1 = %.0f 個併發 → 只有 10 個，一定會排隊\n", userRPS, userRPS, float64(userRPS)*0.1)
	fmt.Println("  搶票系統：付款 Worker 3 個、模擬付款延遲 100ms → 付款最多 λ = 3 / 0.1 = 30 筆/秒")

	avg, worst, err := measureFsync()
	if err != nil {
		fmt.Println("  fsync 量測失敗：", err)
	} else {
		perOrder := 2 * avg // GrabTicket 寫一次 pending，CompletePayment 再寫一次 committed / failed
		fmt.Printf("  這台機器「寫一行 + fsync」：平均 %v、最慢 %v\n", avg.Round(time.Microsecond), worst.Round(time.Microsecond))
		if perOrder > 0 {
			fmt.Printf("  ticket-system 的 WAL 在同一把鎖裡 fsync，每筆訂單 2 次 → 單機上限約 1 / %v ≈ %.0f 筆/秒\n",
				perOrder.Round(time.Microsecond), 1/perOrder.Seconds())
		}
	}

	fmt.Println("\n=== 4. 小壓測器：固定 RPS 打本機服務（8 槽 × 10ms，理論上限 800 RPS）===")
	fmt.Println("   RPS   送出   成功率    p50    p95    p99")
	for _, r := range runCapacity() {
		fmt.Printf("  %4d  %5d  %6.1f%%  %5s  %5s  %5s\n", r.rps, r.sent, float64(r.ok)/float64(r.sent)*100, ms(r.p50), ms(r.p95), ms(r.p99))
	}
	fmt.Println("  拐點：利用率接近 100% 時 p99 先開始變大（開始排隊），超過上限後 p99 暴增、錯誤率才跟著上升；")
	fmt.Println("        平均值和 p50 最晚反應——要盯 p99，並在拐點前（建議利用率 70% 以下）就擴容或限流。")

	if *withPprof {
		fmt.Println("\npprof 仍在 localhost:6060 等你，按 Ctrl+C 結束")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
	}
}
