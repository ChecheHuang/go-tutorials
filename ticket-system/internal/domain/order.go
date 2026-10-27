package domain

import (
	"context"
	"time"
)

// OrderStatus 訂單狀態
type OrderStatus string

const (
	OrderPending   OrderStatus = "pending"   // 待支付
	OrderPaid      OrderStatus = "paid"      // 已支付
	OrderFailed    OrderStatus = "failed"    // 支付失敗
	OrderCancelled OrderStatus = "cancelled" // 已取消
)

// Order 定義訂單實體（CQRS Write Model）
type Order struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// idx_order_event_user_status 是 HasActiveOrder / CancelPending 用的複合索引：
	// WHERE event_id = ? AND user_id = ? AND status ... 一次就能定位，不必用單欄索引再逐筆過濾
	EventID   uint        `json:"event_id" gorm:"index;index:idx_order_event_user_status,priority:1;not null"`
	UserID    string      `json:"user_id" gorm:"index;index:idx_order_event_user_status,priority:2;not null"` // 簡化為字串，不做真實認證
	Quantity  int         `json:"quantity" gorm:"not null;default:1"`
	Amount    float64     `json:"amount" gorm:"not null"`
	Status    OrderStatus `json:"status" gorm:"size:20;not null;default:pending;index:idx_order_event_user_status,priority:3"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`

	// WALID 這筆訂單對應的 WAL 記錄（只在記憶體中隨 MQ 訊息傳遞，不存 DB、不回給前端）
	WALID uint64 `json:"-" gorm:"-"`
}

// OrderView 訂單查詢視圖（CQRS Read Model）
type OrderView struct {
	ID        uint        `json:"id"`
	EventID   uint        `json:"event_id"`
	EventName string      `json:"event_name"`
	UserID    string      `json:"user_id"`
	Quantity  int         `json:"quantity"`
	Amount    float64     `json:"amount"`
	Status    OrderStatus `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
}

// OrderCommand 搶票指令
type OrderCommand struct {
	EventID  uint   `json:"event_id" binding:"required"`
	UserID   string `json:"user_id" binding:"required"`
	Quantity int    `json:"quantity" binding:"required,min=1,max=4"`
}

// OrderWriteRepository 寫入用 Repository（CQRS Write）
type OrderWriteRepository interface {
	Create(ctx context.Context, order *Order) error
	UpdateStatus(ctx context.Context, id uint, status OrderStatus) error
	// HasActiveOrder 使用者在該活動是否已有進行中（pending）或已付款（paid）的訂單
	HasActiveOrder(ctx context.Context, eventID uint, userID string) (bool, error)
	// CancelPending 把使用者在該活動卡在 pending 的訂單改成 cancelled（崩潰恢復用），回傳影響筆數
	CancelPending(ctx context.Context, eventID uint, userID string) (int64, error)
}

// OrderReadRepository 查詢用 Repository（CQRS Read）
type OrderReadRepository interface {
	FindByID(ctx context.Context, id uint) (*OrderView, error)
	FindByUserID(ctx context.Context, userID string) ([]OrderView, error)
	FindByEventID(ctx context.Context, eventID uint) ([]OrderView, error)
}
