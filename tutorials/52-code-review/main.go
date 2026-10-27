// ==========================================================================
// 第五十二課：Code Review 實戰
// ==========================================================================
//
// prs/ 資料夾裡有 9 個「看起來很合理」的 PR，每個都是對這個 repo 現有程式碼的修改，也都藏著問題。
// 先自己 review，再用這支程式把 bug「跑出來」，證明你的 comment 是對的。
//
// 你會學到什麼：
//   1. review 的優先順序：正確性 > 併發 > 錯誤處理 > 資源釋放 > 可讀性
//   2. 好的 review comment：指出情境、附上證據（重現步驟或測試）、給修法、標嚴重度
//   3. Go 特有的 review 重點：check-then-act 競態、GORM 會把 struct 的主鍵當查詢條件、
//      ctx 取消要和「業務失敗」分開、go vet 會擋什麼
//
// 執行方式：
//   go run ./tutorials/52-code-review          # 列出所有 PR
//   go run ./tutorials/52-code-review -pr 4    # 重現第 4 個 PR 的 bug：錯誤版 vs 修正版
//   go run ./tutorials/52-code-review -pr all  # 全部跑一遍
// ==========================================================================

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/glebarez/sqlite" // 純 Go 的 SQLite 驅動，不需要 CGO（PR #8 的重點）
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type pr struct {
	title, level, file string
	run                func()
}

var prs = []pr{
	{"CQRS：把事件記錄集中到 applyEvent，少寫一行 append", "⭐⭐", "prs/01-cqrs-apply-event.md", runPR1},
	{"OTel：Resource 加上 semconv Schema URL，符合規範", "⭐⭐", "prs/02-otel-schema-url.md", runPR2},
	{"搶票：重啟時從 DB 重算剩餘票數", "⭐⭐", "prs/03-seed-remaining-stock.md", runPR3},
	{"付款 Worker：加上冪等檢查，避免 MQ 重送造成重複扣款", "⭐⭐⭐", "prs/04-idempotency-check-then-act.md", runPR4},
	{"測試：驗證 WAL 恢復後的訂單狀態", "⭐⭐", "prs/05-gorm-reuse-struct.md", runPR5},
	{"搶票：付款失敗時把訂單標記為 failed", "⭐⭐", "prs/06-payment-failure-business-rules.md", runPR6},
	{"統一各章節標題的輸出格式", "⭐", "prs/07-go-vet-println.md", runPR7},
	{"Dockerfile：開啟 CGO 以支援 SQLite", "⭐", "prs/08-dockerfile-cgo.md", runPR8},
	{"付款 Worker：支援 graceful shutdown", "⭐⭐⭐", "prs/09-worker-shutdown-ctx.md", runPR9},
}

func main() {
	which := flag.String("pr", "", "要重現的 PR 編號（1～9），或 all")
	flag.Parse()

	fmt.Println("==========================================")
	fmt.Println(" 第五十二課：Code Review 實戰")
	fmt.Println("==========================================")

	switch *which {
	case "":
		fmt.Println("\n待 review 的 PR（先讀 prs/ 裡的描述與 diff，自己找問題，再回來跑重現）：")
		for i, p := range prs {
			fmt.Printf("  #%d %-6s %s\n       %s\n", i+1, p.level, p.title, p.file)
		}
		fmt.Println("\n重現某個 PR：go run ./tutorials/52-code-review -pr 1")
	case "all":
		for i := range prs {
			runOne(i)
		}
	default:
		var n int
		if _, err := fmt.Sscan(*which, &n); err != nil || n < 1 || n > len(prs) {
			fmt.Printf("沒有這個 PR：%q（請輸入 1～%d 或 all）\n", *which, len(prs))
			os.Exit(2)
		}
		runOne(n - 1)
	}
}

func runOne(i int) {
	p := prs[i]
	fmt.Printf("\n=== PR #%d：%s ===\n", i+1, p.title)
	p.run()
}

// ==========================================================================
// PR #1：applyEvent 同時改狀態又記錄事件（tutorials/33-cqrs）
// ==========================================================================

type esEvent struct {
	Type    string
	Version int
}

