// ==========================================================================
// 第五十課：事故演練 — 死鎖與卡死（Deadlock）
// ==========================================================================
//
// 這一課是一場「事故演練」：服務沒有崩潰、CPU 很低、goroutine 數量不再變化，
// 但某些 API 就是不回應。你要用 goroutine dump 找出誰卡在哪裡，然後修好它。
//
// 你會學到什麼：
//   1. 三種最常見的卡死：兩把鎖加鎖順序相反、sync.Mutex 不可重入、channel 雙方互等
//   2. 怎麼看 /debug/pprof/goroutine?debug=2 的輸出（sync.Mutex.Lock、chan send）
//   3. 為什麼 Go 的「all goroutines are asleep - deadlock!」在真正的服務裡幾乎不會出現
//   4. 修法：固定加鎖順序、縮小臨界區、拆出 xxxLocked() 輔助函式、TryLock、用 context 設逾時
//
// 執行方式：
//   go run ./tutorials/50-incident-deadlock           # 跑有問題的版本（約 3 秒結束，不會真的永久卡住）
//   go run ./tutorials/50-incident-deadlock -fixed    # 跑修好的版本
//   go run ./tutorials/50-incident-deadlock -pprof    # 跑完後保留 localhost:6060 讓你用 pprof 看（Ctrl+C 結束）
// ==========================================================================

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	_ "net/http/pprof" // 只在 -pprof 時才真的開 :6060；import 只是把 handler 掛到 DefaultServeMux
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// childEnv 設了這個環境變數時，程式扮演「整個程式都卡住」的子行程（見 demoAllAsleep）
const childEnv = "CH50_ALL_ASLEEP_CHILD"

// ==========================================================================
// 1. 場景一：轉帳服務 — 兩把鎖、加鎖順序相反
// ==========================================================================

// Account 銀行帳戶，每個帳戶一把鎖
// TS: Node 單執行緒，class Account { balance = 0 } 不需要鎖，同一個 process 裡不會出現 Mutex 死鎖。
//
//	但 Node 一樣會「互等」：兩個交易在資料庫裡用相反順序 SELECT ... FOR UPDATE，就是同一種死鎖，
//	只是 PostgreSQL / MySQL 會偵測到並讓其中一個失敗（deadlock detected），Go 的 sync.Mutex 不會。
type Account struct {
	ID      int
	mu      sync.Mutex
	balance int
}

// riskCheck 模擬「風控檢查」這種慢動作（查黑名單、打外部 API）
func riskCheck() { time.Sleep(20 * time.Millisecond) }

// transferBuggy ❌ 錯誤版：先鎖「轉出」再鎖「轉入」
//
// A→B 先鎖 A 再等 B；同一時間 B→A 先鎖 B 再等 A。兩邊都拿著一把、等另一把，永遠等不到。
// 在鎖裡面做 riskCheck 這種慢事，讓「兩邊都剛好拿到第一把」的機率從偶爾變成幾乎必然。
func transferBuggy(from, to *Account, amount int) error {
	from.mu.Lock()
	defer from.mu.Unlock()

	riskCheck() // 在臨界區裡做慢事：放大了死鎖機率，也拖慢所有要用這個帳戶的人

	to.mu.Lock()
	defer to.mu.Unlock()

	if from.balance < amount {
		return errInsufficient
	}
	from.balance -= amount
	to.balance += amount
	return nil
}

// transferFixed ✅ 修正版：
//  1. 慢的風控檢查移到鎖外（縮小臨界區）
//  2. 不管誰轉給誰，一律「ID 小的先鎖」——全系統只有一種加鎖順序，就不可能形成環
func transferFixed(from, to *Account, amount int) error {
	if from == to {
		return errors.New("不能轉給自己")
	}

	riskCheck() // 不需要鎖的事，先在鎖外做完

	first, second := from, to
	if second.ID < first.ID {
		first, second = second, first
	}
	first.mu.Lock()
	defer first.mu.Unlock()
	second.mu.Lock()
	defer second.mu.Unlock()

	if from.balance < amount {
		return errInsufficient
	}
	from.balance -= amount
	to.balance += amount
	return nil
}

