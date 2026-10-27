package handler

// 教學對應：第 12 課（Gin 路由群組）、第 17 課（中介層）

import (
	"net/http/pprof"

	"blog-api/internal/middleware"
	"blog-api/pkg/config"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// SetupRouter 設定所有路由與中介層
func SetupRouter(
	cfg *config.Config,
	userHandler *UserHandler,
	articleHandler *ArticleHandler,
	commentHandler *CommentHandler,
	healthHandler *HealthHandler,
) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)

	// TS: const app = express()。差別：gin.New() 是「空白」引擎，不像 gin.Default() 會自帶 Logger/Recovery，所以下面自己掛。
	r := gin.New()

	// 全域中介層
	// TS: app.use(metrics); app.use(logger); ...。差別：Gin 的 middleware 也是依註冊順序執行，但用 c.Next()/c.Abort() 控制流程，而不是 next()/不呼叫 next。
	r.Use(middleware.Metrics())                       // Prometheus 指標（放在最前面才能測量所有請求）
	r.Use(middleware.Logger())                        // 結構化日誌
	r.Use(middleware.Recovery())                      // Panic 恢復
	r.Use(middleware.DefaultBodyLimit())              // 請求 body 限制 1MB（防 OOM）
	r.Use(middleware.CORS(cfg.Server.AllowedOrigins)) // 跨域設定（白名單由 config 控制）

	// 系統端點
	r.GET("/healthz", healthHandler.Healthz)
	r.GET("/readyz", healthHandler.Readyz)
	r.GET("/metrics", gin.WrapH(promhttp.Handler()))

	// pprof 效能分析端點（僅 debug 模式啟用）
	if cfg.Server.Mode == "debug" {
		pprofGroup := r.Group("/debug/pprof")
		{
			pprofGroup.GET("/", gin.WrapF(pprof.Index))
			pprofGroup.GET("/cmdline", gin.WrapF(pprof.Cmdline))
			pprofGroup.GET("/profile", gin.WrapF(pprof.Profile))
			pprofGroup.GET("/symbol", gin.WrapF(pprof.Symbol))
			pprofGroup.GET("/trace", gin.WrapF(pprof.Trace))
			pprofGroup.GET("/allocs", gin.WrapH(pprof.Handler("allocs")))
			pprofGroup.GET("/block", gin.WrapH(pprof.Handler("block")))
			pprofGroup.GET("/goroutine", gin.WrapH(pprof.Handler("goroutine")))
			pprofGroup.GET("/heap", gin.WrapH(pprof.Handler("heap")))
			pprofGroup.GET("/mutex", gin.WrapH(pprof.Handler("mutex")))
			pprofGroup.GET("/threadcreate", gin.WrapH(pprof.Handler("threadcreate")))
		}
	}

	// Swagger API 文件
	// TS: swagger-jsdoc 讀 JSDoc 產生 spec + swagger-ui-express 掛頁面。差別：swaggo 是 `swag init` 事先產生 docs/ 套件（編譯期），不是執行期掃描註解。
	r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))

	// API v1 路由群組
	// TS: const v1 = express.Router(); app.use("/api/v1", v1)。差別：Group 回傳的子路由直接共用前綴；下面的 { } 只是視覺分組的區塊，不影響語意。
	v1 := r.Group("/api/v1")
	{
		auth := v1.Group("/auth")
		{
			auth.POST("/register", userHandler.Register)
			auth.POST("/login", userHandler.Login)
		}

		// TS: router.post("/articles", requireAuth, createArticle)，或 NestJS 的 @UseGuards(JwtAuthGuard)。差別：這裡把 JWT middleware 掛在整個群組上，群組內每條路由都自動受保護。
		authenticated := v1.Group("")
		authenticated.Use(middleware.JWTAuth(cfg))
		{
			authenticated.GET("/auth/profile", userHandler.GetProfile)

			authenticated.POST("/articles", articleHandler.Create)
			authenticated.PUT("/articles/:id", articleHandler.Update)
			authenticated.DELETE("/articles/:id", articleHandler.Delete)

			authenticated.POST("/articles/:id/comments", commentHandler.Create)
			authenticated.PUT("/comments/:id", commentHandler.Update)
			authenticated.DELETE("/comments/:id", commentHandler.Delete)
		}

		v1.GET("/articles", articleHandler.GetAll)
		v1.GET("/articles/:id", articleHandler.GetByID)
		v1.GET("/articles/:id/comments", commentHandler.GetByArticleID)
	}

	return r
}