type esArticle struct {
	Status  string
	Version int
	pending []esEvent
	buggy   bool
}

func (a *esArticle) applyEvent(e esEvent) {
	switch e.Type {
	case "created":
		a.Status = "draft"
	case "published":
		a.Status = "published"
	}
	a.Version = e.Version
	if a.buggy {
		a.pending = append(a.pending, e) // ❌ 重播歷史事件時也會走到這裡
	}
}

// raise ✅ 只有「新」事件才進待儲存清單；重播只呼叫 applyEvent
// TS: @nestjs/cqrs 的 AggregateRoot 也是同一個設計：apply(event, isFromHistory) 在重播（loadFromHistory）時
//
//	傳 true，事件就不會進 uncommitted 清單。Go 沒有基底類別，要自己拆成 applyEvent / raise。
func (a *esArticle) raise(e esEvent) {
	a.applyEvent(e)
	if !a.buggy {
		a.pending = append(a.pending, e)
	}
}

type esStore struct{ events []esEvent }

func (s *esStore) Append(events []esEvent, expectedVersion int) error {
	current := 0
	if len(s.events) > 0 {
		current = s.events[len(s.events)-1].Version
	}
	if current != expectedVersion {
		return fmt.Errorf("版本衝突：預期 %d，實際 %d", expectedVersion, current)
	}
	s.events = append(s.events, events...)
	return nil
}

// cqrsScenario 建立文章 → 從事件重建後發布 → 回傳 EventStore 裡的事件版本號
func cqrsScenario(buggy bool) ([]int, error) {
	store := &esStore{}

	a := &esArticle{buggy: buggy}
	a.raise(esEvent{"created", 1})
	if err := store.Append(a.pending, 0); err != nil {
		return nil, err
	}

	// PublishArticle：從事件重建聚合根，再產生新事件
	rebuilt := &esArticle{buggy: buggy}
	for _, e := range store.events {
		rebuilt.applyEvent(e)
	}
	rebuilt.raise(esEvent{"published", rebuilt.Version + 1})
	if err := store.Append(rebuilt.pending, store.events[len(store.events)-1].Version); err != nil {
		return nil, err
	}

	var versions []int
	for _, e := range store.events {
		versions = append(versions, e.Version)
	}
	return versions, nil
}

func runPR1() {
	for _, buggy := range []bool{true, false} {
		v, err := cqrsScenario(buggy)
		fmt.Printf("  %s 建立 → 發布後，EventStore 裡的事件版本：%v（err=%v）\n", label(buggy), v, err)
	}
	fmt.Println("  → 錯誤版把重播的 v1 又寫回去一次，而且樂觀鎖（expectedVersion）完全沒擋到：")
	fmt.Println("    版本檢查只看「store 目前最後一筆」，不檢查「你要寫的這批事件版本是否接得上」。")
}

// ==========================================================================
// PR #2：OTel Resource 的 Schema URL 衝突（tutorials/37-opentelemetry）
// ==========================================================================

// 為了不 import OTel，這裡照抄 go.opentelemetry.io/otel/sdk/resource.Merge 的規則做最小重現：
// 兩邊 schema URL 都不是空的、又不一樣 → 回傳 "conflicting Schema URL" 錯誤
const (
	sdkSchemaURL = "https://opentelemetry.io/schemas/1.40.0" // SDK v1.43.0 的 resource.Default() 用 semconv v1.40.0
	appSchemaURL = "https://opentelemetry.io/schemas/1.26.0" // 第 37 課 import 的是 semconv/v1.26.0
)

var errSchemaURLConflict = errors.New("conflicting Schema URL")

type otelResource struct {
	schemaURL string
	attrs     map[string]string
}

func mergeResource(a, b otelResource) (otelResource, error) {
	attrs := map[string]string{}
	for k, v := range a.attrs {
		attrs[k] = v
	}
	for k, v := range b.attrs {
		attrs[k] = v
	}
	switch {
	case a.schemaURL == "":
		return otelResource{b.schemaURL, attrs}, nil
	case b.schemaURL == "", a.schemaURL == b.schemaURL:
		return otelResource{a.schemaURL, attrs}, nil
	}
	return otelResource{"", attrs}, fmt.Errorf("%w: %s and %s", errSchemaURLConflict, a.schemaURL, b.schemaURL)
}