var errInsufficient = errors.New("餘額不足")

// bank 一個極簡的 HTTP 轉帳服務
type bank struct {
	accounts map[string]*Account
	transfer func(from, to *Account, amount int) error
}

func newBank(fixed bool) *bank {
	b := &bank{accounts: map[string]*Account{}, transfer: transferBuggy}
	if fixed {
		b.transfer = transferFixed
	}
	for i, name := range []string{"A", "B", "C", "D"} {
		b.accounts[name] = &Account{ID: i + 1, balance: 1000}
	}
	return b
}

func (b *bank) total() int {
	sum := 0
	for _, a := range b.accounts {
		a.mu.Lock()
		sum += a.balance
		a.mu.Unlock()
	}
	return sum
}

func (b *bank) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	})
	mux.HandleFunc("POST /transfer", func(w http.ResponseWriter, r *http.Request) {
		from, to := b.accounts[r.URL.Query().Get("from")], b.accounts[r.URL.Query().Get("to")]
		amount, _ := strconv.Atoi(r.URL.Query().Get("amount"))
		if from == nil || to == nil || amount <= 0 {
			http.Error(w, "參數錯誤", http.StatusBadRequest)
			return
		}
		if err := b.transfer(from, to, amount); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		io.WriteString(w, "ok")
	})
	return mux
}

// call 打一次 API，回傳「HTTP 狀態碼或錯誤」與耗時
// TS: fetch(url, { signal: AbortSignal.timeout(500) })。差別：Go 的 http.Client{Timeout} 是 client 端放棄等待，
//
//	伺服器那邊卡住的 goroutine 並不會因此被叫醒——它還是卡在 Lock 上，跟 Node 的 await 永遠不 resolve 一樣。
func call(client *http.Client, method, url string) (string, time.Duration) {
	start := time.Now()
	req, _ := http.NewRequest(method, url, nil)
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timeout") {
			return "逾時（沒有回應）", elapsed
		}
		return "錯誤：" + err.Error(), elapsed
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.Status, elapsed
}

type bankResult struct {
	pairOK       int           // A→B、B→A 同時轉，成功幾筆（滿分 2）
	stressOK     int           // 壓力測試成功筆數
	stressTotal  int           // 壓力測試總筆數
	stressTime   time.Duration // 壓力測試耗時
	totalBalance int           // 總餘額（應該永遠是 4000）
	stuck        []stuckG      // 卡住的 goroutine
}

