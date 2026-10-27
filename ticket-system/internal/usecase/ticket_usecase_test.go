package usecase

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ticket-system/internal/domain"
	"ticket-system/internal/idempotency"
	"ticket-system/internal/mq"
	"ticket-system/internal/repository"
	"ticket-system/internal/wal"
	"ticket-system/pkg/apperror"
	"ticket-system/pkg/stockstore"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type testEnv struct {
	uc      *TicketUsecase
	broker  *mq.Broker
	queue   <-chan mq.Message // order.created 的佇列（測試裡沒有 worker 消費）
	db      *gorm.DB
	stock   domain.StockStore
	walPath string
	event   domain.Event
}

func newTestEnv(t *testing.T, totalTickets int) *testEnv {
	t.Helper()
	dir := t.TempDir()

	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&domain.Event{}, &domain.Order{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })

	event := domain.Event{Name: "測試演唱會", TotalTickets: totalTickets, Price: 1000, StartTime: time.Now()}
	require.NoError(t, db.Create(&event).Error)

	walPath := filepath.Join(dir, "test.wal")
	env := &testEnv{db: db, stock: stockstore.NewMemoryStore(), walPath: walPath, event: event}
	env.uc = env.newUsecase(t)
	require.NoError(t, env.uc.InitStock(context.Background(), event.ID, totalTickets))
	return env
}

// newUsecase 用同一份 DB / 庫存 / WAL 檔建立 usecase（呼叫第二次 = 模擬重啟）
func (e *testEnv) newUsecase(t *testing.T) *TicketUsecase {
	t.Helper()
	w, err := wal.Open(e.walPath)
	require.NoError(t, err)
	t.Cleanup(func() { w.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	broker := mq.NewBroker(e.bufferSize())
	e.queue = broker.Subscribe("order.created")
	t.Cleanup(broker.Close)
	e.broker = broker

	return NewTicketUsecase(
		e.stock,
		repository.NewEventRepository(e.db),
		repository.NewOrderWriteRepository(e.db),
		repository.NewOrderReadRepository(e.db),
		broker,
		w,
		idempotency.NewStore(ctx, time.Minute),
		noop.NewTracerProvider().Tracer("test"),
	)
}

// queueSize 為 0 時用預設 1000；測試「佇列已滿」時設成很小的值
var queueSize = 0

func (e *testEnv) bufferSize() int {
	if queueSize > 0 {
		return queueSize
	}
	return 1000
}

func (e *testEnv) remaining(t *testing.T) int {
	t.Helper()
	n, err := e.stock.Get(context.Background(), stockKey(e.event.ID))
	require.NoError(t, err)
	return n
}

func (e *testEnv) grab(user string, qty int) (*domain.Order, error) {
	return e.uc.GrabTicket(context.Background(), domain.OrderCommand{
		EventID: e.event.ID, UserID: user, Quantity: qty,
	})
}

func TestGrabTicket_SameUserTwice_SecondIsConflict(t *testing.T) {
	env := newTestEnv(t, 10)

	_, err := env.grab("alice", 2)
	require.NoError(t, err)

	_, err = env.grab("alice", 2)
	assert.ErrorIs(t, err, apperror.ErrConflict)
	assert.Equal(t, 8, env.remaining(t), "第二次不應再扣庫存")
}

func TestGrabTicket_ConcurrentDoubleClick_OnlyOneOrder(t *testing.T) {
	env := newTestEnv(t, 10)

	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := env.grab("bob", 1); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()

	assert.Equal(t, int32(1), ok.Load(), "同一人同時送 20 次只能成功 1 次")
	assert.Equal(t, 9, env.remaining(t))
}

func TestGrabTicket_NoOversell(t *testing.T) {
	env := newTestEnv(t, 5)

	var wg sync.WaitGroup
	var ok, soldOut atomic.Int32
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := env.grab(fmt.Sprintf("user-%d", n), 1)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, apperror.ErrSoldOut):
				soldOut.Add(1)
			}
		}(i)
	}
	wg.Wait()

	assert.Equal(t, int32(5), ok.Load())
	assert.Equal(t, int32(25), soldOut.Load())
	assert.Equal(t, 0, env.remaining(t))
}