func defaultResource() otelResource {
	return otelResource{sdkSchemaURL, map[string]string{"telemetry.sdk.language": "go"}}
}

func initResource(buggy bool) (otelResource, error) {
	app := otelResource{"", map[string]string{"service.name": "tutorial-37-otel"}} // ✅ NewSchemaless
	if buggy {
		app.schemaURL = appSchemaURL // ❌ NewWithAttributes(semconv.SchemaURL, ...)
	}
	return mergeResource(defaultResource(), app)
}

func runPR2() {
	for _, buggy := range []bool{true, false} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					fmt.Printf("  %s panic: %v\n", label(buggy), r)
				}
			}()
			res, err := initResource(buggy)
			if err != nil {
				panic(err) // 第 37 課的 main 就是 if err != nil { panic(err) }
			}
			fmt.Printf("  %s schema=%s attrs=%v\n", label(buggy), res.schemaURL, res.attrs)
		}()
	}
	fmt.Println("  → 本機 go.mod 的 SDK 版本一升級，resource.Default() 的 schema 版本就跟著變，")
	fmt.Println("    所以「在作者電腦上能跑」不代表在 CI 上能跑。")
}

// ==========================================================================
// PR #3：重啟重算庫存（ticket-system/cmd/server/main.go 的 seedEvents）
// ==========================================================================

type crOrder struct {
	ID       uint `gorm:"primaryKey"`
	EventID  uint
	UserID   string
	Quantity int
	Status   string
}

func openTempDB() (*gorm.DB, func(), error) {
	dir, err := os.MkdirTemp("", "ch52-*")
	if err != nil {
		return nil, nil, err
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "review.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup := func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
		os.RemoveAll(dir)
	}
	if err := db.AutoMigrate(&crOrder{}); err != nil {
		cleanup()
		return nil, nil, err
	}
	return db, cleanup, nil
}

func seedOrders(db *gorm.DB) error {
	return db.Create([]crOrder{
		{EventID: 1, UserID: "alice", Quantity: 4, Status: "paid"},
		{EventID: 1, UserID: "bob", Quantity: 2, Status: "pending"},
		{EventID: 1, UserID: "carol", Quantity: 3, Status: "failed"},   // 付款失敗，票已歸還
		{EventID: 1, UserID: "dave", Quantity: 1, Status: "cancelled"}, // 崩潰恢復時取消，票已歸還
	}).Error
}

// remainingAfterRestart 重啟時重算剩餘票數
// TS: Prisma 也一樣容易寫錯：prisma.order.count({ where }) 算的是「筆數」，
//
//	要張數得用 prisma.order.aggregate({ _sum: { quantity: true }, where })。
func remainingAfterRestart(db *gorm.DB, total int, buggy bool) (int, error) {
	var sold int64
	var err error
	if buggy {
		err = db.Model(&crOrder{}).Where("event_id = ? AND status != ?", 1, "cancelled").Count(&sold).Error
	} else {
		err = db.Model(&crOrder{}).
			Where("event_id = ? AND status IN ?", 1, []string{"pending", "paid"}).
			Select("COALESCE(SUM(quantity), 0)").Scan(&sold).Error
	}
	return total - int(sold), err
}

func runPR3() {
	db, cleanup, err := openTempDB()
	if err != nil {
		fmt.Println("  開 DB 失敗：", err)
		return
	}
	defer cleanup()
	if err := seedOrders(db); err != nil {
		fmt.Println("  建立測試資料失敗：", err)
		return
	}
	fmt.Println("  活動總共 10 張票；訂單：alice 4 張 paid、bob 2 張 pending、carol 3 張 failed、dave 1 張 cancelled")
	fmt.Println("  真正賣出 = 4 + 2 = 6 張 → 應剩 4 張")
	for _, buggy := range []bool{true, false} {
		r, err := remainingAfterRestart(db, 10, buggy)
		fmt.Printf("  %s 重啟後剩餘：%d 張（err=%v）\n", label(buggy), r, err)
	}
	fmt.Println("  → 錯誤版算「筆數」又把 failed 當賣出：這組資料剛好讓它多算出 3 張 → 超賣 3 張。")
	fmt.Println("    換一組資料（例如全部 1 張、沒有 failed）兩個版本會一樣——所以要用「刻意挑的」資料寫測試。")
}

