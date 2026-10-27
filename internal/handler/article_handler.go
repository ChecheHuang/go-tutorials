package handler

// 教學對應：第 12 課（Gin 框架）、第 13 課（JSON Binding）、第 7 課（Early Return）

import (
	"strconv"

	"blog-api/internal/domain"
	"blog-api/internal/usecase"
	"blog-api/pkg/response"

	"github.com/gin-gonic/gin"
)

// ArticleHandler 處理文章相關的 HTTP 請求
// TS: @Controller("articles") class ArticleController { constructor(private svc: ArticleService) {} }。差別：沒有裝飾器，依賴放在 struct 欄位，由 NewArticleHandler 手動注入。
type ArticleHandler struct {
	articleUsecase usecase.ArticleUsecase
}

// NewArticleHandler 建立文章 Handler 實例
func NewArticleHandler(articleUsecase usecase.ArticleUsecase) *ArticleHandler {
	return &ArticleHandler{articleUsecase: articleUsecase}
}

// Create 建立新文章
// @Summary     建立文章
// @Description 建立一篇新文章（需要登入）
// @Tags        articles
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       request body domain.CreateArticleRequest true "文章資訊"
// @Success     201 {object} response.Response{data=domain.Article}
// @Failure     400 {object} response.Response
// @Failure     401 {object} response.Response
// @Router      /articles [post]
func (h *ArticleHandler) Create(c *gin.Context) {
	var req domain.CreateArticleRequest

	// TS: const parsed = CreateArticleSchema.safeParse(req.body); if (!parsed.success) return res.status(400).json(...)。差別：驗證規則寫在 struct tag（binding:"required"），解析＋驗證一次完成。
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "請求參數驗證失敗："+err.Error())
		return
	}

	// TS: const userId = req.user.id（Passport 掛上去的）。差別：Gin 的 c.Get/GetUint 是 map[string]any，key 打錯不會有編譯錯誤，只會拿到零值 0。
	userID := c.GetUint("user_id")

	// TS: const article = await this.svc.create(userId, dto)（失敗會 throw）。差別：Go 沒有 await 也沒有 throw，錯誤是第二個回傳值，要立刻 if err != nil。
	// c.Request.Context() 會在 client 斷線（或這個 request 處理結束）時被取消，往下傳到 usecase → repository → GORM，查詢就能跟著中止。TS（Express）沒有內建這個機制，要自己監聽 req 的 "close" 事件再觸發 AbortController。
	article, err := h.articleUsecase.Create(c.Request.Context(), userID, req)
	if err != nil {
		handleError(c, err)
		return
	}

	response.Created(c, article)
}

// GetByID 取得單篇文章詳情
// @Summary     取得文章詳情
// @Description 根據 ID 取得文章詳情，包含作者與留言
// @Tags        articles
// @Produce     json
// @Param       id path int true "文章 ID" example(1)
// @Success     200 {object} response.Response{data=domain.Article}
// @Failure     404 {object} response.Response
// @Router      /articles/{id} [get]
func (h *ArticleHandler) GetByID(c *gin.Context) {
	// TS: const id = Number(req.params.id); if (Number.isNaN(id)) ...（或 NestJS 的 ParseIntPipe）。差別：strconv.ParseUint 直接回傳 err，不會悄悄變成 NaN。
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		response.BadRequest(c, "無效的文章 ID")
		return
	}

	article, err := h.articleUsecase.GetByID(c.Request.Context(), uint(id))
	if err != nil {
		handleError(c, err)
		return
	}

	response.Success(c, article)
}

// GetAll 取得文章列表（支援分頁與搜尋）
// @Summary     取得文章列表
// @Description 取得文章列表，支援分頁、關鍵字搜尋與依作者篩選
// @Tags        articles
// @Produce     json
// @Param       page      query int    false "頁碼（預設 1）"
// @Param       page_size query int    false "每頁筆數（預設 10，最大 100）"
// @Param       search    query string false "搜尋關鍵字"
// @Param       user_id   query int    false "依作者 ID 篩選"
// @Success     200 {object} response.Response{data=response.PaginatedData}
// @Router      /articles [get]
func (h *ArticleHandler) GetAll(c *gin.Context) {
	var query domain.ArticleQuery

	// TS: z.object({ page: z.coerce.number().min(1).optional(), ... }).parse(req.query)。差別：form tag 對應 query 名稱，型別轉換（字串→int）由 binding 自動處理。
	if err := c.ShouldBindQuery(&query); err != nil {
		response.BadRequest(c, "查詢參數驗證失敗："+err.Error())
		return
	}

	if query.Page <= 0 {
		query.Page = 1
	}
	if query.PageSize <= 0 {
		query.PageSize = 10
	}

	articles, total, err := h.articleUsecase.GetAll(c.Request.Context(), query)
	if err != nil {
		handleError(c, err)
		return
	}

	response.Paginated(c, articles, total, query.Page, query.PageSize)
}

// Update 更新文章
// @Summary     更新文章
// @Description 更新指定文章（只有作者本人可以更新）
// @Tags        articles
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       id      path int                       true "文章 ID"
// @Param       request body domain.UpdateArticleRequest true "更新資訊"
// @Success     200 {object} response.Response{data=domain.Article}
// @Failure     400 {object} response.Response
// @Failure     401 {object} response.Response
// @Failure     403 {object} response.Response
// @Router      /articles/{id} [put]
func (h *ArticleHandler) Update(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		response.BadRequest(c, "無效的文章 ID")
		return
	}

	var req domain.UpdateArticleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "請求參數驗證失敗："+err.Error())
		return
	}

	userID := c.GetUint("user_id")

	article, err := h.articleUsecase.Update(c.Request.Context(), uint(id), userID, req)
	if err != nil {
		handleError(c, err)
		return
	}

	response.Success(c, article)
}

// Delete 刪除文章
// @Summary     刪除文章
// @Description 刪除指定文章（只有作者本人可以刪除）
// @Tags        articles
// @Produce     json
// @Security    BearerAuth
// @Param       id path int true "文章 ID" example(1)
// @Success     200 {object} response.Response
// @Failure     400 {object} response.Response
// @Failure     401 {object} response.Response
// @Failure     403 {object} response.Response
// @Router      /articles/{id} [delete]
func (h *ArticleHandler) Delete(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		response.BadRequest(c, "無效的文章 ID")
		return
	}

	userID := c.GetUint("user_id")

	if err := h.articleUsecase.Delete(c.Request.Context(), uint(id), userID); err != nil {
		handleError(c, err)
		return
	}

	response.Success(c, gin.H{"message": "文章已刪除"})
}
