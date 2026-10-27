# 搶票系統：對照 TypeScript / Node.js

> 🧸 想先用故事直覺理解整個專案？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

這份文件給**寫過 Node.js / TypeScript 後端**的人：把搶票系統的每個機制，對到你在 Node 生態裡會用的工具，並指出**真正不一樣的地方**。

> ⚠️ 先講清楚本專案的架構：搶票主流程用到 WAL（`internal/wal/`）、Saga（`internal/saga/`）、Idempotency（`internal/idempotency/`）——`GrabTicket` 先寫 WAL、再用 Saga 編排；`PaymentWorker` 用冪等檢查擋重複訊息；付款結果由 `CompletePayment` 收尾。MQ 是用 Go channel 做的 **in-memory** 版本，不是 Kafka / Redis。

---

## 對照 TypeScript

| 關注點 | Node / TypeScript 常見做法 | 本專案（Go） |
|------|-----------|-----|
| HTTP 入口 | Express / Fastify / NestJS | Gin（`cmd/server/main.go`） |
| 併發模型 | 單執行緒 event loop，`async/await` 交錯執行；要多核心得開 cluster / worker_threads | 每個請求、每個 worker 都是 goroutine，**真的平行**跑在多核心上 |
| 依賴注入 | NestJS DI / InversifyJS / tsyringe：**執行期**容器 + 裝飾器 metadata | **Wire**：`wire.go` 宣告 → **產生** `wire_gen.go`（普通 Go 程式碼），執行期沒有容器 |
| 防超賣 | ioredis `defineCommand` / `eval` 跑 Lua；或 Redlock 先拿分散式鎖再讀寫 | go-redis `redis.NewScript` 跑 Lua（`pkg/stockstore/redis.go`），**不用鎖**：檢查＋扣減在 Redis 內一次完成 |
| 記憶體版庫存 | 單一 process 內 `let stock = 100; stock -= n` 就是安全的（單執行緒） | `atomic.Int64` + CAS 迴圈（`pkg/stockstore/memory.go`），因為多 goroutine 會同時改 |
| Message Queue | 同 process：`EventEmitter`；跨 process：**BullMQ**（Redis）、**kafkajs**、amqplib | `internal/mq/broker.go`：channel 實作的 pub/sub。待付款訂單用 `TryPublish`，佇列滿了回錯誤、Saga 補償並回 503；通知類訊息用 `Publish`，滿了就丟；process 掛了就沒 |
| Worker | BullMQ `new Worker(queue, fn, { concurrency })` | `PaymentWorker.Start` 開 N 個 goroutine `for { select { ... } }` |
| 熔斷器 | **opossum** `new CircuitBreaker(fn, opts).fire()` | **gobreaker v2** `breaker.Execute(func() (T, error))`，泛型版 |
| gRPC | **@grpc/grpc-js** + `@grpc/proto-loader` 讀 `.proto` | grpc-go；本專案**手寫** `ServiceDesc` + JSON codec 代替 protoc 產生的程式碼 |
| WebSocket | **ws**（`wss.clients` 迴圈 `send`）/ **socket.io**（`io.emit`、rooms） | gorilla/websocket + 自寫 `Hub`（`internal/ws/hub.go`），只有全體廣播、沒有 room |
| 冪等性 | `Idempotency-Key` header middleware + Redis `SET key NX PX ttl` | `sync.Map` 記憶體版 `Store`，`TryMark` 用 `LoadOrStore` 原子佔位：付款 Worker 擋 MQ 重複投遞、`GrabTicket` 做「每人每場限一筆」 |
| Saga | 自己寫 orchestrator，或 **Temporal** TS SDK workflow（持久化、可重試） | `internal/saga/saga.go`：同步、單 process 的編排器；`GrabTicket` 的「扣庫存 → 建訂單 → 送付款佇列」失敗時反向 `Compensate` |
| WAL | 少有現成套件；常見是 `fs.appendFile` + `fsync` 寫日誌，或 DB Outbox 表 | `internal/wal/wal.go`：JSON Lines 檔案，每次寫入 `fsync`；啟動時 `RecoverFromWAL(ctx)` 取消崩潰前的 pending 訂單 |
| CQRS | 兩個 service / 兩組 Prisma 查詢 | `OrderWriteRepository` 與 `OrderReadRepository` 兩個介面（`internal/domain/order.go`） |
| 取消 / 逾時 | `AbortController` / `AbortSignal` | `context.Context`（慣例是第一個參數），`cancel()` 通知所有 goroutine |
| 等背景工作結束 | `await worker.close()`、`await Promise.all(tasks)` | `sync.WaitGroup`：`Add` / `Done` / `Wait` |
| 追蹤 | `@opentelemetry/sdk-node` + auto-instrumentation | `go.opentelemetry.io/otel`，在 usecase / worker 手動 `tracer.Start` 開 span |
| 測 race condition | 單執行緒很少需要；跨 process 靠整合測試 | `go test -race` 內建 race detector |