// ==========================================================================
// PR #4：冪等的 check-then-act 競態（ticket-system/internal/idempotency）
// ==========================================================================

type idemStore struct{ m sync.Map }

func (s *idemStore) Check(key string) bool { _, ok := s.m.Load(key); return ok }
func (s *idemStore) Mark(key string)       { s.m.Store(key, true) }

// TryMark ✅ 原子的「檢查 + 標記」：只有第一個人拿到 true
func (s *idemStore) TryMark(key string) bool {
	_, loaded := s.m.LoadOrStore(key, true)
	return !loaded
}

// chargeDuplicates 同一筆訂單的訊息被 MQ 投遞了 n 次，n 個 worker 同時處理，回傳實際扣款次數
// TS: 單執行緒的 Node 也會中招，只要檢查和標記中間隔了一個 await：
//
//	if (await redis.get(key)) return; await charge(); await redis.set(key, 1)
//	兩個請求都在 await charge() 時讓出 event loop，都通過了檢查。修法一樣是原子操作：SET key 1 NX。
func chargeDuplicates(n int, buggy bool) int {
	store := &idemStore{}
	var charged atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			<-start
			key := "payment:order:42"
			if buggy {
				if store.Check(key) {
					return
				}
				time.Sleep(time.Millisecond) // 呼叫付款閘道（檢查和標記之間的空窗）
				charged.Add(1)
				store.Mark(key)
				return
			}
			if !store.TryMark(key) {
				return
			}
			time.Sleep(time.Millisecond)
			charged.Add(1)
		})
	}
	close(start) // 讓 n 個 goroutine 同時起跑
	wg.Wait()
	return int(charged.Load())
}

func runPR4() {
	fmt.Println("  同一筆訂單的付款訊息被投遞 5 次、5 個 worker 同時處理：")
	for _, buggy := range []bool{true, false} {
		fmt.Printf("  %s 實際扣款 %d 次\n", label(buggy), chargeDuplicates(5, buggy))
	}
	fmt.Println("  → 單元測試一次只送一個訊息永遠是綠燈；要「同時起跑」（close(start)）才測得出來，")
	fmt.Println("    再加上 go test -race（這個例子 sync.Map 本身沒有 data race，-race 不會報——邏輯競態要靠情境測試）。")
}

// ==========================================================================
// PR #5：GORM 重複使用同一個 struct 查第二筆（ticket-system/internal/usecase 的測試）
// ==========================================================================

// findTwoOrders 依序查兩筆訂單的狀態
// TS: Prisma / TypeORM 的 findUnique、findOneBy 每次回傳「新物件」，不會有這個坑；
//
//	GORM 是「把結果填進你傳進來的 struct」，而且會把 struct 上已經有值的主鍵當成 WHERE 條件。
func findTwoOrders(db *gorm.DB, id1, id2 uint, buggy bool) (string, string, error) {
	if buggy {
		var o crOrder
		if err := db.First(&o, id1).Error; err != nil {
			return "", "", err
		}
		first := o.Status
		if err := db.First(&o, id2).Error; err != nil { // ❌ o.ID 還是 id1 → WHERE id = id2 AND id = id1
			return first, "", err
		}
		return first, o.Status, nil
	}
	var a, b crOrder
	if err := db.First(&a, id1).Error; err != nil {
		return "", "", err
	}
	if err := db.First(&b, id2).Error; err != nil {
		return a.Status, "", err
	}
	return a.Status, b.Status, nil
}

