package repository

// 教學對應：第 10 課（Clean Architecture Repository 層）、第 14 課（GORM CRUD）、第 28 課（資料庫進階）

import (
	"context"

	"blog-api/internal/domain"

	"gorm.io/gorm"
)

// articleRepository 實作 domain.ArticleRepository 介面
type articleRepository struct {
	db *gorm.DB
}

// NewArticleRepository 建立文章 Repository 實例
// TS: class PrismaArticleRepository implements ArticleRepository { constructor(private prisma: PrismaClient) {} }。差別：Go 不寫 implements，只要方法齊全，回傳型別寫 domain.ArticleRepository 就由編譯器檢查。
func NewArticleRepository(db *gorm.DB) domain.ArticleRepository {
	return &articleRepository{db: db}
}

// Create 在交易中建立新文章
func (r *articleRepository) Create(ctx context.Context, article *domain.Article) error {
	// TS: await prisma.$transaction(async (tx) => { ... })。差別：callback 回傳 error 就 rollback、回傳 nil 就 commit，不是靠 throw。
	// tx 繼承 WithContext 的 ctx：交易途中 request 被取消，交易會中止並 rollback。
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(article).Error; err != nil {
			return err
		}
		// 在同一個交易中載入關聯的使用者資料
		return tx.Preload("User").First(article, article.ID).Error
	})
}

// FindByID 根據 ID 查詢文章，同時預載入作者與留言資料
func (r *articleRepository) FindByID(ctx context.Context, id uint) (*domain.Article, error) {
	var article domain.Article
	// TS: prisma.article.findUnique({ where: { id }, include: { user: true, comments: { include: { user: true } } } })。差別：GORM 用字串指定關聯名稱（"Comments.User"），打錯要到執行期才會發現。
	err := r.db.WithContext(ctx).Preload("User").Preload("Comments").Preload("Comments.User").First(&article, id).Error
	if err != nil {
		return nil, err
	}
	return &article, nil
}

// FindAll 根據查詢條件回傳文章列表與總筆數
func (r *articleRepository) FindAll(ctx context.Context, query domain.ArticleQuery) ([]domain.Article, int64, error) {
	var articles []domain.Article
	var total int64

	if query.Page <= 0 {
		query.Page = 1
	}
	if query.PageSize <= 0 {
		query.PageSize = 10
	}

	db := r.db.WithContext(ctx).Model(&domain.Article{})

	// TS: where: { OR: [{ title: { contains: q } }, { content: { contains: q } }] }。差別：這裡是手寫 SQL 片段 + ? 佔位符（參數化查詢，一樣防 SQL injection）。
	if query.Search != "" {
		searchPattern := "%" + query.Search + "%"
		db = db.Where("title LIKE ? OR content LIKE ?", searchPattern, searchPattern)
	}

	if query.UserID > 0 {
		db = db.Where("user_id = ?", query.UserID)
	}

	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// TS: prisma.article.findMany({ skip: offset, take: pageSize, orderBy: { createdAt: "desc" } }) 搭配 prisma.article.count()。差別：GORM 是可串接的 builder，同一個 db 先 Count 再 Find，條件共用。
	offset := (query.Page - 1) * query.PageSize
	err := db.Preload("User").
		Order("created_at DESC").
		Offset(offset).
		Limit(query.PageSize).
		Find(&articles).Error

	return articles, total, err
}

// Update 更新文章
func (r *articleRepository) Update(ctx context.Context, article *domain.Article) error {
	return r.db.WithContext(ctx).Save(article).Error
}

// Delete 刪除文章（軟刪除，GORM 偵測到 DeletedAt 欄位會自動處理）
// TS: Prisma 沒有內建軟刪除，要自己加 deletedAt 欄位＋middleware/extension 過濾。差別：GORM 看到 gorm.DeletedAt 欄位就自動把 Delete 變成 UPDATE，查詢也自動過濾。
func (r *articleRepository) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Delete(&domain.Article{}, id).Error
}
