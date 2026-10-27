package repository

import (
	"context"

	"ticket-system/internal/domain"

	"gorm.io/gorm"
)

// orderWriteRepository CQRS 寫入端
type orderWriteRepository struct{ db *gorm.DB }

func NewOrderWriteRepository(db *gorm.DB) domain.OrderWriteRepository {
	return &orderWriteRepository{db: db}
}

func (r *orderWriteRepository) Create(ctx context.Context, order *domain.Order) error {
	return r.db.WithContext(ctx).Create(order).Error
}

func (r *orderWriteRepository) UpdateStatus(ctx context.Context, id uint, status domain.OrderStatus) error {
	return r.db.WithContext(ctx).Model(&domain.Order{}).Where("id = ?", id).Update("status", status).Error
}

func (r *orderWriteRepository) HasActiveOrder(ctx context.Context, eventID uint, userID string) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&domain.Order{}).
		Where("event_id = ? AND user_id = ? AND status IN ?", eventID, userID,
			[]domain.OrderStatus{domain.OrderPending, domain.OrderPaid}).
		Count(&count).Error
	return count > 0, err
}

func (r *orderWriteRepository) CancelPending(ctx context.Context, eventID uint, userID string) (int64, error) {
	result := r.db.WithContext(ctx).Model(&domain.Order{}).
		Where("event_id = ? AND user_id = ? AND status = ?", eventID, userID, domain.OrderPending).
		Update("status", domain.OrderCancelled)
	return result.RowsAffected, result.Error
}
