package handler

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	"ticket-system/internal/ws"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	pongWait       = 60 * time.Second  // 超過這麼久沒收到客戶端任何訊息（含 Pong）就斷線
	pingPeriod     = pongWait * 9 / 10 // 送 Ping 的間隔，必須小於 pongWait
	writeWait      = 10 * time.Second  // 單次寫入的逾時
	maxMessageSize = 512               // 客戶端只會送小訊息，限制大小避免被塞爆記憶體
)

type WSHandler struct {
	hub      *ws.Hub
	upgrader websocket.Upgrader
}

func NewWSHandler(hub *ws.Hub, allowedOrigins []string) *WSHandler {
	return &WSHandler{
		hub: hub,
		upgrader: websocket.Upgrader{
			CheckOrigin: newOriginChecker(allowedOrigins),
		},
	}
}

// newOriginChecker 根據白名單建立 Origin 檢查函式
// 白名單為空或包含 "*" 時允許所有來源（僅限開發環境使用）
func newOriginChecker(allowedOrigins []string) func(r *http.Request) bool {
	allowAll := len(allowedOrigins) == 0 || slices.Contains(allowedOrigins, "*")

	return func(r *http.Request) bool {
		if allowAll {
			return true
		}
		origin := r.Header.Get("Origin")
		return slices.Contains(allowedOrigins, origin)
	}
}

// HandleWebSocket 處理 WebSocket 連線
// GET /ws
func (h *WSHandler) HandleWebSocket(c *gin.Context) {
	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		slog.Error("WebSocket 升級失敗", "error", err)
		return
	}

	h.hub.Register(conn)

	// 心跳：客戶端如果直接斷電或網路斷掉，TCP 不一定會通知我們，
	// 沒有讀取逾時的話這個 goroutine 和連線會永遠卡著（第 47 課 goroutine 洩漏）。
	// 做法：每 pingPeriod 送一次 Ping，瀏覽器會自動回 Pong；超過 pongWait 沒收到任何東西就斷線。
	conn.SetReadLimit(maxMessageSize)
	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	done := make(chan struct{})

	// Ping 迴圈：WriteControl 可以跟 Hub 的 Broadcast 同時呼叫（gorilla/websocket 允許）
	go func() {
		ticker := time.NewTicker(pingPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
					return
				}
			}
		}
	}()

	// 讀取迴圈（保持連線，偵測斷線；逾時也會讓 ReadMessage 回傳錯誤）
	go func() {
		defer close(done)
		defer h.hub.Unregister(conn)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
	}()
}
