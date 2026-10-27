// Package worker 背景工作者（第 25 課 Goroutine Worker Pool）
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"ticket-system/internal/domain"
	"ticket-system/internal/grpc/payment"
	"ticket-system/internal/idempotency"
	"ticket-system/internal/mq"
	"ticket-system/internal/ws"

	"github.com/sony/gobreaker/v2"
	"go.opentelemetry.io/otel/trace"
)

// paymentTimeout 單次呼叫付款服務的逾時：下游卡住時不能讓 worker 永遠等下去（第 51 課）
const paymentTimeout = 3 * time.Second

// OrderCompleter 付款結果出來後負責收尾的對象（由 usecase.TicketUsecase 實作）
//
// 介面定義在使用方（worker），worker 不需要知道收尾細節（改狀態、歸還庫存、WAL）
type OrderCompleter interface {
	CompletePayment(ctx context.Context, order *domain.Order, paid bool) error
}

// PaymentWorker 支付處理工作者
// 從 Message Queue 消費訂單，透過 Circuit Breaker 呼叫支付服務
type PaymentWorker struct {
	broker      *mq.Broker
	orders      OrderCompleter
	idem        *idempotency.Store
	paymentSvc  payment.PaymentServiceClient
	breaker     *gobreaker.CircuitBreaker[*payment.PaymentResponse]
	hub         *ws.Hub
	tracer      trace.Tracer
	workerCount int
	wg          sync.WaitGroup // 追蹤所有 worker goroutine 的生命週期
}

// NewPaymentWorker 建立支付工作者
func NewPaymentWorker(
	broker *mq.Broker,
	orders OrderCompleter,
	idem *idempotency.Store,
	paymentSvc payment.PaymentServiceClient,
	breaker *gobreaker.CircuitBreaker[*payment.PaymentResponse],
	hub *ws.Hub,
	tracer trace.Tracer,
	workerCount int,
) *PaymentWorker {
	return &PaymentWorker{
		broker:      broker,
		orders:      orders,
		idem:        idem,
		paymentSvc:  paymentSvc,
		breaker:     breaker,
		hub:         hub,
		tracer:      tracer,
		workerCount: workerCount,
	}
}

// Start 啟動 Worker Pool（多個 goroutine 並發消費）
//
// 呼叫後立即返回，Worker 在背景執行。
// 使用 Wait() 等待所有 Worker 完全停止（在取消 ctx 之後）。
func (w *PaymentWorker) Start(ctx context.Context) {
	orders := w.broker.Subscribe("order.created")

	// TS: new Worker("order.created", processOrder, { concurrency: workerCount })（BullMQ）。差別：BullMQ 的 concurrency 是一個 event loop 上交錯跑多個 async job；這裡是真的開 N 個 goroutine，可平行使用多核心。
	for i := 0; i < w.workerCount; i++ {
		w.wg.Add(1)
		go func(id int) {
			defer w.wg.Done()
			slog.Info("支付 Worker 啟動", "worker_id", id)

			// TS: 最接近的是 await Promise.race([nextMessage(), abortPromise])。差別：select 原生支援「同時等多個 channel，誰先來處理誰」，不必自己包 Promise。
			for {
				select {
				case <-ctx.Done():
					slog.Info("支付 Worker 停止", "worker_id", id)
					return
				case msg, ok := <-orders:
					if !ok {
						return
					}
					// TS: const order = job.data as Order（不檢查）。差別：Payload 是 any，Go 的 .(*domain.Order) 執行期真的檢查，用 ok 接住型別不符的訊息。
					order, ok := msg.Payload.(*domain.Order)
					if !ok {
						slog.Error("訊息類型錯誤", "worker_id", id)
						continue
					}
					w.processOrder(ctx, id, order)
				}
			}
		}(i)
	}
}

// Wait 阻塞直到所有 Worker goroutine 完全停止
//
// 典型的 graceful shutdown 流程：
//
//	cancel()            // 1. 取消 context，通知 worker 停止
//	worker.Wait()       // 2. 等待所有 worker 處理完當前訂單並退出
//	broker.Close()      // 3. 關閉 broker（此時確保不會有 worker 在讀 channel）
func (w *PaymentWorker) Wait() {
	w.wg.Wait()
	slog.Info("所有支付 Worker 已停止")
}

// processOrder 處理單一訂單（透過 Circuit Breaker 呼叫支付服務）
func (w *PaymentWorker) processOrder(ctx context.Context, workerID int, order *domain.Order) {
	ctx, span := w.tracer.Start(ctx, "worker.processPayment")
	defer span.End()

	// 冪等性：MQ 是 at-least-once，同一筆訂單可能被投遞兩次，只能扣一次款
	// TryMark 是原子的「檢查 + 標記」，兩個 worker 同時拿到同一筆也只有一個會處理
	paymentKey := fmt.Sprintf("payment:order:%d", order.ID)
	if !w.idem.TryMark(paymentKey, 10*time.Minute) {
		slog.Warn("重複的付款訊息，略過", "worker_id", workerID, "order_id", order.ID)
		return
	}

	slog.Info("處理訂單", "worker_id", workerID, "order_id", order.ID)

	// 透過 Circuit Breaker 呼叫支付服務
	// TS: const breaker = new CircuitBreaker(callPayment, opts); await breaker.fire(req)（opossum）。差別：gobreaker v2 用泛型 CircuitBreaker[*PaymentResponse]，回傳值不用再轉型。
	resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
		callCtx, cancel := context.WithTimeout(ctx, paymentTimeout)
		defer cancel()
		return w.paymentSvc.ProcessPayment(callCtx, &payment.PaymentRequest{
			OrderID: order.ID,
			UserID:  order.UserID,
			Amount:  order.Amount,
		})
	})

	if ctx.Err() != nil {
		// 正在關機：不知道這筆到底付成功沒，保持 pending，
		// 下次啟動時由 WAL 恢復流程取消並歸還庫存
		slog.Warn("關機中斷付款，交給下次啟動的 WAL 恢復處理", "order_id", order.ID)
		return
	}

	paid := err == nil && resp.Success
	switch {
	case err != nil:
		// 熔斷器開啟或其他錯誤
		slog.Error("支付呼叫失敗（熔斷器）", "order_id", order.ID, "error", err)
	case resp.Success:
		slog.Info("訂單支付成功", "order_id", order.ID, "tx_id", resp.TransactionID)
	default:
		slog.Warn("訂單支付失敗", "order_id", order.ID, "message", resp.Message)
	}

	// 收尾：成功 → paid；失敗 → failed + 票歸還庫存 + 使用者可以重搶
	if err := w.orders.CompletePayment(ctx, order, paid); err != nil {
		slog.Error("訂單收尾失敗", "order_id", order.ID, "error", err)
		return
	}

	status := domain.OrderFailed
	if paid {
		status = domain.OrderPaid
	}
	w.notifyOrderStatus(order.ID, status)
}

// notifyOrderStatus 透過 WebSocket 通知訂單狀態
func (w *PaymentWorker) notifyOrderStatus(orderID uint, status domain.OrderStatus) {
	// TS: io.emit("message", { type: "order.status", orderId, status })（socket.io）。差別：map[string]any 相當於臨時物件字面值；這裡是廣播給「所有」連線，沒有 socket.io 的 room 可以只發給下單的人。
	w.hub.Broadcast(map[string]any{
		"type":     "order.status",
		"order_id": orderID,
		"status":   status,
	})
}