func runPR5() {
	db, cleanup, err := openTempDB()
	if err != nil {
		fmt.Println("  開 DB 失敗：", err)
		return
	}
	defer cleanup()
	if err := seedOrders(db); err != nil {
		fmt.Println("  建立測試資料失敗：", err)
		return
	}
	for _, buggy := range []bool{true, false} {
		s1, s2, err := findTwoOrders(db, 1, 2, buggy)
		fmt.Printf("  %s 訂單 1=%q、訂單 2=%q，err=%v\n", label(buggy), s1, s2, err)
	}
	// DryRun 只產生 SQL 不執行：把「struct 裡已經有 ID=1」再查 ID=2 的 SQL 印出來當證據
	stmt := db.Session(&gorm.Session{DryRun: true}).First(&crOrder{ID: 1}, 2).Statement
	fmt.Printf("  → GORM 實際產生的 SQL：%s（參數 %v）\n", stmt.SQL.String(), stmt.Vars)
}

// ==========================================================================
// PR #6：付款失敗沒歸還庫存、同一人連點兩次（ticket-system/internal/usecase）
// ==========================================================================

type miniTicket struct {
	mu     sync.Mutex
	stock  int
	orders map[int]*miniOrder
	active map[string]bool // 每人每場只能有一筆進行中的訂單
	nextID int
	buggy  bool
}

type miniOrder struct {
	user   string
	qty    int
	status string
}

func newMiniTicket(stock int, buggy bool) *miniTicket {
	return &miniTicket{stock: stock, orders: map[int]*miniOrder{}, active: map[string]bool{}, buggy: buggy}
}

var (
	errSoldOut  = errors.New("已售罄")
	errConflict = errors.New("每人每場限搶一筆")
)

func (t *miniTicket) Grab(user string, qty int) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.buggy {
		if t.active[user] {
			return 0, errConflict
		}
	}
	if t.stock < qty {
		return 0, errSoldOut
	}
	t.stock -= qty
	t.nextID++
	t.orders[t.nextID] = &miniOrder{user: user, qty: qty, status: "pending"}
	t.active[user] = true
	return t.nextID, nil
}

func (t *miniTicket) CompletePayment(id int, paid bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := t.orders[id]
	if paid {
		o.status = "paid"
		return
	}
	o.status = "failed"
	if !t.buggy {
		t.stock += o.qty         // ✅ 票還回去
		delete(t.active, o.user) // ✅ 讓他可以重搶
	}
}

type ticketOutcome struct {
	ordersByAlice int
	stockAfter    int
	regrabErr     error
}

func ticketScenario(buggy bool) ticketOutcome {
	t := newMiniTicket(10, buggy)
	var ids []int
	for range 2 { // alice 網路慢，連點兩下「搶票」
		if id, err := t.Grab("alice", 2); err == nil {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		t.CompletePayment(id, false) // 信用卡被拒
	}
	var out ticketOutcome
	out.ordersByAlice = len(ids)
	t.mu.Lock()
	out.stockAfter = t.stock
	t.mu.Unlock()
	_, out.regrabErr = t.Grab("alice", 2) // 換一張卡再搶一次
	return out
}

func runPR6() {
	fmt.Println("  10 張票；alice 連點兩下搶 2 張，接著兩筆付款都失敗，然後她換卡重搶：")
	for _, buggy := range []bool{true, false} {
		o := ticketScenario(buggy)
		fmt.Printf("  %s alice 的訂單 %d 筆；付款失敗後庫存 %d 張；重搶 err=%v\n", label(buggy), o.ordersByAlice, o.stockAfter, o.regrabErr)
	}
	fmt.Println("  → 錯誤版：4 張票憑空消失（賣不出去也沒人付錢）；同一人可以無限下單佔票。")
}

// ==========================================================================
// PR #7：go vet 擋下的 Println（tutorials/16、20、21、24、28）
// ==========================================================================

const vetDemo = `package main

import "fmt"

func main() {
	fmt.Println("=== 1. fmt.Errorf %w 基本包裝 ===\n")
	fmt.Println(` + "`" + `  1. 用 %v 不用 %w（無法用 errors.Is 判斷）：` + "`" + `)
}
`

func runPR7() {
	title := "=== 標題 ===\n" // 放進變數，vet 就不檢查了（它只看字串常值）——這也說明 vet 是「盡力而為」
	same := fmt.Sprintln(title) == fmt.Sprint(title+"\n")
	fmt.Printf("  執行結果：Println(\"...\\n\") 和 Print(\"...\\n\\n\") 印出來的位元組一樣嗎？%v\n", same)
	fmt.Println("  → 程式行為沒有錯，但 go vet（CI 的 lint 步驟）會擋下來。實際跑一次 go vet：")

	goBin, err := exec.LookPath("go")
	if err != nil {
		fmt.Println("  （找不到 go 指令，略過；請自己對 prs/07 的 diff 跑 go vet）")
		return
	}
	dir, err := os.MkdirTemp("", "ch52-vet-*")
	if err != nil {
		fmt.Println("  建立暫存目錄失敗：", err)
		return
	}
	defer os.RemoveAll(dir)
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module vetdemo\n\ngo 1.26\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte(vetDemo), 0o644)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, goBin, "vet", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fmt.Println("    " + line)
	}
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	fmt.Printf("  go vet exit code = %d → CI 紅燈\n", code)
	fmt.Printf("  修正版：fmt.Print(\"=== 標題 ===\\n\\n\")、fmt.Printf(\"%%s\\n\", `...%%v...`) → go vet 通過\n")
}

