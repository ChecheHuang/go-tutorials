// 搶票系統 — 高併發教學專案
//
// 展示技術：Goroutine、WebSocket、gRPC、Wire DI、Generics、
//
//	Message Queue、Circuit Breaker、OpenTelemetry、CQRS
//
// === 第 40 課的可靠性模式 ===
//
//  1. WAL (Write-Ahead Log) — internal/wal/
//     搶票時先寫一筆 pending 記錄到 ticket.wal，付款處理完才 Commit / Fail。
//     程式崩潰重啟時，RecoverFromWAL() 會把卡在半路的訂單取消，票回到庫存。
//     整合位置：TicketUsecase.GrabTicket()、TicketUsecase.CompletePayment()、本檔 main()
//
//  2. Saga 補償模式 — internal/saga/
//     搶票流程拆為「扣庫存 → 建訂單 → 送付款佇列」，
//     任何一步失敗都會自動反向補償已完成的步驟。
//     整合位置：TicketUsecase.GrabTicket()
//
//  3. Idempotency 冪等性 — internal/idempotency/
//     (a) 每人每場限一筆：同一人連點兩下，第二下回 409
//     (b) 付款 Worker 收到重複的 MQ 訊息時跳過，不會扣兩次款
//     整合位置：TicketUsecase.GrabTicket()、PaymentWorker.processOrder()
//
// 付款失敗時，CompletePayment() 會把票加回庫存，並讓使用者可以重搶。
//
// 啟動方式：
//  1. 先啟動 Redis：docker run -p 6379:6379 redis:7-alpine
//  2. cd ticket-system && go run ./cmd/server/
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ticket-system/internal/di"
	"ticket-system/internal/domain"
	"ticket-system/internal/usecase"
	"ticket-system/pkg/config"
	"ticket-system/pkg/logger"
	"ticket-system/pkg/telemetry"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func main() {
	// === 1. 設定 ===
	cfg := config.Load()
	logger.Init(cfg.Log.Level, cfg.Log.Format)
	slog.Info("搶票系統啟動中", "port", cfg.Server.Port)

	// === 2. OpenTelemetry 追蹤（第 37 課）===
	// TS: const sdk = new NodeSDK({ ... }); sdk.start(); process.on("SIGTERM", () => sdk.shutdown())。差別：Go 用 defer 保證 main 結束前一定呼叫 shutdown，不用另外掛事件。
	tracer, tracerShutdown := telemetry.InitTracer("ticket-system")
	defer tracerShutdown()

	// === 3. Wire DI：一行建立所有依賴（第 31 課）===
	// TS: const app = await NestFactory.create(AppModule)（或 InversifyJS / tsyringe 容器）。差別：Wire 在「編譯前」產生 wire_gen.go，就是一串普通的 New 呼叫，執行期沒有反射容器；cleanup 對應 onModuleDestroy。
	app, cleanup, err := di.InitializeApp(cfg, tracer)
	if err != nil {
		slog.Error("應用程式初始化失敗", "error", err)
		os.Exit(1)
	}
	defer cleanup()

	// === 4. 啟動背景 Worker（第 25 課 Goroutine）===
	// TS: const ac = new AbortController()；把 ac.signal 傳給背景工作。差別：ctx 是 Go 慣例的第一個參數，cancel() 一呼叫，所有拿到這個 ctx 的 goroutine 都會從 <-ctx.Done() 收到通知。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// TS: new Worker("order.created", processor, { concurrency: 3 })（BullMQ）。差別：這裡的 worker 是同一個 process 裡的 goroutine，不是另一個 Node process 或 Redis 上的佇列。
	app.PaymentWorker.Start(ctx)
	app.StockBroadcaster.Start(ctx)

	// === 5. WAL 恢復（第 40 課）===
	// 上次如果在搶票途中崩潰，把那些做到一半的訂單取消。
	// 必須在 seedEvents 之前：seedEvents 會依 DB 重算庫存，被取消的票自然回到庫存。
	if err := app.TicketUsecase.RecoverFromWAL(ctx); err != nil {
		slog.Error("WAL 恢復失敗", "error", err)
		os.Exit(1)
	}

	// === 6. 填入示範活動 ===
	seedEvents(ctx, app.DB, app.TicketUsecase)

	// === 7. 路由 ===
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	r.GET("/ws", app.WSHandler.HandleWebSocket)
	r.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })

	v1 := r.Group("/api/v1")
	{
		v1.GET("/events", app.TicketHandler.GetEvents)
		v1.GET("/events/:id/stock", app.TicketHandler.GetStock)
		v1.POST("/tickets/grab", app.TicketHandler.GrabTicket)
		v1.GET("/orders/:id", app.TicketHandler.GetOrder)
		v1.GET("/users/:user_id/orders", app.TicketHandler.GetUserOrders)
	}

	// === 8. 啟動伺服器 + Graceful Shutdown ===
	printBanner(cfg.Server.Port)

	// 逾時（第 51 課）：沒有這些設定，慢速或惡意的客戶端可以把連線一直佔著。
	// WebSocket 不受影響：gorilla/websocket 升級連線時會清掉這些期限，改由 ws_handler 的心跳管理。
	srv := &http.Server{
		Addr:              ":" + cfg.Server.Port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("伺服器啟動失敗", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("正在優雅關閉...")

	// Graceful shutdown 順序很重要：
	// 1. 先停止接收新 HTTP 請求
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	srv.Shutdown(shutdownCtx)

	// 2. 取消 context，通知 worker 停止消費
	cancel()

	// 3. 等待 worker 處理完當前正在處理的訂單
	// TS: await worker.close()（BullMQ 會等進行中的 job 跑完）。差別：Go 用 sync.WaitGroup 自己數「還有幾個 goroutine 沒結束」，Wait() 會阻塞到歸零。
	app.PaymentWorker.Wait()

	// 4. 最後關閉 broker（此時所有 worker 都已停止，不會 send on closed channel）
	app.Broker.Close()

	slog.Info("搶票系統已關閉")
}

// seedEvents 填入示範活動並初始化 Redis 庫存
func seedEvents(ctx context.Context, db *gorm.DB, uc *usecase.TicketUsecase) {
	db = db.WithContext(ctx)
	var count int64
	db.Model(&domain.Event{}).Count(&count)
	if count > 0 {
		var events []domain.Event
		db.Find(&events)
		for _, e := range events {
			// 已售出 = pending + paid 訂單的「張數」總和（cancelled、failed 的票已歸還）
			var sold int64
			db.Model(&domain.Order{}).
				Where("event_id = ? AND status IN ?", e.ID, []domain.OrderStatus{domain.OrderPending, domain.OrderPaid}).
				Select("COALESCE(SUM(quantity), 0)").Scan(&sold)
			remaining := e.TotalTickets - int(sold)
			uc.InitStock(ctx, e.ID, remaining)
		}
		return
	}

	events := []domain.Event{
		{Name: "五月天 2026 巡迴演唱會", Venue: "台北小巨蛋", TotalTickets: 100, Price: 2800, StartTime: time.Now().Add(30 * 24 * time.Hour)},
		{Name: "NBA 季後賽 Game 7", Venue: "Crypto.com Arena", TotalTickets: 50, Price: 5000, StartTime: time.Now().Add(60 * 24 * time.Hour)},
		{Name: "程式設計大會 GopherCon 2026", Venue: "台北國際會議中心", TotalTickets: 200, Price: 1500, StartTime: time.Now().Add(90 * 24 * time.Hour)},
	}

	for i := range events {
		db.Create(&events[i])
		uc.InitStock(ctx, events[i].ID, events[i].TotalTickets)
	}
	slog.Info("示範活動已建立", "count", len(events))
}

func printBanner(port string) {
	fmt.Println()
	fmt.Println("╔══════════════════════════════════════════════════════════╗")
	fmt.Println("║              🎫 搶票系統 Ticket System                  ║")
	fmt.Println("╚══════════════════════════════════════════════════════════╝")
	fmt.Println()
	fmt.Printf("  API:       http://localhost:%s/api/v1\n", port)
	fmt.Printf("  WebSocket: ws://localhost:%s/ws\n", port)
	fmt.Printf("  Health:    http://localhost:%s/healthz\n", port)
	fmt.Println()
	fmt.Println("  路由表：")
	fmt.Println("    GET  /api/v1/events            活動列表")
	fmt.Println("    GET  /api/v1/events/:id/stock   即時庫存")
	fmt.Println("    POST /api/v1/tickets/grab       搶票")
	fmt.Println("    GET  /api/v1/orders/:id         查詢訂單")
	fmt.Println("    GET  /api/v1/users/:id/orders   使用者訂單")
	fmt.Println("    GET  /ws                        WebSocket 即時推送")
	fmt.Println()
}
