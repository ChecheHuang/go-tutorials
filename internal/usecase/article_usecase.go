package usecase

// 教學對應：第 10 課（Clean Architecture Usecase 層）、第 16 課（Error Wrapping）

import (
	"context"

	"blog-api/internal/domain"
	"blog-api/pkg/apperror"
)

// ArticleUsecase 定義文章業務邏輯的介面
// TS: interface ArticleService { create(userId: number, dto: CreateArticleDto): Promise<Article>; ... }。差別：方法是同步的（沒有 Promise），回傳 (值, error) 二元組；第一個參數 ctx 在 TS 沒有直接對應，最接近的是另外傳一個 AbortSignal。
type ArticleUsecase interface {
	Create(ctx context.Context, userID uint, req domain.CreateArticleRequest) (*domain.Article, error)
	GetByID(ctx context.Context, id uint) (*domain.Article, error)
	GetAll(ctx context.Context, query domain.ArticleQuery) ([]domain.Article, int64, error)
	Update(ctx context.Context, id, userID uint, req domain.UpdateArticleRequest) (*domain.Article, error)
	Delete(ctx context.Context, id, userID uint) error
}

// articleUsecase 實作 ArticleUsecase 介面
type articleUsecase struct {
	articleRepo domain.ArticleRepository
}

// NewArticleUsecase 建立文章 Usecase 實例
// TS: export class ArticleService { constructor(private readonly repo: ArticleRepository) {} }。差別：struct 是小寫（不匯出），外部只能透過這個工廠函式拿到「介面」，等於強制 programming to interface。
func NewArticleUsecase(articleRepo domain.ArticleRepository) ArticleUsecase {
	return &articleUsecase{articleRepo: articleRepo}
}

// Create 建立新文章
func (u *articleUsecase) Create(ctx context.Context, userID uint, req domain.CreateArticleRequest) (*domain.Article, error) {
	article := &domain.Article{
		Title:   req.Title,
		Content: req.Content,
		UserID:  userID,
	}

	// TS: try { await this.repo.create(a) } catch (e) { throw new InternalServerErrorException("建立文章失敗") }。差別：沒有例外，用 apperror.Wrap 把哨兵錯誤包起來往上回傳，handler 再用 errors.Is 判斷狀態碼。
	if err := u.articleRepo.Create(ctx, article); err != nil {
		return nil, apperror.Wrap(apperror.ErrInternal, "建立文章失敗")
	}

	return u.articleRepo.FindByID(ctx, article.ID)
}

// GetByID 根據 ID 取得文章詳情（含作者與留言）
func (u *articleUsecase) GetByID(ctx context.Context, id uint) (*domain.Article, error) {
	article, err := u.articleRepo.FindByID(ctx, id)
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrNotFound, "文章 ID=%d", id)
	}
	return article, nil
}

// GetAll 取得文章列表（支援分頁與搜尋）
func (u *articleUsecase) GetAll(ctx context.Context, query domain.ArticleQuery) ([]domain.Article, int64, error) {
	return u.articleRepo.FindAll(ctx, query)
}

// Update 更新文章（只有作者本人可以更新）
func (u *articleUsecase) Update(ctx context.Context, id, userID uint, req domain.UpdateArticleRequest) (*domain.Article, error) {
	article, err := u.articleRepo.FindByID(ctx, id)
	if err != nil {
		return nil, apperror.Wrap(apperror.ErrNotFound, "文章 ID=%d", id)
	}

	// TS: if (article.userId !== userId) throw new ForbiddenException()。差別：權限錯誤一樣是「回傳值」，靠 ErrForbidden 哨兵讓 handler 對應到 403。
	if article.UserID != userID {
		return nil, apperror.Wrap(apperror.ErrForbidden, "無權限修改文章 ID=%d", id)
	}

	// TS: if (dto.title !== undefined) article.title = dto.title。差別：Go 字串沒有 undefined，沒傳就是零值 ""，所以用 != "" 判斷「有沒有給」（代價是無法刻意設成空字串）。
	if req.Title != "" {
		article.Title = req.Title
	}
	if req.Content != "" {
		article.Content = req.Content
	}

	if err := u.articleRepo.Update(ctx, article); err != nil {
		return nil, apperror.Wrap(apperror.ErrInternal, "更新文章失敗")
	}

	return article, nil
}

// Delete 刪除文章（只有作者本人可以刪除）
func (u *articleUsecase) Delete(ctx context.Context, id, userID uint) error {
	article, err := u.articleRepo.FindByID(ctx, id)
	if err != nil {
		return apperror.Wrap(apperror.ErrNotFound, "文章 ID=%d", id)
	}

	if article.UserID != userID {
		return apperror.Wrap(apperror.ErrForbidden, "無權限刪除文章 ID=%d", id)
	}

	return u.articleRepo.Delete(ctx, id)
}