// runBank 跑場景一。verbose=false 時只回傳數字（用來做最後的對比）
func runBank(fixed, verbose bool) bankResult {
	logf := func(format string, a ...any) {
		if verbose {
			fmt.Printf(format, a...)
		}
	}
	b := newBank(fixed)
	srv := httptest.NewServer(b.handler())
	// 注意：錯誤版不呼叫 srv.Close()——Close 會等所有 handler 結束，而卡住的 handler 永遠不會結束

	client := &http.Client{Timeout: 500 * time.Millisecond}
	var res bankResult

	logf("服務啟動：%s（4 個帳戶，各 1000 元）\n\n", srv.URL)
	logf("[%s] 同時送出 A→B 100 元、B→A 50 元\n", clock())

	var wg sync.WaitGroup
	var okCount atomic.Int32
	for _, q := range []string{"from=A&to=B&amount=100", "from=B&to=A&amount=50"} {
		wg.Go(func() {
			status, d := call(client, http.MethodPost, srv.URL+"/transfer?"+q)
			if status == "200 OK" {
				okCount.Add(1)
			}
			logf("  POST /transfer?%s → %s（%v）\n", q, status, d.Round(time.Millisecond))
		})
	}
	wg.Wait()
	res.pairOK = int(okCount.Load())

	logf("[%s] 再看看其他 API\n", clock())
	type probe struct{ method, path string }
	probes := []probe{
		{http.MethodGet, "/healthz"},
		{http.MethodPost, "/transfer?from=C&to=D&amount=10"},
		{http.MethodPost, "/transfer?from=A&to=C&amount=10"},
	}
	results := make([]string, len(probes))
	for i, p := range probes {
		wg.Go(func() {
			status, d := call(client, p.method, srv.URL+p.path)
			results[i] = fmt.Sprintf("  %-4s %-32s → %s（%v）", p.method, p.path, status, d.Round(time.Millisecond))
		})
	}
	wg.Wait()
	for _, line := range results {
		logf("%s\n", line)
	}

	if fixed {
		// 修正版多做一個壓力測試：20 個 client 隨機互轉 400 次
		names := []string{"A", "B", "C", "D"}
		start := time.Now()
		var stressOK atomic.Int32
		const workers, perWorker = 20, 20
		for w := range workers {
			wg.Go(func() {
				for i := range perWorker {
					from, to := names[(w+i)%4], names[(w+i+1+i%3)%4]
					if status, _ := call(client, http.MethodPost, fmt.Sprintf("%s/transfer?from=%s&to=%s&amount=1", srv.URL, from, to)); status == "200 OK" {
						stressOK.Add(1)
					}
				}
			})
		}
		wg.Wait()
		res.stressOK, res.stressTotal, res.stressTime = int(stressOK.Load()), workers*perWorker, time.Since(start)
		res.totalBalance = b.total()
		logf("[%s] 壓力測試：20 個 client 隨機互轉 %d 次 → 成功 %d 次，耗時 %v，總餘額 %d（應為 4000）\n",
			clock(), res.stressTotal, res.stressOK, res.stressTime.Round(time.Millisecond), res.totalBalance)
		srv.Close()
		return res
	}

	// 錯誤版：觀察症狀
	logf("[%s] goroutine 數量取樣：", clock())
	for i := range 3 {
		logf("%d ", runtime.NumGoroutine())
		if i < 2 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	logf("（沒有新流量時完全不變——不是忙，是在等）\n")
	res.stuck = stuckGoroutines("transfer")
	return res
}

// ==========================================================================
// 2. 場景二：sync.Mutex 不可重入 — 同一個 goroutine 鎖兩次
// ==========================================================================

// Wallet 錢包
type Wallet struct {
	mu      sync.Mutex
	balance int
}

// Balance 對外的查詢方法：自己會加鎖
func (w *Wallet) Balance() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.balance
}

// WithdrawBuggy ❌ 已經拿著鎖，又呼叫會加鎖的 Balance()
// TS: JS 沒有可重入的問題可以類比，最接近的是「在 async 函式裡 await 一個要等自己先完成才會 resolve 的 Promise」：
//
//	const p = new Promise(r => (resolveLater = r)); await p; resolveLater(); —— 永遠走不到 resolveLater。
func (w *Wallet) WithdrawBuggy(amount int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Balance() < amount { // ← 第二次 Lock：Go 的 Mutex 不認得「是我自己」，直接卡死
		return errInsufficient
	}
	w.balance -= amount
	return nil
}

// balanceLocked 呼叫端必須已經持有 w.mu（慣例：函式名加 Locked 後綴）
func (w *Wallet) balanceLocked() int { return w.balance }

// WithdrawFixed ✅ 鎖內只呼叫「不加鎖」的 xxxLocked 版本
func (w *Wallet) WithdrawFixed(amount int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.balanceLocked() < amount {
		return errInsufficient
	}
	w.balance -= amount
	return nil
}

// ==========================================================================
// 3. 場景三：channel 雙方互等
// ==========================================================================