// ==========================================================================
// PR #8：Dockerfile 的 CGO（根目錄 Dockerfile）
// ==========================================================================

func runPR8() {
	fmt.Println("  這個 PR 沒有「錯誤的執行結果」可以重現——程式在兩種設定下都能跑。它的問題是成本：")
	fmt.Println("    • 專案用 github.com/glebarez/sqlite（底層 modernc.org/sqlite），是純 Go，不需要 CGO")
	fmt.Println("    • CGO_ENABLED=1 → builder 要裝 gcc、musl-dev，runtime 要裝 sqlite-libs：映像變大、建置變慢")
	fmt.Println("    • 動態連結 musl：換 base image（例如 distroless / scratch）就跑不起來")
	fmt.Println("  自己驗證（在 repo 根目錄）：")
	fmt.Println("    CGO_ENABLED=0 go build -o /dev/null ./cmd/server   # 能編譯成功 → 不需要 CGO")
	fmt.Println("    go list -deps ./cmd/server | grep -i sqlite         # 看看實際用到的 SQLite 套件")
	fmt.Println("  → 這種是 non-blocking：留 comment 說明成本、附驗證指令，讓作者決定這個 PR 要不要一起改。")
}

// ==========================================================================
// PR #9：關機時把付款當成失敗（ticket-system/internal/worker/payment_worker.go）
// ==========================================================================

// processPaymentOnShutdown 付款進行到一半收到關機訊號（ctx 被取消），回傳訂單最後的狀態
// TS: Node 的 graceful shutdown 通常是 process.on("SIGTERM", () => controller.abort())；
//
//	fetch 被中止時丟的是 name === "AbortError" 的錯誤，要先判斷 signal.aborted 再決定是不是「付款失敗」，邏輯完全一樣。
func processPaymentOnShutdown(buggy bool, shutdownAfter time.Duration) string {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(shutdownAfter, cancel) // 收到 SIGTERM

	pay := func(ctx context.Context) error { // 付款閘道要 50ms
		select {
		case <-time.After(50 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err() // 我們不等了——但閘道那邊可能已經扣款成功
		}
	}
	err := pay(ctx)

	if !buggy && ctx.Err() != nil {
		return "pending（不知道付成功沒，交給下次啟動的 WAL 恢復處理）"
	}
	if err != nil {
		return "failed（還把票加回庫存、讓使用者重搶）"
	}
	return "paid"
}

func runPR9() {
	fmt.Println("  付款閘道要 50ms，第 10ms 時收到 SIGTERM：")
	for _, buggy := range []bool{true, false} {
		fmt.Printf("  %s 訂單狀態 → %s\n", label(buggy), processPaymentOnShutdown(buggy, 10*time.Millisecond))
	}
	fmt.Println("  → 「我們放棄等待」不等於「付款失敗」。錯誤版會把可能已扣款的訂單標成 failed、把票再賣給別人。")
}

func label(buggy bool) string {
	if buggy {
		return "❌ 錯誤版："
	}
	return "✅ 修正版："
}
