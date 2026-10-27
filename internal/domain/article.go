package domain

// 教學對應：第 4 課（結構體）、第 13 課（Struct Tags）、第 14 課（GORM Model）

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// TS: Prisma schema 的 `model Article { id Int @id; title String @db.VarChar(200); ... }`。差別：Go 用一個 struct 加 tag 同時描述 JSON（json:"..."）與資料表（gorm:"..."），沒有獨立的 schema 檔。

// Article 定義文章實體
type Article struct {
	ID        uint           `json:"id" gorm:"primaryKey"`
	Title     string         `json:"title" gorm:"size:200;not null"`
	Content   string         `json:"content" gorm:"type:text;not null"`
	UserID    uint           `json:"user_id" gorm:"index;not null"`                  // 作者 ID（外鍵）
	User      User           `json:"user" gorm:"foreignKey:UserID"`                  // 關聯的使用者資料
	Comments  []Comment      `json:"comments,omitempty" gorm:"foreignKey:ArticleID"` // 文章的留言列表
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `json:"deleted_at,omitempty" gorm:"index"` // 軟刪除
}

// TS: const CreateArticleSchema = z.object({ title: z.string().min(1).max(200), content: z.string().min(1) })。差別：驗證規則寫在 binding tag 裡，型別與規則綁在同一個 struct，不必再 z.infer。

// CreateArticleRequest 定義建立文章的請求結構
type CreateArticleRequest struct {
	Title   string `json:"title" binding:"required,min=1,max=200" example:"我的第一篇文章"`
	Content string `json:"content" binding:"required,min=1" example:"這是文章的內容，支援很長的文字..."`
}

// TS: CreateArticleSchema.partial()（或 Partial<CreateArticleDto>）。差別：Go 沒有 Partial<T> 這種型別運算，要另寫一個 struct，用 omitempty 表示「可以不傳」。

// UpdateArticleRequest 定義更新文章的請求結構
type UpdateArticleRequest struct {
	Title   string `json:"title" binding:"omitempty,min=1,max=200" example:"更新後的標題"`
	Content string `json:"content" binding:"omitempty,min=1" example:"更新後的內容"`
}

// ArticleQuery 定義文章查詢參數
type ArticleQuery struct {
	Page     int    `form:"page" binding:"omitempty,min=1"`              // 頁碼（預設 1）
	PageSize int    `form:"page_size" binding:"omitempty,min=1,max=100"` // 每頁筆數（預設 10，最大 100）
	Search   string `form:"search"`                                      // 搜尋關鍵字（搜尋標題與內容）
	UserID   uint   `form:"user_id"`                                     // 依作者 ID 篩選
}

// ArticleRepository 定義文章的資料存取介面
// TS: interface ArticleRepository { create(a: Article): Promise<void>; findById(id: number): Promise<Article | null>; ... }。差別：「找不到」不是回傳 null，而是回傳 error；介面放在 domain 層（使用方），由 repository 層實作。
// 每個方法第一個參數都是 ctx：request 被取消或逾時時，資料層可以跟著中止查詢。
// TS: 對應的是把 AbortSignal 一路傳下去（create(a, { signal })）。差別：Go 慣例是 ctx 放第一個參數、每層都要明確傳遞，而且它同時攜帶取消訊號、截止時間與 request-scoped 值。
type ArticleRepository interface {
	Create(ctx context.Context, article *Article) error
	FindByID(ctx context.Context, id uint) (*Article, error)
	FindAll(ctx context.Context, query ArticleQuery) ([]Article, int64, error) // 回傳文章列表、總筆數、錯誤
	Update(ctx context.Context, article *Article) error
	Delete(ctx context.Context, id uint) error
}
