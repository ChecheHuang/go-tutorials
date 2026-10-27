// Package repository 實作 domain 層定義的 Repository 介面
// 使用 GORM 作為 ORM 框架，SQLite 作為資料庫
// 教學對應：第 10 課（Clean Architecture Repository 層）、第 14 課（GORM CRUD）
package repository

import (
	"context"

	"blog-api/internal/domain"

	"gorm.io/gorm"
)

// userRepository 實作 domain.UserRepository 介面
type userRepository struct {
	db *gorm.DB
}

// NewUserRepository 建立使用者 Repository 實例
// 接收 GORM 資料庫連線作為依賴注入
func NewUserRepository(db *gorm.DB) domain.UserRepository {
	return &userRepository{db: db}
}

// Create 建立新使用者
// WithContext 把 request 的 ctx 交給 GORM：ctx 被取消或逾時，SQL 會中止並回傳 ctx.Err()
func (r *userRepository) Create(ctx context.Context, user *domain.User) error {
	return r.db.WithContext(ctx).Create(user).Error
}

// FindByID 根據 ID 查詢使用者
func (r *userRepository) FindByID(ctx context.Context, id uint) (*domain.User, error) {
	var user domain.User
	if err := r.db.WithContext(ctx).First(&user, id).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// FindByEmail 根據 Email 查詢使用者
// 常用於登入驗證時查找使用者
func (r *userRepository) FindByEmail(ctx context.Context, email string) (*domain.User, error) {
	var user domain.User
	if err := r.db.WithContext(ctx).Where("email = ?", email).First(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}
