// Package usecase 搶票核心業務邏輯
package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"ticket-system/internal/domain"
	"ticket-system/internal/idempotency"
	"ticket-system/internal/mq"
	"ticket-system/internal/saga"
	"ticket-system/internal/wal"
	"ticket-system/pkg/apperror"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// walOpGrabTicket WAL 中「一筆搶票」的操作名稱
const walOpGrabTicket = "grab_ticket"

// completeTimeout 付款收尾（改訂單狀態、歸還庫存）的逾時，見 CompletePayment
const completeTimeout = 5 * time.Second

// grabPayload 寫進 WAL 的搶票資料，崩潰恢復時靠它找到對應的訂單
// （每人每場只能有一筆進行中的訂單，所以 event_id + user_id 就能唯一找到它）
type grabPayload struct {
	EventID  uint   `json:"event_id"`
	UserID   string `json:"user_id"`
	Quantity int    `json:"quantity"`
}

// TicketUsecase 搶票業務邏輯
type TicketUsecase struct {
	stock      domain.StockStore
	eventRepo  domain.EventRepository
	orderWrite domain.OrderWriteRepository
	orderRead  domain.OrderReadRepository
	broker     *mq.Broker
	wal        *wal.WAL
	idem       *idempotency.Store
	tracer     trace.Tracer
}

// NewTicketUsecase 建立搶票 Usecase
func NewTicketUsecase(
	stock domain.StockStore,
	eventRepo domain.EventRepository,
	orderWrite domain.OrderWriteRepository,
	orderRead domain.OrderReadRepository,
	broker *mq.Broker,
	walLog *wal.WAL,
	idem *idempotency.Store,
	tracer trace.Tracer,
) *TicketUsecase {
	return &TicketUsecase{
		stock:      stock,
		eventRepo:  eventRepo,
		orderWrite: orderWrite,
		orderRead:  orderRead,
		broker:     broker,
		wal:        walLog,
		idem:       idem,
		tracer:     tracer,
	}
}

func stockKey(eventID uint) string {
	return fmt.Sprintf("stock:event:%d", eventID)
}

// userGrabKey 「這個使用者在這場活動已經有一筆進行中的訂單」的佔位 key
func userGrabKey(eventID uint, userID string) string {
	return fmt.Sprintf("grab:event:%d:user:%s", eventID, userID)
}

