// ==========================================================================
// 第四十八課：事故演練 — DB 連線池耗盡 + 慢查詢
// ==========================================================================
//
// 這是一堂「事故演練」：訂單 API 的程式碼裡藏了幾個會「借了連線不還」的 bug，
// 再加上一條沒有索引的慢查詢。請先跑有問題的版本、看 sql.DB.Stats() 的數字，
// 自己追出原因，最後再對照 README 的解答。
//
// 你會學到什麼：
//   1. 看懂 sql.DB.Stats()：InUse、Idle、WaitCount、WaitDuration 各代表什麼
//   2. 三種「連線不歸還」：rows 沒 Close、transaction 沒 Commit/Rollback、N+1 一次佔兩條
//   3. 用 EXPLAIN QUERY PLAN 找出全表掃描，加索引前後比較
//   4. SetMaxOpenConns 該怎麼設，以及「調大連線池」為什麼治標不治本
//
// 執行方式：
//   go run ./tutorials/48-incident-db-pool            # 有問題的版本（事故現場）
//   go run ./tutorials/48-incident-db-pool -fixed     # 修好的版本
//   go run ./tutorials/48-incident-db-pool -pprof     # 同時開 pprof 在 localhost:6060，跑完不結束，Ctrl+C 離開
//   go test ./tutorials/48-incident-db-pool
//
// 資料庫：用 glebarez/sqlite（純 Go，不用 CGO）在 os.MkdirTemp 建一個臨時檔，跑完就刪。
// ==========================================================================

package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	_ "net/http/pprof" // 掛上 /debug/pprof/*（只有加 -pprof 時才真的開 port）
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ==========================================================================
// 模擬參數
// ==========================================================================

const (
	numUsers         = 200
	numOrders        = 80000
	rounds           = 6
	requestsPerRound = 60
	requestGap       = 4 * time.Millisecond   // 每 4ms 進來一個請求
	handlerTimeout   = 300 * time.Millisecond // handler 給 DB 的期限
	clientTimeout    = 400 * time.Millisecond // 使用者最多等多久就放棄
	tempDirPrefix    = "go-tutorial-48-"
)

var errNoCoupon = errors.New("餘額不足，沒有可用優惠券")

type order struct {
	ID       int64
	Amount   int64
	UserName string
}

// ==========================================================================
// 建立資料庫
// ==========================================================================

// openDB 開一個 SQLite 檔案，回傳底層的 *sql.DB
//
// gorm 底下就是標準庫的 *sql.DB：連線池的設定和 Stats() 都在它身上。
// TS: 像 new pg.Pool({ max: 4 })。差別：Go 的 *sql.DB 本身就是連線池，不需要另外建 Pool 物件。
func openDB(path string) (*sql.DB, error) {
	gdb, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	return gdb.DB()
}

