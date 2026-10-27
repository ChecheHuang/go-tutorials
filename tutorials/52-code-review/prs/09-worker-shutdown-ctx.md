# PR #9：付款 Worker：支援 graceful shutdown

**作者**：@zoe　**檔案**：`ticket-system/internal/worker/payment_worker.go`　**難度**：⭐⭐⭐

## PR 描述

> 目前關機時要等付款呼叫自己跑完，`kubectl rollout` 常常等到 30 秒被 SIGKILL。
> 這個 PR 讓付款呼叫吃 Worker 的 `ctx`：收到 SIGTERM → `cancel()` → 進行中的付款呼叫立刻中斷 → Worker 馬上結束。
>
> - `ProcessPayment(context.Background(), ...)` → `ProcessPayment(ctx, ...)`
> - 中斷的付款會回 error，走既有的失敗流程（`CompletePayment(paid=false)`：訂單 failed、票歸還、使用者可以重搶），**不會有卡住的訂單** ✅
> - 本機測試：關機時間從 30 秒降到 0.2 秒 🚀

## Diff

```diff
@@ func (w *PaymentWorker) processOrder(ctx context.Context, workerID int, order *domain.Order) {
 	// 透過 Circuit Breaker 呼叫支付服務
 	resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
-		return w.paymentSvc.ProcessPayment(context.Background(), &payment.PaymentRequest{
+		// 用 worker 的 ctx：關機時可以立刻中斷付款呼叫
+		return w.paymentSvc.ProcessPayment(ctx, &payment.PaymentRequest{
 			OrderID: order.ID,
 			UserID:  order.UserID,
 			Amount:  order.Amount,
 		})
 	})
 
 	paid := err == nil && resp.Success
 	switch {
 	case err != nil:
 		// 熔斷器開啟或其他錯誤
 		slog.Error("支付呼叫失敗（熔斷器）", "order_id", order.ID, "error", err)
 	case resp.Success:
 		slog.Info("訂單支付成功", "order_id", order.ID, "tx_id", resp.TransactionID)
 	default:
 		slog.Warn("訂單支付失敗", "order_id", order.ID, "message", resp.Message)
 	}
 
 	// 收尾：成功 → paid；失敗 → failed + 票歸還庫存 + 使用者可以重搶
 	if err := w.orders.CompletePayment(ctx, order, paid); err != nil {
```

（相關背景：`ticket-system/cmd/server/main.go` 的關機流程）

```go
<-quit
srv.Shutdown(shutdownCtx) // 1. 停止接新請求
cancel()                  // 2. 取消 ctx，通知 worker 停止
app.PaymentWorker.Wait()  // 3. 等 worker 結束
app.Broker.Close()        // 4. 關閉 broker
```

## 你的 review

1. 付款呼叫因為 `ctx` 被取消而回 error 時，**付款閘道那一端**可能發生了什麼事？
2. 「我們不等了」和「付款失敗」是同一件事嗎？把它當成付款失敗，會觸發哪些動作？
3. 這個 error 也會經過 `breaker.Execute`——熔斷器會怎麼記這一筆？
4. `CompletePayment(ctx, ...)` 拿到的是同一個已經被取消的 `ctx`。去讀 `CompletePayment` 的開頭：收尾本身會不會因此失敗？這讓問題 2 的後果變輕還是變重？
5. 這個 repo 已經有什麼機制可以處理「關機時做到一半的訂單」？（提示：第 40 課、`RecoverFromWAL`）
6. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

**「放棄等待」不等於「付款失敗」。** `ctx` 被取消時，請求可能已經送到付款閘道、而且扣款成功了，只是我們沒等到回應。這個 PR 把它一律當成失敗：

1. 訂單被標成 `failed`、**票加回庫存、使用者可以重搶**——票可能再賣給別人，而原本的客人已經被扣款（重複售出 + 需要人工退款）。
2. 熔斷器把「我們自己關機」記成「付款服務失敗」：關機時 3 個 worker 同時中斷，加上其他錯誤，很容易湊到 `ConsecutiveFailures >= 5`。（下次啟動是新的熔斷器所以影響有限，但滾動更新時新舊 Pod 並存，觀察指標會被誤導。）
3. `CompletePayment(ctx, ...)` 拿到的是已取消的 `ctx`，但收尾不會因此做一半：`CompletePayment` 一開頭就用 `context.WithTimeout(context.WithoutCancel(ctx), completeTimeout)` 切斷取消訊號，改訂單狀態、Redis `IncrBy` 都會照常完成。這是對的設計（結果已確定的收尾不該被關機打斷），但也代表第 1 點的「訂單 failed、票歸還、可以重搶」**一定會完整執行**——錯誤的判斷被可靠地寫進了 DB。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 9
```

```
  付款閘道要 50ms，第 10ms 時收到 SIGTERM：
  ❌ 錯誤版： 訂單狀態 → failed（還把票加回庫存、讓使用者重搶）
  ✅ 修正版： 訂單狀態 → pending（不知道付成功沒，交給下次啟動的 WAL 恢復處理）
```

在原專案寫成測試：用一個「延遲 1 秒、但會記錄自己有沒有被呼叫」的假付款服務，啟動 worker 後 10ms 就 `cancel()`，斷言訂單狀態仍是 `pending`、庫存沒有被加回。

### 建議修法

在判斷結果之前，先區分「是我們取消的」還是「付款真的失敗」：

```go
resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
	return w.paymentSvc.ProcessPayment(ctx, &payment.PaymentRequest{...})
})

if ctx.Err() != nil {
	// 正在關機：不知道這筆到底付成功沒，保持 pending，
	// 下次啟動時由 WAL 恢復流程取消並歸還庫存
	slog.Warn("關機中斷付款，交給下次啟動的 WAL 恢復處理", "order_id", order.ID)
	return
}
```

進一步的改善（可以另開 issue）：

- 熔斷器用 gobreaker v2 的 `IsExcluded: func(err error) bool { return errors.Is(err, context.Canceled) }`，讓取消不計入失敗。
- WAL 恢復目前是「取消 pending 訂單」；更好的做法是先用訂單 ID 向付款閘道**查詢**這筆有沒有付成功（需要閘道支援 idempotency key / 查詢 API），付了就補成 `paid`。
- 或反過來：關機時給進行中的付款一個寬限期（例如 `context.WithoutCancel(ctx)` 再加 5 秒逾時），大部分付款能正常完成，比中斷更好。

### 好的 review comment 範例

> **[blocking]** `ctx` 被取消時 `ProcessPayment` 回 error，但閘道那邊可能已經扣款成功——我們只是沒等到回應。這裡會把它當成付款失敗：訂單 `failed`、票歸還、使用者可以重搶，結果是**客人被扣款、票卻賣給別人**。
>
> 重現：假付款服務延遲 50ms，第 10ms `cancel()`，訂單會變成 `failed` 且庫存 +N（我附了一個測試在下面）。
>
> 建議在判斷結果前加 `if ctx.Err() != nil { return }`，讓訂單保持 `pending`，交給下次啟動的 `RecoverFromWAL()` 處理（它本來就是為「做到一半的訂單」設計的）。
>
> **[non-blocking]** 熔斷器會把關機的取消記成失敗，可以用 `Settings.IsExcluded` 排除 `context.Canceled`，可以另開 issue。

### 嚴重度

🔴 **Blocking**：金流正確性。這個 PR 宣稱「不會有卡住的訂單」，但「卡住（pending）」在這裡其實是**正確**的狀態——不確定的時候，不要假裝確定。

</details>