// GrabTicket 搶票（核心流程）
//
//  1. 每人每場限一筆：用 idempotency 的 TryMark 原子佔位，連點兩下只有第一下會成功
//  2. 先寫 WAL（pending），再開始動庫存——崩潰重啟後才知道有哪些搶票做到一半
//  3. 用 Saga 依序執行「扣庫存 → 建訂單 → 送付款佇列」，任何一步失敗就反向補償
//  4. WAL 在付款 Worker 處理完（CompletePayment）才會 Commit / Fail
func (u *TicketUsecase) GrabTicket(ctx context.Context, cmd domain.OrderCommand) (*domain.Order, error) {
	ctx, span := u.tracer.Start(ctx, "usecase.GrabTicket",
		trace.WithAttributes(
			attribute.Int("event_id", int(cmd.EventID)),
			attribute.String("user_id", cmd.UserID),
			attribute.Int("quantity", cmd.Quantity),
		),
	)
	defer span.End()

	// 1. 檢查活動存在
	event, err := u.eventRepo.FindByID(ctx, cmd.EventID)
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrNotFound, "活動 ID=%d", cmd.EventID)
	}

	key := stockKey(cmd.EventID)

	// 快速檢查：明顯已售罄就直接回絕，不必寫 WAL（真正防超賣的是後面的原子扣減）
	if remaining, err := u.stock.Get(ctx, key); err == nil && remaining < cmd.Quantity {
		return nil, apperror.Wrap(apperror.ErrSoldOut, "活動 %s 已售罄", event.Name)
	}

	// 2. 每人每場限一筆
	userKey := userGrabKey(cmd.EventID, cmd.UserID)
	if !u.idem.TryMark(userKey, 0) {
		return nil, apperror.Wrap(apperror.ErrConflict, "每人每場限搶一筆，你已經有一筆訂單了")
	}
	// 佔位只存在記憶體，重啟後會消失，所以再查一次 DB
	active, err := u.orderWrite.HasActiveOrder(ctx, cmd.EventID, cmd.UserID)
	if err != nil {
		u.idem.Unmark(userKey)
		return nil, apperror.Wrap(apperror.ErrInternal, "查詢訂單失敗")
	}
	if active {
		// 佔位保留：這個使用者確實已經有一筆有效訂單
		return nil, apperror.Wrap(apperror.ErrConflict, "每人每場限搶一筆，你已經有一筆訂單了")
	}

	// 3. 先寫 WAL，再動庫存
	payload, _ := json.Marshal(grabPayload{EventID: cmd.EventID, UserID: cmd.UserID, Quantity: cmd.Quantity})
	walEntry, err := u.wal.Write(walOpGrabTicket, string(payload))
	if err != nil {
		u.idem.Unmark(userKey)
		span.RecordError(err)
		return nil, apperror.Wrap(apperror.ErrInternal, "寫入 WAL 失敗")
	}

	// 4. Saga：扣庫存 → 建訂單 → 送付款佇列
	var remaining int64
	order := &domain.Order{
		EventID:  cmd.EventID,
		UserID:   cmd.UserID,
		Quantity: cmd.Quantity,
		Amount:   event.Price * float64(cmd.Quantity),
		Status:   domain.OrderPending,
		WALID:    walEntry.ID,
	}

	tx := saga.New("搶票交易")
	tx.AddStep("扣除庫存",
		func(ctx context.Context) error {
			// 原子扣庫存（Redis Lua script 或 Memory CAS，不會超賣）
			r, err := u.stock.DecrIfSufficient(ctx, key, int64(cmd.Quantity))
			if errors.Is(err, domain.ErrInsufficientStock) {
				return apperror.Wrap(apperror.ErrSoldOut, "活動 %s 已售罄", event.Name)
			}
			remaining = r
			return err
		},
		func(ctx context.Context) error {
			_, err := u.stock.IncrBy(ctx, key, int64(cmd.Quantity))
			return err
		},
	)
	tx.AddStep("建立訂單",
		func(ctx context.Context) error { return u.orderWrite.Create(ctx, order) },
		func(ctx context.Context) error {
			return u.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderCancelled)
		},
	)
	tx.AddStep("送進付款佇列",
		func(ctx context.Context) error {
			// 待付款訂單不能弄丟：佇列滿了就回傳錯誤，讓 Saga 補償（取消訂單、歸還庫存），
			// 使用者拿到 503 可以稍後再試，而不是訂單默默卡在 pending（第 51 課 load shedding）
			return u.broker.TryPublish("order.created", order)
		},
		nil, // 最後一步，不會有「後面的步驟失敗」需要撤回它
	)

	if _, err := tx.Run(ctx); err != nil {
		u.wal.Fail(walEntry.ID)
		u.idem.Unmark(userKey)
		if errors.Is(err, apperror.ErrSoldOut) {
			slog.Info("庫存不足", "event_id", cmd.EventID)
			return nil, apperror.Wrap(apperror.ErrSoldOut, "活動 %s 已售罄", event.Name)
		}
		if errors.Is(err, mq.ErrQueueFull) {
			slog.Warn("付款佇列已滿，回絕搶票", "event_id", cmd.EventID)
			return nil, apperror.Wrap(apperror.ErrUnavailable, "系統忙碌中，請稍後再試")
		}
		span.RecordError(err)
		return nil, apperror.Wrap(apperror.ErrInternal, "搶票失敗，已自動復原")
	}

	span.AddEvent("訂單已發送到佇列", trace.WithAttributes(
		attribute.Int64("remaining", remaining),
	))

	// 5. 廣播剩餘票數
	u.broker.Publish("stock.updated", domain.TicketStock{
		EventID:   cmd.EventID,
		Total:     event.TotalTickets,
		Remaining: int(remaining),
	})

	slog.Info("搶票成功",
		"order_id", order.ID,
		"event_id", cmd.EventID,
		"user_id", cmd.UserID,
		"remaining", remaining,
	)

	return order, nil
}

