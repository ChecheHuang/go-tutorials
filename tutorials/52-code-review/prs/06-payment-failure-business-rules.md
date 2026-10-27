# PR #6：搶票：付款失敗時把訂單標記為 failed

**作者**：@ivy　**檔案**：`ticket-system/internal/worker/payment_worker.go`　**難度**：⭐⭐

## PR 描述

> 目前付款失敗時訂單會一直停在 `pending`，前端看不出發生什麼事。
> 這個 PR 讓付款失敗（熔斷器開啟、或付款服務回 `Success: false`）時，把訂單改成 `failed` 並透過 WebSocket 通知前端。
>
> - 成功 → `paid`、失敗 → `failed`，狀態一目了然 ✅
> - 已在本機用 Postman 測過：付款失敗的訂單會顯示 failed ✅
>
> 需求單：「搶票流程：每人每場限搶一筆；付款失敗的票要釋出給其他人。」

## Diff

```diff
@@ func (w *PaymentWorker) processOrder(ctx context.Context, workerID int, order *domain.Order) {
 	resp, err := w.breaker.Execute(func() (*payment.PaymentResponse, error) {
 		return w.paymentSvc.ProcessPayment(ctx, &payment.PaymentRequest{
 			OrderID: order.ID,
 			UserID:  order.UserID,
 			Amount:  order.Amount,
 		})
 	})
 
 	if err != nil {
 		// 熔斷器開啟或其他錯誤
 		slog.Error("支付呼叫失敗（熔斷器）", "order_id", order.ID, "error", err)
+		w.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderFailed)
+		w.notifyOrderStatus(order.ID, domain.OrderFailed)
 		return
 	}
 
 	if resp.Success {
 		w.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderPaid)
 		w.notifyOrderStatus(order.ID, domain.OrderPaid)
 		slog.Info("訂單支付成功", "order_id", order.ID, "tx_id", resp.TransactionID)
+	} else {
+		w.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderFailed)
+		w.notifyOrderStatus(order.ID, domain.OrderFailed)
+		slog.Warn("訂單支付失敗", "order_id", order.ID, "message", resp.Message)
 	}
 }
```

（沒有改到、但跟需求有關的程式碼：`ticket-system/internal/usecase/ticket_usecase.go`）

```go
func (u *TicketUsecase) GrabTicket(ctx context.Context, cmd domain.OrderCommand) (*domain.Order, error) {
	...
	// 2. 原子扣庫存（Redis Lua script 或 Memory CAS，不會超賣）
	stockKey := fmt.Sprintf("stock:event:%d", cmd.EventID)
	remaining, err := u.stock.DecrIfSufficient(ctx, stockKey, int64(cmd.Quantity))
	...
	// 3. 建立 pending 訂單
	order := &domain.Order{ ... Status: domain.OrderPending }
	if err := u.orderWrite.Create(ctx, order); err != nil { ... }

	// 4. 發送到 Message Queue
	u.broker.Publish("order.created", order)
	...
}
```

## 你的 review

1. 把需求單的兩條規則逐條對照程式碼：哪一條有做到？哪一條沒有？
2. 訂單變成 `failed` 之後，它當初扣掉的那幾張票在哪裡？
3. 同一個人連點兩下「搶票」會發生什麼事？這個 PR 有沒有責任處理？
4. `UpdateStatus` 的回傳值去哪了？
5. 你會留什麼 comment？要怎麼分「這個 PR 必須改」和「另開 issue」？

<details><summary>參考 review</summary>

### 問題

這個 PR 的程式碼本身沒有錯，問題在**它沒做完需求**，而且讓既有的缺口更容易被觸發：

1. **付款失敗沒有歸還庫存**：`GrabTicket` 已經 `DecrIfSufficient` 扣掉庫存，`failed` 只改了狀態，票**永遠消失**——賣不出去也沒人付錢。需求單寫的是「付款失敗的票要釋出給其他人」。
2. **每人每場限一筆沒有實作**：`GrabTicket` 完全沒檢查使用者是否已有訂單。連點兩下就兩筆訂單、扣兩份庫存；付款失敗又不歸還，等於一個人可以把票全部鎖死。這不在 diff 裡，但是**需求單上同一張單**——review 時要看需求，不是只看 diff。
3. `UpdateStatus` 的 error 被忽略：DB 寫入失敗時，前端收到 `failed` 通知，DB 裡卻還是 `pending`。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 6
```

```
  10 張票；alice 連點兩下搶 2 張，接著兩筆付款都失敗，然後她換卡重搶：
  ❌ 錯誤版： alice 的訂單 2 筆；付款失敗後庫存 6 張；重搶 err=<nil>
  ✅ 修正版： alice 的訂單 1 筆；付款失敗後庫存 10 張；重搶 err=<nil>
```

### 建議修法

收尾邏輯放回 usecase（worker 不該知道「付款失敗要做哪些事」），也就是現在的 `TicketUsecase.CompletePayment`：

```go
func (u *TicketUsecase) CompletePayment(ctx context.Context, order *domain.Order, paid bool) error {
	if paid {
		... // 改 paid、WAL Commit
	}
	if err := u.orderWrite.UpdateStatus(ctx, order.ID, domain.OrderFailed); err != nil {
		return err
	}
	// 票加回庫存
	if _, err := u.stock.IncrBy(ctx, stockKey(order.EventID), int64(order.Quantity)); err != nil {
		return fmt.Errorf("歸還庫存失敗: %w", err)
	}
	// 釋放「每人每場限一筆」的佔位，讓使用者可以重搶
	u.idem.Unmark(userGrabKey(order.EventID, order.UserID))
	...
}
```

`GrabTicket` 則用原子佔位（PR #4 的 `TryMark`）擋連點，再查一次 DB（`HasActiveOrder`）防止重啟後佔位消失：

```go
if !u.idem.TryMark(userGrabKey(cmd.EventID, cmd.UserID), 0) {
	return nil, apperror.Wrap(apperror.ErrConflict, "每人每場限搶一筆，你已經有一筆訂單了")
}
```

### 好的 review comment 範例

> **[blocking]** 需求單第二條「付款失敗的票要釋出給其他人」還沒做到：`GrabTicket` 已經 `DecrIfSufficient` 扣了庫存，這裡只改成 `failed`，票不會回來。10 張票、兩筆各 2 張的訂單付款失敗後，庫存停在 6，那 4 張永遠賣不出去。
>
> 建議把收尾移到 usecase（例如 `CompletePayment(ctx, order, paid)`），失敗時 `IncrBy` 歸還庫存，worker 只負責呼叫。另外 `UpdateStatus` 的 error 被忽略了，寫入失敗時前端會收到錯的狀態。
>
> **[question]** 需求單第一條「每人每場限搶一筆」我在 `GrabTicket` 沒看到實作，連點兩下會產生兩筆訂單。這個要在這個 PR 一起做，還是另開 issue？如果另開，請在 PR 描述註明，避免大家以為整張需求單都完成了。

### 嚴重度

🔴 **Blocking**（庫存不歸還）＋ 🟡 **Question / 另開 issue**（每人限一筆）。

會「另開 issue」的條件：不在這個 PR 宣稱的範圍內、合併這個 PR 不會讓情況變更糟。這裡每人限一筆是 `GrabTicket` 的缺漏，可以討論要不要拆；但庫存不歸還就發生在這個 PR 處理的「付款失敗」路徑上，而且訂單一旦被標成 `failed`，看起來就像「已經處理完」，之後更不會有人回頭找這些票——必須在這裡修。

</details>