### 同一件事兩種寫法：付款 Worker（佇列 → 冪等檢查 → 熔斷器 → 收尾 → 推播 → 優雅關閉）

```ts
// TS：BullMQ + opossum + socket.io
import { Worker } from "bullmq";
import CircuitBreaker from "opossum";

const breaker = new CircuitBreaker(
  (req: PaymentRequest) => paymentClient.processPayment(req), // @grpc/grpc-js client（promisified）
  { timeout: 3000, errorThresholdPercentage: 50, resetTimeout: 10_000 },
);

const worker = new Worker<Order>(
  "order.created",
  async (job) => {
    const order = job.data;                 // 型別只是宣告，執行期不檢查
    // 冪等：同一筆訂單只處理一次（Redis SET NX）
    const first = await redis.set(`payment:order:${order.id}`, "1", "PX", 600_000, "NX");
    if (!first) return;
    let paid = false;
    try {
      const resp = await breaker.fire({ orderId: order.id, userId: order.userId, amount: order.amount });
      paid = resp.success;
    } catch {
      paid = false;
    }
    await orders.completePayment(order, paid); // paid / failed；失敗時歸還庫存
    io.emit("message", { type: "order.status", order_id: order.id, status: paid ? "paid" : "failed" });
  },
  { connection: redis, concurrency: 3 },   // 一個 event loop 上同時跑 3 個 job
);

process.on("SIGTERM", async () => {
  await server.close();
  await worker.close();                    // 等進行中的 job 結束
});
```

```go
// Go：節錄並簡化自 internal/worker/payment_worker.go 與 cmd/server/main.go
func (w *PaymentWorker) Start(ctx context.Context) {
	orders := w.broker.Subscribe("order.created") // <-chan Message
	for i := 0; i < w.workerCount; i++ {          // 真的開 3 個 goroutine
		w.wg.Add(1)
		go func(id int) {
			defer w.wg.Done()
			for {
				select { // 同時等「取消」和「新訊息」
				case <-ctx.Done():
					return
				case msg, ok := <-orders:
					if !ok { // broker 已關閉
						return
					}
					order, ok := msg.Payload.(*domain.Order) // 執行期真的檢查型別
					if !ok {
						continue
					}
					w.processOrder(ctx, id, order)
				}
			}
		}(i)
	}
}

func (w *PaymentWorker) processOrder(ctx context.Context, workerID int, order *domain.Order) {
	// 冪等：TryMark 原子地「檢查 + 標記」，重複投遞的訊息直接跳過
	if !w.idem.TryMark(fmt.Sprintf("payment:order:%d", order.ID), 10*time.Minute) {
		return
	}
	resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
		return w.paymentSvc.ProcessPayment(ctx, &payment.PaymentRequest{
			OrderID: order.ID, UserID: order.UserID, Amount: order.Amount,
		})
	})
	if ctx.Err() != nil { // 關機中斷：保持 pending，下次啟動由 WAL 恢復處理
		return
	}
	paid := err == nil && resp.Success
	w.orders.CompletePayment(ctx, order, paid) // paid → WAL Commit；failed → 歸還庫存 + WAL Fail
	// ...再用 notifyOrderStatus 推播結果（簡化）
}

// main.go 的關閉順序
srv.Shutdown(shutdownCtx) // 1. 停收新請求
cancel()                  // 2. 通知 worker 停止（ctx.Done() 會收到）
app.PaymentWorker.Wait()  // 3. 等 goroutine 全部結束（WaitGroup 歸零）
app.Broker.Close()        // 4. 最後才關 channel，避免 send on closed channel
```

**心智轉換**：

- **「併發」在 Go 是真的平行**。Node 的 `concurrency: 3` 是同一條 event loop 上交錯跑；Go 的 3 個 goroutine 可能同時在 3 顆核心上執行。所以 Node 裡隨手用的 `Map`、`let count`，到 Go 都要換成 `sync.Map`、`sync.Mutex`、`atomic`——並且養成跑 `go test -race` 的習慣。
- **這裡的 MQ 不是 BullMQ**。BullMQ / Kafka 把訊息存在外部、有 ack 與重試；本專案的 broker 是 process 內的 channel，重啟就沒；佇列滿時待付款訂單會在入口被回絕（503），不會收下再弄丟。重啟後佇列裡沒處理的訂單，由 WAL 恢復流程取消、歸還庫存。換成真的 MQ（at-least-once）後會出現重複投遞，Worker 裡的 `TryMark` 冪等檢查就是為此準備的。
- **防超賣靠的是原子操作，不是鎖**。TS 開發者遇到搶購常直覺想到 Redlock；本專案用一段 Lua script 讓「檢查＋扣減」在 Redis 內原子完成，不需要拿鎖、也沒有鎖過期的問題。
- **取消與生命週期是顯式的**。`context.Context` 就像到處傳的 `AbortSignal`，`sync.WaitGroup` 就像你自己維護的 `Promise.all`；Go 不會替你追蹤背景 goroutine，關閉順序（停收 → 取消 → 等待 → 關 channel）要自己寫對。