// seed 建表並塞入假資料（只在模擬開始前跑一次）
func seed(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, balance INTEGER NOT NULL)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, amount INTEGER NOT NULL, created_at INTEGER NOT NULL)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // Commit 成功後再 Rollback 是無害的 no-op

	r := rand.New(rand.NewPCG(48, 48))
	for id := 1; id <= numUsers; id++ {
		if _, err := tx.Exec(`INSERT INTO users (id, name, balance) VALUES (?, ?, ?)`,
			id, fmt.Sprintf("user%03d", id), (id*37)%500); err != nil {
			return err
		}
	}
	ins, err := tx.Prepare(`INSERT INTO orders (user_id, amount, created_at) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for range numOrders {
		if _, err := ins.Exec(r.IntN(numUsers)+1, r.IntN(5000)+100, r.Int64N(1_000_000)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// listOrdersSQL 「使用者最近 10 筆訂單」——API 流量最大的查詢
const listOrdersSQL = `SELECT id, amount FROM orders WHERE user_id = ? ORDER BY created_at DESC LIMIT 10`

// ==========================================================================
// 有問題的版本（線上正在跑的程式碼）
// ==========================================================================

// listOrdersLeaky GET /users/:id/orders —— 列出最近訂單，順便帶出使用者名稱
func listOrdersLeaky(ctx context.Context, db *sql.DB, userID int) ([]order, error) {
	rows, err := db.QueryContext(ctx, listOrdersSQL, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []order
	for rows.Next() {
		var o order
		if err := rows.Scan(&o.ID, &o.Amount); err != nil {
			return nil, err
		}
		// 每一筆訂單都去查一次使用者名稱
		// TS: 像 Prisma / TypeORM 在 for 迴圈裡 await prisma.user.findUnique(...)。
		// 差別：Node 的 pg 一次 query 用完就還；這裡外層 rows 還開著（佔一條連線），
		// 內層又要再借一條——一個請求同時佔兩條。
		if err := db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, userID).Scan(&o.UserName); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// latestOrderLeaky GET /users/:id/orders/latest —— 舊程式碼，只要最新一筆
//
// TS: const client = await pool.connect(); const r = await client.query(...); return r.rows[0];
// ——忘了 client.release()。差別：pg 的 client 是你手動借的；Go 的 rows 也是「借著連線」，
// 只是沒有 release 這個字，叫 rows.Close()。
func latestOrderLeaky(db *sql.DB, userID int) (order, error) {
	rows, err := db.Query(listOrdersSQL, userID)
	if err != nil {
		return order{}, err
	}
	var o order
	if rows.Next() {
		err := rows.Scan(&o.ID, &o.Amount)
		return o, err
	}
	return o, rows.Err()
}

// checkCouponLeaky GET /users/:id/coupon —— 舊程式碼，用 transaction 讀餘額
//
// TS: await client.query('BEGIN'); ... if (x) throw ...——throw 之前沒 ROLLBACK 也沒 release()。
// 差別：Go 沒有 throw，early return 一樣會跳過後面的 Commit。
func checkCouponLeaky(db *sql.DB, userID int) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	var balance int64
	if err := tx.QueryRow(`SELECT balance FROM users WHERE id = ?`, userID).Scan(&balance); err != nil {
		return 0, err
	}
	if balance < 100 {
		return 0, errNoCoupon
	}
	var cnt int64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM orders WHERE user_id = ? AND amount > 4000`, userID).Scan(&cnt); err != nil {
		return 0, err
	}
	return cnt, tx.Commit()
}

// ==========================================================================
// 修好的版本
// ==========================================================================

// listOrdersFixed 一次 JOIN 拿完，rows 一定 Close
func listOrdersFixed(ctx context.Context, db *sql.DB, userID int) ([]order, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT o.id, o.amount, u.name
		FROM orders o JOIN users u ON u.id = o.user_id
		WHERE o.user_id = ? ORDER BY o.created_at DESC LIMIT 10`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]order, 0, 10)
	for rows.Next() {
		var o order
		if err := rows.Scan(&o.ID, &o.Amount, &o.UserName); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// latestOrderFixed 只要一筆就用 QueryRowContext：Scan 完自動把連線還回去
func latestOrderFixed(ctx context.Context, db *sql.DB, userID int) (order, error) {
	var o order
	err := db.QueryRowContext(ctx, listOrdersSQL, userID).Scan(&o.ID, &o.Amount)
	if errors.Is(err, sql.ErrNoRows) {
		return o, nil
	}
	return o, err
}

// checkCouponFixed BeginTx 帶 ctx，並且 defer Rollback
func checkCouponFixed(ctx context.Context, db *sql.DB, userID int) (int64, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	// TS: try { await client.query('BEGIN'); ... await client.query('COMMIT') }
	//     catch (e) { await client.query('ROLLBACK'); throw e } finally { client.release() }
	// 差別：Go 一行 defer tx.Rollback() 就涵蓋所有 return 路徑；Commit 之後再 Rollback 是 no-op。
	defer tx.Rollback()

	var balance int64
	if err := tx.QueryRowContext(ctx, `SELECT balance FROM users WHERE id = ?`, userID).Scan(&balance); err != nil {
		return 0, err
	}
	if balance < 100 {
		return 0, errNoCoupon
	}
	var cnt int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE user_id = ? AND amount > 4000`, userID).Scan(&cnt); err != nil {
		return 0, err
	}
	return cnt, tx.Commit()
}

