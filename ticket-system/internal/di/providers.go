// Package di 提供 Wire 依賴注入的 Provider 函式（第 31 課）
package di

import (
	"context"
	"log/slog"
	"net"
	"time"

	"ticket-system/internal/domain"
	"ticket-system/internal/grpc/payment"
	"ticket-system/internal/handler"
	"ticket-system/internal/idempotency"
	"ticket-system/internal/mq"
	"ticket-system/internal/repository"
	"ticket-system/internal/usecase"
	"ticket-system/internal/wal"
	"ticket-system/internal/worker"
	"ticket-system/internal/ws"
	"ticket-system/pkg/circuitbreaker"
	"ticket-system/pkg/config"
	"ticket-system/pkg/stockstore"

	"github.com/glebarez/sqlite"
	"github.com/redis/go-redis/v9"
	"github.com/sony/gobreaker/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"

	"go.opentelemetry.io/otel/trace"
)

// ProvideDB 建立資料庫連線
func ProvideDB(cfg *config.Config) (*gorm.DB, error) {
	db, err := gorm.Open(sqlite.Open(cfg.Database.DSN), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	// 連線池上限（第 48 課）：database/sql 預設不限制開啟的連線數
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(cfg.Database.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.Database.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.Database.ConnMaxLifetime)

	if err := db.AutoMigrate(&domain.Event{}, &domain.Order{}); err != nil {
		return nil, err
	}
	slog.Info("資料庫就緒", "dsn", cfg.Database.DSN, "max_open_conns", cfg.Database.MaxOpenConns)
	return db, nil
}

// ProvideStockStore 建立庫存儲存（嘗試 Redis，失敗用 Memory）
func ProvideStockStore(cfg *config.Config) domain.StockStore {
	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr,
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("Redis 連線失敗，使用 in-memory 模式", "error", err)
		slog.Info("提示：啟動 Redis 可獲得更好的併發效能：docker run -p 6379:6379 redis:7-alpine")
		return stockstore.NewMemoryStore()
	}

	slog.Info("Redis 連線成功，使用 Redis 庫存儲存")
	return stockstore.NewRedisStore(rdb)
}

// ProvideBroker 建立 Message Queue Broker
func ProvideWAL(cfg *config.Config) (*wal.WAL, func(), error) {
	w, err := wal.Open(cfg.WAL.Path)
	if err != nil {
		return nil, nil, err
	}
	return w, func() { w.Close() }, nil
}

// ProvideIdempotencyStore 冪等性儲存：「每人每場限一筆」的佔位與付款 Worker 的重複訊息檢查都用它
func ProvideIdempotencyStore() (*idempotency.Store, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	return idempotency.NewStore(ctx, time.Minute), cancel
}

func ProvideBroker() *mq.Broker {
	return mq.NewBroker(1000)
}

// ProvideHub 建立 WebSocket Hub
func ProvideHub() *ws.Hub {
	return ws.NewHub()
}

// GRPCComponents gRPC 相關元件
type GRPCComponents struct {
	Client  payment.PaymentServiceClient
	Server  *grpc.Server
	Cleanup func()
}

// ProvideGRPC 建立 gRPC 支付服務（in-memory bufconn）
func ProvideGRPC() (*GRPCComponents, error) {
	const bufSize = 1024 * 1024
	bufLis := bufconn.Listen(bufSize)

	svc := payment.NewServer(0.2, 100*time.Millisecond)
	grpcServer := payment.StartGRPCServer(bufLis, svc)

	client, cleanupClient, err := payment.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return bufLis.DialContext(ctx)
		}),
	)
	if err != nil {
		grpcServer.GracefulStop()
		return nil, err
	}

	cleanup := func() {
		cleanupClient()
		grpcServer.GracefulStop()
	}

	slog.Info("gRPC 支付服務就緒（in-memory bufconn）")
	return &GRPCComponents{Client: client, Server: grpcServer, Cleanup: cleanup}, nil
}

// ProvideBreaker 建立 Circuit Breaker
func ProvideBreaker() *gobreaker.CircuitBreaker[*payment.PaymentResponse] {
	return circuitbreaker.NewBreaker[*payment.PaymentResponse]("payment-service", 5, 10*time.Second)
}

// ProvideEventRepo 建立活動 Repository
func ProvideEventRepo(db *gorm.DB) domain.EventRepository {
	return repository.NewEventRepository(db)
}

// ProvideOrderWriteRepo 建立訂單寫入 Repository
func ProvideOrderWriteRepo(db *gorm.DB) domain.OrderWriteRepository {
	return repository.NewOrderWriteRepository(db)
}

// ProvideOrderReadRepo 建立訂單讀取 Repository
func ProvideOrderReadRepo(db *gorm.DB) domain.OrderReadRepository {
	return repository.NewOrderReadRepository(db)
}

// ProvideTicketUsecase 建立搶票 Usecase
func ProvideTicketUsecase(
	stock domain.StockStore,
	eventRepo domain.EventRepository,
	orderWrite domain.OrderWriteRepository,
	orderRead domain.OrderReadRepository,
	broker *mq.Broker,
	walLog *wal.WAL,
	idem *idempotency.Store,
	tracer trace.Tracer,
) *usecase.TicketUsecase {
	return usecase.NewTicketUsecase(stock, eventRepo, orderWrite, orderRead, broker, walLog, idem, tracer)
}

// ProvideTicketHandler 建立 HTTP Handler
func ProvideTicketHandler(uc *usecase.TicketUsecase) *handler.TicketHandler {
	return handler.NewTicketHandler(uc)
}

// ProvideWSHandler 建立 WebSocket Handler
func ProvideWSHandler(hub *ws.Hub, cfg *config.Config) *handler.WSHandler {
	return handler.NewWSHandler(hub, cfg.Server.AllowedOrigins)
}

// ProvidePaymentWorker 建立支付 Worker
func ProvidePaymentWorker(
	broker *mq.Broker,
	ticketUsecase *usecase.TicketUsecase,
	idem *idempotency.Store,
	grpcComps *GRPCComponents,
	breaker *gobreaker.CircuitBreaker[*payment.PaymentResponse],
	hub *ws.Hub,
	tracer trace.Tracer,
) *worker.PaymentWorker {
	return worker.NewPaymentWorker(broker, ticketUsecase, idem, grpcComps.Client, breaker, hub, tracer, 3)
}

// ProvideStockBroadcaster 建立庫存廣播器
func ProvideStockBroadcaster(broker *mq.Broker, hub *ws.Hub) *worker.StockBroadcaster {
	return worker.NewStockBroadcaster(broker, hub)
}
