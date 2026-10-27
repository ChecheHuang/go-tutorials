# PR #4：付款 Worker：加上冪等檢查，避免 MQ 重送造成重複扣款

**作者**：@nina　**檔案**：`ticket-system/internal/worker/payment_worker.go`　**難度**：⭐⭐⭐

## PR 描述

> MQ 是 at-least-once，同一筆訂單的訊息可能被投遞兩次，客人會被扣兩次錢。
> 我們已經有 `internal/idempotency`，照著 `cmd/server/main.go` 裡的整合說明接上去：
>
> ```go
> if idempStore.Check(orderKey) { return } // 已處理過，跳過
> processPayment(order)
> idempStore.MarkWithTTL(orderKey, 5*time.Minute)
> ```
>
> - `Store` 底層是 `sync.Map`，執行緒安全 ✅
> - 新增單元測試：同一筆訂單送兩次，第二次會被跳過 ✅

## Diff

```diff
@@ type PaymentWorker struct {
 	broker      *mq.Broker
 	orderWrite  domain.OrderWriteRepository
+	idem        *idempotency.Store
 	paymentSvc  payment.PaymentServiceClient
@@ func (w *PaymentWorker) processOrder(ctx context.Context, workerID int, order *domain.Order) {
 	ctx, span := w.tracer.Start(ctx, "worker.processPayment")
 	defer span.End()
 
+	// 冪等性：已經處理過的訂單直接跳過
+	paymentKey := fmt.Sprintf("payment:order:%d", order.ID)
+	if w.idem.Check(paymentKey) {
+		slog.Warn("重複的付款訊息，略過", "worker_id", workerID, "order_id", order.ID)
+		return
+	}
+
 	slog.Info("處理訂單", "worker_id", workerID, "order_id", order.ID)
 
 	// 透過 Circuit Breaker 呼叫支付服務
 	resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
 		return w.paymentSvc.ProcessPayment(ctx, &payment.PaymentRequest{
 			OrderID: order.ID,
 			UserID:  order.UserID,
 			Amount:  order.Amount,
 		})
 	})
+	w.idem.MarkWithTTL(paymentKey, 10*time.Minute)
 
 	if err != nil {
```

```diff
+func TestProcessOrder_SkipsDuplicate(t *testing.T) {
+	w, pay := newTestWorker(t)
+	order := &domain.Order{ID: 42, UserID: "alice", Amount: 100}
+
+	w.processOrder(context.Background(), 1, order)
+	w.processOrder(context.Background(), 1, order)
+
+	assert.Equal(t, 1, pay.calls) // 只扣一次 ✅
+}
```

（相關背景：`Start` 開了 3 個 worker goroutine，從同一個 channel 消費。）

## 你的 review

1. `Check` 和 `MarkWithTTL` 之間隔了什麼？大概多久？（提示：`ticket-system/internal/di/providers.go` 裡付款服務的延遲）
2. 3 個 worker 同時拿到同一筆訂單的兩則訊息時，時間軸會長怎樣？
3. 作者的測試為什麼會過？要怎麼寫才測得出問題？
4. `sync.Map` 是執行緒安全的，為什麼還會出錯？`go test -race` 抓得到嗎？
5. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

經典的 **check-then-act 競態**。`Check` 和 `MarkWithTTL` 是兩個獨立的原子操作，中間夾了一整個付款呼叫（模擬延遲 100ms）：

```
worker 1：Check(42) = false ──── 呼叫付款（100ms）──── MarkWithTTL(42)
worker 2：     Check(42) = false ──── 呼叫付款（100ms）──── MarkWithTTL(42)
                                     ↑ 兩個都通過了檢查 → 扣款兩次
```

`sync.Map` 保證的是「每個操作本身」不會壞掉，**不保證兩個操作之間不會被插隊**。這不是 data race（沒有同時讀寫同一塊記憶體），所以 `go test -race` 也抓不到——這是**邏輯上的競態**。

作者的測試是**依序**呼叫兩次，第二次一定看得到第一次的標記，永遠是綠燈。

另外一個小問題：付款失敗（`err != nil`）時也會 `MarkWithTTL`，這筆訂單 10 分鐘內就算重送也不會再嘗試付款了——這要跟產品確認是否是期望行為。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 4
```

```
  同一筆訂單的付款訊息被投遞 5 次、5 個 worker 同時處理：
  ❌ 錯誤版： 實際扣款 5 次
  ✅ 修正版： 實際扣款 1 次
```

測試要讓多個 goroutine **同時起跑**：

```go
func TestProcessOrder_ConcurrentDuplicates(t *testing.T) {
	w, pay := newTestWorker(t)
	order := &domain.Order{ID: 42}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() {
			<-start // 全部卡在起跑線
			w.processOrder(context.Background(), i, order)
		})
	}
	close(start) // 一起放行
	wg.Wait()
	assert.Equal(t, int32(1), pay.calls.Load())
}
```

### 建議修法

把「檢查 + 標記」合成**一個**原子操作，先佔位再做事（這就是後來 `idempotency.Store.TryMark` 的實作）：

```go
// store.go
func (s *Store) TryMark(key string, ttl time.Duration) bool {
	e := &entry{markedAt: time.Now()}
	...
	actual, loaded := s.processed.LoadOrStore(key, e) // 只有第一個人 loaded == false
	...
}

// payment_worker.go
if !w.idem.TryMark(paymentKey, 10*time.Minute) {
	slog.Warn("重複的付款訊息，略過", ...)
	return
}
// 接著才呼叫付款
```

多台機器時，同樣的原子操作要放到共享儲存：Redis `SET key 1 NX PX ttl`，或 DB 的 unique constraint。

### 好的 review comment 範例

> **[blocking]** `Check` 和 `MarkWithTTL` 之間隔了一次付款呼叫（目前模擬 100ms），3 個 worker 同時拿到同一筆訂單的重複訊息時，兩個都會 `Check` 到 false，然後都去扣款。`sync.Map` 只保證單一操作安全，不保證「先查再寫」之間不被插隊，所以 `-race` 也不會報。
>
> 我寫了一個讓 5 個 goroutine 同時起跑的測試（附在下面），這個 PR 會扣款 5 次。現有的 `TestProcessOrder_SkipsDuplicate` 是依序呼叫，測不到這個情境。
>
> 建議在 `Store` 加一個用 `LoadOrStore` 實作的 `TryMark(key, ttl) bool`，**先佔位再付款**。另外想確認：付款失敗時也標記，是希望 10 分鐘內不再重試嗎？

### 嚴重度

🔴 **Blocking**：重複扣款是會上新聞的那種 bug。而且這個 PR 宣稱要解決的正是這個問題，合併之後大家會以為已經安全了。

</details>