// ==========================================================================
// 兩種版本的設定差異
// ==========================================================================

type service struct {
	db    *sql.DB
	fixed bool
}

// configure 設定連線池（以及修好版要加的索引）
func configure(db *sql.DB, fixed bool) error {
	if !fixed {
		db.SetMaxOpenConns(6)
		return nil
	}
	// TS: new pg.Pool({ max: 10, idleTimeoutMillis: 300_000, connectionTimeoutMillis: 300 })。
	// 差別：Go 沒有「借連線逾時」設定，等多久由每次查詢帶的 ctx 決定。
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(10)
	db.SetConnMaxIdleTime(5 * time.Minute)
	_, err := db.Exec(`CREATE INDEX idx_orders_user_created ON orders(user_id, created_at)`)
	return err
}

// handle 模擬一個 HTTP 請求：依編號分流到三個 API
func (s *service) handle(ctx context.Context, id int) error {
	ctx, cancel := context.WithTimeout(ctx, handlerTimeout)
	defer cancel()
	userID := id%numUsers + 1

	switch {
	case id%60 == 13: // 約 1.7% 流量：最新一筆訂單
		if s.fixed {
			_, err := latestOrderFixed(ctx, s.db, userID)
			return err
		}
		_, err := latestOrderLeaky(s.db, userID)
		return err
	case id%60 == 43: // 約 1.7% 流量：查優惠券
		var err error
		if s.fixed {
			_, err = checkCouponFixed(ctx, s.db, userID)
		} else {
			_, err = checkCouponLeaky(s.db, userID)
		}
		if errors.Is(err, errNoCoupon) {
			return nil // 業務上的「沒有」不算錯誤
		}
		return err
	default: // 其餘：訂單列表
		if s.fixed {
			_, err := listOrdersFixed(ctx, s.db, userID)
			return err
		}
		_, err := listOrdersLeaky(ctx, s.db, userID)
		return err
	}
}

// ==========================================================================
// 模擬流量 + 印指標
// ==========================================================================

type roundResult struct {
	p50, p99 time.Duration
	errors   int
}

// runRound 每 requestGap 送一個請求；使用者最多等 clientTimeout，超過就算失敗
func (s *service) runRound(startID, n int) roundResult {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		lat     []time.Duration
		errsCnt int
	)
	for i := range n {
		wg.Go(func() {
			start := time.Now()
			done := make(chan error, 1) // 有緩衝：使用者放棄了，handler 也能把結果放下就走（第 47 課）
			go func() { done <- s.handle(context.Background(), startID+i) }()

			var err error
			select {
			case err = <-done:
			case <-time.After(clientTimeout):
				err = context.DeadlineExceeded
			}
			mu.Lock()
			lat = append(lat, time.Since(start))
			if err != nil {
				errsCnt++
			}
			mu.Unlock()
		})
		time.Sleep(requestGap)
	}
	wg.Wait()

	slices.Sort(lat)
	return roundResult{
		p50:    lat[len(lat)*50/100],
		p99:    lat[len(lat)*99/100],
		errors: errsCnt,
	}
}

// explain 印出查詢計畫
func explain(db *sql.DB, query string, args ...any) (string, error) {
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			return "", err
		}
		lines = append(lines, detail)
	}
	return strings.Join(lines, " | "), rows.Err()
}

// avgQueryTime 單獨跑 n 次查詢，算平均耗時（沒有併發，量的是查詢本身）
func avgQueryTime(db *sql.DB, n int) (time.Duration, error) {
	start := time.Now()
	for i := range n {
		rows, err := db.Query(listOrdersSQL, i%numUsers+1)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
		}
		rows.Close()
	}
	return time.Since(start) / time.Duration(n), nil
}

func ms(d time.Duration) string { return fmt.Sprintf("%.0fms", float64(d.Microseconds())/1000) }

// cleanupOldTempDirs 刪掉之前執行留下的臨時資料夾。
// 有問題的版本結束時，被洩漏的連線還開著 DB 檔，Windows 上刪不掉；等 process 結束、
// 下次執行時再清。（Linux / macOS 上這裡通常什麼都不用做。）
func cleanupOldTempDirs() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), tempDirPrefix+"*"))
	for _, d := range old {
		os.RemoveAll(d)
	}
}