// CompletePayment 付款結果出來後收尾（由付款 Worker 呼叫）
//
//   - 付款成功：訂單改 paid，釋放記憶體中的佔位（之後靠 DB 的 HasActiveOrder 擋重搶），WAL Commit
//   - 付款失敗：訂單改 failed，票加回庫存、釋放「每人每場限一筆」的佔位讓使用者可以重搶，WAL Fail
func (u *TicketUsecase) CompletePayment(ctx context.Context, order *domain.Order, paid bool) error {
	// 付款結果已經確定，收尾（改訂單狀態、歸還庫存）必須做完：
	// worker 的 ctx 在關機時會被取消，若直接沿用，DB 更新可能做到一半就回傳 context.Canceled，
	// 訂單留在 pending、WAL 也沒 Commit / Fail。所以用 WithoutCancel 切斷「取消訊號」
	// （保留 ctx 裡的值，例如 trace span），再加一個短逾時，避免 DB 卡住時收尾永遠不結束。
	// TS: 等同於收尾時不再傳原本的 AbortSignal，改用 AbortSignal.timeout(completeTimeout)。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completeTimeout)
	defer cancel()

	if paid {
		if err := u.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderPaid); err != nil {
			return err
		}
		// 佔位只需要擋住「付款還沒結束」這段時間；付完款後 DB 裡已有 paid 訂單，
		// HasActiveOrder 會擋住重搶。不釋放的話，每個買過票的人都會永遠留一個 key 在記憶體裡
		u.idem.Unmark(userGrabKey(order.EventID, order.UserID))
		return u.wal.Commit(order.WALID)
	}

	if err := u.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderFailed); err != nil {
		return err
	}

	remaining, err := u.stock.IncrBy(ctx, stockKey(order.EventID), int64(order.Quantity))
	if err != nil {
		return fmt.Errorf("歸還庫存失敗: %w", err)
	}
	u.idem.Unmark(userGrabKey(order.EventID, order.UserID))

	if event, err := u.eventRepo.FindByID(ctx, order.EventID); err == nil {
		u.broker.Publish("stock.updated", domain.TicketStock{
			EventID:   order.EventID,
			Total:     event.TotalTickets,
			Remaining: int(remaining),
		})
	}

	slog.Info("付款失敗，票已歸還", "order_id", order.ID, "quantity", order.Quantity, "remaining", remaining)
	return u.wal.Fail(order.WALID)
}

// RecoverFromWAL 啟動時善後：把崩潰前做到一半的搶票訂單取消
//
// 必須在 InitStock（seedEvents）之前呼叫：
// 這裡只把卡在 pending 的訂單改成 cancelled，接著 seedEvents 會依 DB 重新計算剩餘票數，
// 被取消的票自然就回到庫存裡
func (u *TicketUsecase) RecoverFromWAL(ctx context.Context) error {
	for _, entry := range u.wal.Recover() {
		if entry.Operation != walOpGrabTicket {
			continue
		}
		var p grabPayload
		if err := json.Unmarshal([]byte(entry.Payload), &p); err != nil {
			slog.Error("WAL 記錄無法解析，略過", "id", entry.ID, "error", err)
			continue
		}
		cancelled, err := u.orderWrite.CancelPending(ctx, p.EventID, p.UserID)
		if err != nil {
			return fmt.Errorf("恢復 WAL id=%d 失敗: %w", entry.ID, err)
		}
		slog.Warn("恢復：取消崩潰前未完成的搶票",
			"wal_id", entry.ID,
			"event_id", p.EventID,
			"user_id", p.UserID,
			"cancelled_orders", cancelled,
		)
		if err := u.wal.Fail(entry.ID); err != nil {
			return err
		}
	}
	return nil
}

// GetStock 取得即時庫存
func (u *TicketUsecase) GetStock(ctx context.Context, eventID uint) (*domain.TicketStock, error) {
	event, err := u.eventRepo.FindByID(ctx, eventID)
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrNotFound, "活動 ID=%d", eventID)
	}

	remaining, err := u.stock.Get(ctx, stockKey(eventID))
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrInternal, "讀取庫存失敗")
	}

	return &domain.TicketStock{
		EventID:   eventID,
		Total:     event.TotalTickets,
		Remaining: remaining,
	}, nil
}

// InitStock 初始化活動庫存
func (u *TicketUsecase) InitStock(ctx context.Context, eventID uint, total int) error {
	return u.stock.Set(ctx, stockKey(eventID), total)
}

// GetOrder 查詢訂單（CQRS Read）
func (u *TicketUsecase) GetOrder(ctx context.Context, orderID uint) (*domain.OrderView, error) {
	view, err := u.orderRead.FindByID(ctx, orderID)
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrNotFound, "訂單 ID=%d", orderID)
	}
	return view, nil
}

// GetUserOrders 查詢使用者的所有訂單（CQRS Read）
func (u *TicketUsecase) GetUserOrders(ctx context.Context, userID string) ([]domain.OrderView, error) {
	return u.orderRead.FindByUserID(ctx, userID)
}

// GetAllEvents 取得所有活動
func (u *TicketUsecase) GetAllEvents(ctx context.Context) ([]domain.Event, error) {
	return u.eventRepo.FindAll(ctx)
}