// reconcile 對帳：兩個 goroutine 先把自己的筆數「交給對方」，再收對方的筆數
//
// 錯誤版用無緩衝 channel：送出要等對方來收，可是對方也正在等我收——兩邊都卡在 chan send。
// 修正版：channel 給 1 格緩衝（送出不必等對方），再用 context 加上逾時當保險。
func reconcile(ctx context.Context, fixed bool) (int, error) {
	buf := 0
	if fixed {
		buf = 1
	}
	aToB, bToA := make(chan int, buf), make(chan int, buf)
	results := make(chan int, 2)

	// TS: 最像兩個 async 函式互相 await 對方的 Promise：const a = async () => { await bReady; ... }。
	//     差別：Node 沒有「卡住的執行緒」可以 dump，只會有一個永遠 pending 的 Promise，連 stack 都看不到。
	worker := func(out chan<- int, in <-chan int, mine int) {
		select {
		case out <- mine:
		case <-ctx.Done():
			return
		}
		select {
		case theirs := <-in:
			results <- mine + theirs
		case <-ctx.Done():
		}
	}
	if fixed {
		go worker(aToB, bToA, 120)
		go worker(bToA, aToB, 80)
	} else {
		// 錯誤版沒有 ctx：實務上常見的寫法就是直接 out <- mine
		go func() { aToB <- 120; results <- 120 + <-bToA }()
		go func() { bToA <- 80; results <- 80 + <-aToB }()
	}

	select {
	case sum := <-results:
		return sum, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// ==========================================================================
// 4. 修法補充：TryLock 與「可以設逾時的鎖」（只在修正版示範）
// ==========================================================================

// CtxMutex 用容量 1 的 channel 做出「可以帶 context 的鎖」
// sync.Mutex 沒有 LockWithTimeout；需要逾時的地方就換成這種寫法
// TS: 類似 async-mutex 的 mutex.runExclusive() 搭配 Promise.race([acquire, AbortSignal.timeout(100)])
type CtxMutex struct{ ch chan struct{} }

func NewCtxMutex() *CtxMutex { return &CtxMutex{ch: make(chan struct{}, 1)} }

// Lock 拿到鎖回傳 nil；ctx 先到期回傳 ctx.Err()
func (m *CtxMutex) Lock(ctx context.Context) error {
	select {
	case m.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Unlock 釋放鎖
func (m *CtxMutex) Unlock() { <-m.ch }

func demoLockTimeouts() {
	fmt.Println("\n=== 4. 拿不到鎖時不要乾等 ===")

	var mu sync.Mutex
	mu.Lock() // 假裝有人拿著鎖不放
	// TryLock 立刻回答「拿得到 / 拿不到」，不會等
	fmt.Printf("  sync.Mutex.TryLock()：%v（拿不到就立刻回 false，呼叫端可以回 503 或稍後再試）\n", mu.TryLock())
	mu.Unlock()

	m := NewCtxMutex()
	_ = m.Lock(context.Background()) // 有人拿著
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := m.Lock(ctx)
	fmt.Printf("  CtxMutex.Lock(100ms 逾時)：%v（等了 %v 就放棄，不會永遠卡住）\n", err, time.Since(start).Round(10*time.Millisecond))
	m.Unlock()
	fmt.Println("  取捨：TryLock / 逾時只是「止血」——卡住變成錯誤回應，但根因（加鎖順序）還是要修。")
	fmt.Println("        Go 官方文件也提醒：TryLock 的正確用法很少見，常常代表設計上有更深的問題。")
}

// ==========================================================================
// 5. 為什麼 runtime 沒有幫你抓到？（只在錯誤版示範）
// ==========================================================================

// childAllAsleep 子行程：整個程式只有 main 一個 goroutine，而它鎖了兩次
func childAllAsleep() {
	var mu sync.Mutex
	mu.Lock()
	mu.Lock() // 所有 goroutine 都睡著了 → runtime 直接 fatal error
}

func demoAllAsleep() {
	fmt.Println("\n=== 4. 為什麼 Go 沒有自動報 deadlock？ ===")
	exe, err := os.Executable()
	if err != nil {
		fmt.Println("  （找不到執行檔，略過）", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	out, err := cmd.CombinedOutput()
	firstLine, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	fmt.Println("  子行程：只有 main 一個 goroutine，鎖了兩次同一把 Mutex")
	fmt.Printf("    → %s（exit code %d）\n", firstLine, code)
	fmt.Printf("  本行程：上面那些 goroutine 一樣卡死，但 main、HTTP server 還活著（現在 goroutine 數 %d）\n", runtime.NumGoroutine())
	fmt.Println("    → runtime 只有在「全部」goroutine 都卡住時才會報錯；真正的服務永遠有 listener 在跑，所以永遠不會報")
}

// ==========================================================================
// 6. goroutine dump 解析
// ==========================================================================

// stuckG 一個卡住的 goroutine 摘要
type stuckG struct {
	ID    string
	State string // sync.Mutex.Lock、chan send、chan receive ...
	Func  string // 卡住時最內層的 main.* 函式
	Where string // 檔名:行號
}

// stuckGoroutines 等同 curl /debug/pprof/goroutine?debug=2，再挑出卡在鎖或 channel、而且經過 main.* 的 goroutine
// funcFilter 不為空時，只留函式名稱包含它的
func stuckGoroutines(funcFilter string) []stuckG {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 2) // debug=2：跟 panic 時印的格式一樣
	var out []stuckG
	for _, block := range strings.Split(buf.String(), "\n\n") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		header := lines[0] // goroutine 42 [sync.Mutex.Lock]:
		if !strings.HasPrefix(header, "goroutine ") {
			continue
		}
		id := strings.Fields(header)[1]
		state := header[strings.Index(header, "[")+1 : strings.LastIndex(header, "]")]
		state, _, _ = strings.Cut(state, ",") // "[chan send, 2 minutes]" → "chan send"
		if !strings.Contains(state, "Lock") && !strings.HasPrefix(state, "chan ") {
			continue
		}
		for i := 1; i+1 < len(lines); i += 2 {
			fn := lines[i]
			if !strings.HasPrefix(fn, "main.") {
				continue
			}
			if p := strings.LastIndex(fn, "("); p > 0 {
				fn = fn[:p]
			}
			loc := strings.TrimSpace(lines[i+1])
			loc, _, _ = strings.Cut(loc, " +0x")
			if funcFilter == "" || strings.Contains(fn, funcFilter) {
				out = append(out, stuckG{ID: id, State: state, Func: fn, Where: filepath.Base(loc)})
			}
			break
		}
	}
	return out
}

func printStuck(gs []stuckG) {
	fmt.Printf("  共 %d 個 goroutine 卡住：\n", len(gs))
	for _, g := range gs {
		fmt.Printf("    goroutine %-4s [%s]  %s  %s\n", g.ID, g.State, g.Func, g.Where)
	}
}

// ==========================================================================
// 主程式
// ==========================================================================

var startTime = time.Now()

func clock() string { return fmt.Sprintf("+%4dms", time.Since(startTime).Milliseconds()) }

type summary struct {
	bank       bankResult
	walletOK   bool
	reconcile  string
	stuckTotal int
}

func runAll(fixed, verbose bool) summary {
	var s summary
	say := func(a ...any) {
		if verbose {
			fmt.Println(a...)
		}
	}

	say("\n=== 1. 轉帳服務：A→B 與 B→A 同時發生 ===")
	s.bank = runBank(fixed, verbose)
	if verbose && !fixed {
		fmt.Println("\n  看 goroutine dump（等同 curl localhost:6060/debug/pprof/goroutine?debug=2 再整理）：")
		printStuck(s.bank.stuck)
	}

	say("\n=== 2. 錢包：鎖裡面又呼叫會加鎖的方法 ===")
	w := &Wallet{balance: 500}
	done := make(chan error, 1)
	go func() {
		if fixed {
			done <- w.WithdrawFixed(100)
		} else {
			done <- w.WithdrawBuggy(100)
		}
	}()
	select {
	case err := <-done:
		s.walletOK = err == nil
		if verbose {
			fmt.Printf("  提領 100 元 → 完成（err=%v），餘額 %d\n", err, w.Balance())
		}
	case <-time.After(200 * time.Millisecond):
		if verbose {
			fmt.Println("  提領 100 元 → 200ms 沒有回應，判定卡住")
			printStuck(stuckGoroutines("Wallet"))
		}
	}

	say("\n=== 3. 對帳：兩個 goroutine 互相交換資料 ===")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	sum, err := reconcile(ctx, fixed)
	cancel()
	if err != nil {
		s.reconcile = "200ms 逾時"
		if verbose {
			fmt.Printf("  對帳 → %v（被外面的逾時救回來，但兩個 worker 還卡著）\n", err)
			printStuck(stuckGoroutines("reconcile"))
		}
	} else {
		s.reconcile = fmt.Sprintf("完成（合計 %d 筆）", sum)
		if verbose {
			fmt.Printf("  對帳 → 合計 %d 筆\n", sum)
		}
	}

	if !fixed {
		s.stuckTotal = len(stuckGoroutines(""))
	}
	return s
}

func main() {
	if os.Getenv(childEnv) == "1" {
		childAllAsleep()
		return
	}

	fixed := flag.Bool("fixed", false, "跑修好的版本")
	withPprof := flag.Bool("pprof", false, "開 localhost:6060 的 pprof，跑完不結束（Ctrl+C 離開）")
	flag.Parse()

	fmt.Println("==========================================")
	fmt.Println(" 第五十課：事故演練 — 死鎖與卡死")
	fmt.Println("==========================================")

	if *withPprof {
		// TS: Node 沒有內建的「列出所有卡住的工作」端點；最接近的是 --inspect 接 Chrome DevTools，
		//     或用 perf_hooks.monitorEventLoopDelay() 看 event loop lag。Go 只要 import net/http/pprof 就有。
		go func() {
			if err := http.ListenAndServe("localhost:6060", nil); err != nil {
				fmt.Println("pprof 啟動失敗：", err)
			}
		}()
		fmt.Println("pprof：http://localhost:6060/debug/pprof/goroutine?debug=2")
	}

	mode := "❌ 有問題的版本"
	if *fixed {
		mode = "✅ 修好的版本"
	}
	fmt.Println("模式：" + mode)

	current := runAll(*fixed, true)
	if *fixed {
		demoLockTimeouts()
	} else {
		demoAllAsleep()
	}

	// 另一個版本安靜地跑一次，拿數字來對比
	other := runAll(!*fixed, false)
	bad, good := current, other
	if *fixed {
		bad, good = other, current
	}

	fmt.Println("\n=== 對比總結（❌ 錯誤版 → ✅ 修正版）===")
	fmt.Printf("  • A→B / B→A 同時轉帳：  ❌ %d/2 成功，其餘逾時 → ✅ %d/2 成功\n", bad.bank.pairOK, good.bank.pairOK)
	fmt.Printf("  • 400 次隨機互轉：      ❌ 不敢跑 → ✅ %d/%d 成功，耗時 %v，總額 %d\n",
		good.bank.stressOK, good.bank.stressTotal, good.bank.stressTime.Round(time.Millisecond), good.bank.totalBalance)
	fmt.Printf("  • 鎖內呼叫 Balance()：  ❌ %s → ✅ %s\n", okText(bad.walletOK), okText(good.walletOK))
	fmt.Printf("  • 兩個 goroutine 交換：  ❌ %s → ✅ %s\n", bad.reconcile, good.reconcile)
	fmt.Printf("  • 卡住的 goroutine：    ❌ %d 個（永遠不會自己好）→ ✅ 0 個\n", bad.stuckTotal)
	fmt.Println("\n  症狀：程式沒崩、/healthz 正常、CPU 幾乎是 0、goroutine 數不動——只有某些請求永遠不回。")
	fmt.Println("  修法：固定加鎖順序、鎖內不做慢事、鎖內只呼叫 xxxLocked()、channel 給緩衝並用 context 設逾時。")

	if *withPprof {
		fmt.Println("\npprof 仍在 localhost:6060 等你：")
		fmt.Println("  curl \"http://localhost:6060/debug/pprof/goroutine?debug=2\"")
		fmt.Println("  go tool pprof http://localhost:6060/debug/pprof/goroutine")
		fmt.Println("按 Ctrl+C 結束")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
	}
}

func okText(ok bool) string {
	if ok {
		return "完成"
	}
	return "卡死（200ms 沒回應）"
}