func main() {
	fixed := flag.Bool("fixed", false, "執行修好的版本")
	withPprof := flag.Bool("pprof", false, "開啟 pprof 在 localhost:6060，模擬結束後保持開著直到 Ctrl+C")
	flag.Parse()

	cleanupOldTempDirs()
	dir, err := os.MkdirTemp("", tempDirPrefix)
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir) // 修好的版本一定刪得掉；有問題的版本見 cleanupOldTempDirs

	db, err := openDB(filepath.Join(dir, "shop.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := seed(db); err != nil {
		log.Fatal(err)
	}
	if err := configure(db, *fixed); err != nil {
		log.Fatal(err)
	}

	if *withPprof {
		go func() {
			log.Println("pprof 已開啟：http://localhost:6060/debug/pprof/goroutine?debug=1")
			if err := http.ListenAndServe("localhost:6060", nil); err != nil {
				log.Println("pprof 啟動失敗：", err)
			}
		}()
	}

	mode := "有問題的版本"
	if *fixed {
		mode = "修好的版本 -fixed"
	}
	fmt.Printf("=== 第 48 課：訂單 API 模擬（%s）===\n", mode)
	fmt.Printf("users=%d orders=%d，MaxOpenConns=%d，每輪 %d 個請求（每 %v 一個）\n\n",
		numUsers, numOrders, db.Stats().MaxOpenConnections, requestsPerRound, requestGap)

	plan, err := explain(db, listOrdersSQL, 1)
	if err != nil {
		log.Fatal(err)
	}
	avg, err := avgQueryTime(db, 50)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("慢查詢檢查：%s\n  EXPLAIN QUERY PLAN → %s\n  單次平均 %s\n\n",
		listOrdersSQL, plan, fmt.Sprintf("%.2fms", float64(avg.Microseconds())/1000))

	// TS: pg.Pool 只有 pool.totalCount / idleCount / waitingCount 三個數字；
	// Go 的 db.Stats() 多了「累計等了幾次、等了多久」，最適合畫在監控上。
	fmt.Printf("%-6s %6s %6s %6s %10s %12s %7s %7s %6s\n",
		"輪次", "Open", "InUse", "Idle", "WaitCount", "WaitDuration", "p50", "p99", "失敗")
	s := &service{db: db, fixed: *fixed}
	var first, last roundResult
	for r := 1; r <= rounds; r++ {
		res := s.runRound((r-1)*requestsPerRound, requestsPerRound)
		time.Sleep(50 * time.Millisecond) // 等收尾，量的是「這輪結束後」的閒置狀態
		st := db.Stats()
		fmt.Printf("%-6s %6d %6d %6d %10d %12s %7s %7s %6d\n",
			fmt.Sprintf("第%d輪", r), st.OpenConnections, st.InUse, st.Idle,
			st.WaitCount, st.WaitDuration.Round(time.Millisecond), ms(res.p50), ms(res.p99), res.errors)
		if r == 1 {
			first = res
		}
		last = res
	}

	st := db.Stats()
	fmt.Printf("\n總結（%s）：p99 %s → %s，失敗 %d → %d / %d，閒置時 InUse=%d / Max=%d，累計 WaitCount=%d\n",
		mode, ms(first.p99), ms(last.p99), first.errors, last.errors, requestsPerRound,
		st.InUse, st.MaxOpenConnections, st.WaitCount)
	if st.InUse > 0 {
		fmt.Println("⚠️  沒有任何請求在跑，InUse 卻不是 0——有連線被借走沒還。")
	} else {
		fmt.Println("✅ 流量結束後 InUse 回到 0，連線都有歸還。")
	}

	if *withPprof {
		fmt.Println("\npprof 還開著。另開終端機試試：")
		fmt.Println("  curl -s \"http://localhost:6060/debug/pprof/goroutine?debug=1\" | head -60")
		fmt.Println("按 Ctrl+C 結束。")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		<-ctx.Done()
	}
}
