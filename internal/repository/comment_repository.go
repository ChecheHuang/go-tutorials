package repository

import (
	"context"

	"blog-api/internal/domain"

	"gorm.io/gorm"
)

// commentRepository 實作 domain.CommentRepository 介面
type commentRepository struct {
	db *gorm.DB
}

// NewCommentRepository 建立留言 Repository 實例
func NewCommentRepository(db *gorm.DB) domain.CommentRepository {
	return &commentRepository{db: db}
}

// Create 建立新留言
func (r *commentRepository) Create(ctx context.Context, comment *domain.Comment) error {
	return r.db.WithContext(ctx).Create(comment).Error
}

// FindByID 根據 ID 查詢留言，同時預載入留言者資料
func (r *commentRepository) FindByID(ctx context.Context, id uint) (*domain.Comment, error) {
	var comment domain.Comment
	if err := r.db.WithContext(ctx).Preload("User").First(&comment, id).Error; err != nil {
		return nil, err
	}
	return &comment, nil
}

// FindByArticleID 取得某篇文章的所有留言
// 依建立時間升序排列，同時載入留言者資訊
func (r *commentRepository) FindByArticleID(ctx context.Context, articleID uint) ([]domain.Comment, error) {
	var comments []domain.Comment
	err := r.db.WithContext(ctx).Preload("User").
		Where("article_id = ?", articleID).
		Order("created_at ASC").
		Find(&comments).Error
	return comments, err
}

// Update 更新留言
func (r *commentRepository) Update(ctx context.Context, comment *domain.Comment) error {
	return r.db.WithContext(ctx).Save(comment).Error
}

// Delete 刪除留言（Comment 有 DeletedAt 欄位，GORM 會做軟刪除：只填 deleted_at，查詢時自動排除）
func (r *commentRepository) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Delete(&domain.Comment{}, id).Error
}
