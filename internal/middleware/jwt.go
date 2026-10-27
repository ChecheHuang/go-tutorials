// Package middleware 提供 Gin 中介層
// 中介層在請求到達 handler 之前執行，用於處理認證、日誌、跨域等通用邏輯
// 教學對應：第 17 課（中介層）、第 18 課（JWT 認證）
package middleware

import (
	"strings"

	"blog-api/pkg/config"
	"blog-api/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// JWTAuth 回傳 JWT 認證中介層
// 從 Authorization header 中取得 Bearer Token 並驗證
// TS: const requireAuth = (secret: string): RequestHandler => (req, res, next) => { ... }。差別：同樣是「回傳 middleware 的工廠函式」（閉包），只是型別叫 gin.HandlerFunc。
func JWTAuth(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 從 Header 取得 Authorization 值
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			// TS: return res.status(401).json({...})（不呼叫 next()）。差別：Gin 必須明確 c.Abort()，光是寫了回應、沒 Abort，後面的 handler 還是會跑。
			response.Unauthorized(c, "缺少認證 Token")
			c.Abort() // 中止後續的 handler 執行
			return
		}

		// 檢查 Bearer Token 格式：「Bearer <token>」
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" {
			response.Unauthorized(c, "Token 格式錯誤，請使用 Bearer <token>")
			c.Abort()
			return
		}

		tokenString := parts[1]

		// 解析並驗證 JWT Token
		// TS: jwt.verify(token, secret, { algorithms: ["HS256"] })（jsonwebtoken）。差別：golang-jwt 讓你在 keyFunc 裡自己檢查演算法；jsonwebtoken 是用 algorithms 選項白名單。
		token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
			// 確認簽名演算法是 HMAC（防止演算法替換攻擊）
			if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, jwt.ErrSignatureInvalid
			}
			return []byte(cfg.JWT.Secret), nil
		})

		if err != nil || !token.Valid {
			response.Unauthorized(c, "Token 無效或已過期")
			c.Abort()
			return
		}

		// 從 Token 中提取使用者 ID，並存入 Gin Context
		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			response.Unauthorized(c, "Token 解析失敗")
			c.Abort()
			return
		}

		// JWT 中的數字預設會被解析為 float64，必須做安全的型別斷言
		// TS: const userId = (payload as { user_id: number }).user_id。差別：TS 的 as 不檢查；Go 的 .(float64) 執行期真的檢查，用 ok 接住就不會 panic。
		userIDFloat, ok := claims["user_id"].(float64)
		if !ok {
			response.Unauthorized(c, "Token 中缺少有效的 user_id")
			c.Abort()
			return
		}
		// TS: req.user = { id: userId }; next()。差別：Gin 沒有可擴充的 req 型別，改用 c.Set 存進 context 的 key-value；c.Next() 會「同步」跑完後面的 handler 再回到這裡。
		c.Set("user_id", uint(userIDFloat)) // 將 user_id 存入 context，供後續 handler 使用

		c.Next() // 繼續執行下一個 handler
	}
}