func TestCompletePayment_Failed_ReturnsTicketsAndAllowsRetry(t *testing.T) {
	env := newTestEnv(t, 10)
	ctx := context.Background()

	order, err := env.grab("carol", 3)
	require.NoError(t, err)
	assert.Equal(t, 7, env.remaining(t))

	require.NoError(t, env.uc.CompletePayment(ctx, order, false))
	assert.Equal(t, 10, env.remaining(t), "付款失敗，票應歸還")

	var saved domain.Order
	require.NoError(t, env.db.First(&saved, order.ID).Error)
	assert.Equal(t, domain.OrderFailed, saved.Status)

	_, err = env.grab("carol", 1)
	assert.NoError(t, err, "付款失敗後應可以重搶")
}

func TestCompletePayment_Paid_KeepsTicketsAndBlocksRetry(t *testing.T) {
	env := newTestEnv(t, 10)

	order, err := env.grab("dave", 2)
	require.NoError(t, err)
	require.NoError(t, env.uc.CompletePayment(context.Background(), order, true))

	assert.Equal(t, 8, env.remaining(t))
	_, err = env.grab("dave", 1)
	assert.ErrorIs(t, err, apperror.ErrConflict)
}

func TestCompletePayment_CanceledContext_StillFinishes(t *testing.T) {
	env := newTestEnv(t, 10)

	order, err := env.grab("ivy", 1)
	require.NoError(t, err)

	// 模擬關機：worker 的 ctx 已被取消，但付款結果已確定，收尾仍要寫進 DB
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, env.uc.CompletePayment(ctx, order, true))

	var saved domain.Order
	require.NoError(t, env.db.First(&saved, order.ID).Error)
	assert.Equal(t, domain.OrderPaid, saved.Status)
}

func TestRecoverFromWAL_CancelsUnfinishedOrders(t *testing.T) {
	env := newTestEnv(t, 10)
	ctx := context.Background()

	// erin 付款完成；frank 搶到票但付款還沒處理就「崩潰」了
	paid, err := env.grab("erin", 2)
	require.NoError(t, err)
	require.NoError(t, env.uc.CompletePayment(ctx, paid, true))
	stuck, err := env.grab("frank", 3)
	require.NoError(t, err)

	// 模擬重啟：重新開 WAL 檔、建新的 usecase（記憶體裡的佔位都消失了）
	restarted := env.newUsecase(t)
	require.NoError(t, restarted.RecoverFromWAL(ctx))

	var stuckAfter, paidAfter domain.Order
	require.NoError(t, env.db.First(&stuckAfter, stuck.ID).Error)
	assert.Equal(t, domain.OrderCancelled, stuckAfter.Status, "崩潰前卡住的訂單應被取消")
	require.NoError(t, env.db.First(&paidAfter, paid.ID).Error)
	assert.Equal(t, domain.OrderPaid, paidAfter.Status, "已完成的訂單不受影響")

	// 再恢復一次不會重複處理
	require.NoError(t, restarted.RecoverFromWAL(ctx))

	// 重啟後佔位雖然消失，但 DB 檢查仍擋住已付款的 erin
	env.uc = restarted
	_, err = env.grab("erin", 1)
	assert.ErrorIs(t, err, apperror.ErrConflict)
}

func TestGrabTicket_QueueFull_Returns503AndCompensates(t *testing.T) {
	queueSize = 1
	t.Cleanup(func() { queueSize = 0 })
	env := newTestEnv(t, 10)

	_, err := env.grab("gina", 1) // 佔滿唯一的佇列位置
	require.NoError(t, err)

	_, err = env.grab("hank", 2)
	assert.ErrorIs(t, err, apperror.ErrUnavailable)
	assert.Equal(t, 9, env.remaining(t), "佇列滿了，hank 的 2 張要補償回來")

	var cancelled int64
	env.db.Model(&domain.Order{}).Where("user_id = ? AND status = ?", "hank", domain.OrderCancelled).Count(&cancelled)
	assert.Equal(t, int64(1), cancelled, "建好的訂單要被 Saga 取消")

	// 佔位也要釋放：佇列騰出空位後，hank 可以重搶
	<-env.queue
	_, err = env.grab("hank", 2)
	assert.NoError(t, err)
	assert.Equal(t, 7, env.remaining(t))
}
