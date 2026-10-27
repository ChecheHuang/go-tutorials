# PR #3：搶票：重啟時從 DB 重算剩餘票數

**作者**：@leo　**檔案**：`ticket-system/cmd/server/main.go`　**難度**：⭐⭐

## PR 描述

> 現在每次重啟都會把庫存重設成 `TotalTickets`，已經賣出去的票又可以再賣一次 😱
> 這個 PR 在啟動時從 DB 算出「已售出」，用 `總票數 - 已售出` 初始化庫存。
>
> - 已售出 = 這場活動所有**沒被取消**的訂單
> - 用 GORM 的 `Count`，一行搞定
> - 本機測過：建 3 筆訂單 → 重啟 → 剩餘 97 張 ✅（總共 100 張）

## Diff

```diff
@@ func seedEvents(ctx context.Context, db *gorm.DB, uc *usecase.TicketUsecase) {
 	db = db.WithContext(ctx)
 	var count int64
 	db.Model(&domain.Event{}).Count(&count)
 	if count > 0 {
 		var events []domain.Event
 		db.Find(&events)
 		for _, e := range events {
-			uc.InitStock(ctx, e.ID, e.TotalTickets)
+			// 重啟時扣掉已售出的票
+			var sold int64
+			db.Model(&domain.Order{}).Where("event_id = ? AND status != ?", e.ID, domain.OrderCancelled).Count(&sold)
+			remaining := e.TotalTickets - int(sold)
+			uc.InitStock(ctx, e.ID, remaining)
 		}
 		return
 	}
```

（相關背景：`ticket-system/internal/domain/order.go`）

```go
const (
	OrderPending   OrderStatus = "pending"   // 待支付
	OrderPaid      OrderStatus = "paid"      // 已支付
	OrderFailed    OrderStatus = "failed"    // 支付失敗
	OrderCancelled OrderStatus = "cancelled" // 已取消
)

type OrderCommand struct {
	EventID  uint   `json:"event_id" binding:"required"`
	UserID   string `json:"user_id" binding:"required"`
	Quantity int    `json:"quantity" binding:"required,min=1,max=4"`
}
```

## 你的 review

1. `Count` 算的是什麼？一筆訂單最多可以買幾張？
2. 四種訂單狀態裡，哪幾種代表「票還在客人手上」？`failed` 的票去哪了？
3. 作者的手動測試為什麼會過？要用什麼資料才能讓 bug 現形？
4. 算錯的方向是「多算剩餘」還是「少算剩餘」？哪一個比較嚴重？
5. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

兩個錯誤疊在一起：

1. **算的是「筆數」不是「張數」**：一筆訂單可以買 1～4 張（`binding:"max=4"`），`Count` 只數有幾筆。
2. **把 `failed` 當成已售出**：付款失敗時 `CompletePayment` 會把票加回庫存，`failed` 訂單手上沒有票。`status != cancelled` 把它也算進去了。

錯誤 1 讓剩餘票數**多算**（→ 超賣），錯誤 2 讓剩餘票數**少算**（→ 少賣）。兩個方向相反，某些資料下會互相抵消，所以更難被手動測試發現。作者的測試資料（3 筆、大概每筆 1 張、沒有 failed）剛好兩個錯誤都不會出現。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 3
```

```
  活動總共 10 張票；訂單：alice 4 張 paid、bob 2 張 pending、carol 3 張 failed、dave 1 張 cancelled
  真正賣出 = 4 + 2 = 6 張 → 應剩 4 張
  ❌ 錯誤版： 重啟後剩餘：7 張（err=<nil>）
  ✅ 修正版： 重啟後剩餘：4 張（err=<nil>）
```

測試資料要**刻意設計**：至少要有一筆數量 > 1、至少要有一筆 `failed`、至少一筆 `cancelled`，才能分別驗證兩條規則。

### 建議修法

```go
// 已售出 = pending + paid 訂單的「張數」總和（cancelled、failed 的票已歸還）
var sold int64
db.Model(&domain.Order{}).
	Where("event_id = ? AND status IN ?", e.ID, []domain.OrderStatus{domain.OrderPending, domain.OrderPaid}).
	Select("COALESCE(SUM(quantity), 0)").Scan(&sold)
```

- 用**白名單**（`IN pending, paid`）而不是黑名單（`!= cancelled`）：之後新增狀態（例如 `refunded`）時，預設不會被誤算成已售出。
- `COALESCE(..., 0)`：沒有任何訂單時 `SUM` 是 `NULL`，直接 `Scan` 進 `int64` 會回 `converting NULL to int64 is unsupported`（實測 glebarez/sqlite + GORM）。
- 順便：`db.Model(...).Count(...)` 的錯誤被忽略了。DB 出錯時 `sold` 是 0，庫存會被重設成全滿——這也該處理（至少記 log 並停止啟動）。

### 好的 review comment 範例

> **[blocking]** 這裡有兩個會讓庫存算錯的地方：
>
> 1. `Count` 算的是訂單筆數，但一筆最多 4 張（`OrderCommand` 的 `max=4`）。alice 買 4 張只會被扣 1。
> 2. `status != cancelled` 會把 `failed` 算成已售出，但付款失敗時票已經歸還了。
>
> 用這組資料可以重現：總數 10；paid 4 張、pending 2 張、failed 3 張、cancelled 1 張。預期剩 4，這個 PR 算出 7 → **重啟後會超賣 3 張**。
>
> 建議改成 `SUM(quantity)` 並用白名單 `status IN (pending, paid)`：（附上修法）。另外 `Count(&sold)` 的 error 沒有檢查，DB 失敗時會把庫存重設成全滿，建議一起處理。

### 嚴重度

🔴 **Blocking**：搶票系統的核心不變式（不超賣）被破壞，而且只在「重啟」時發生——最難在測試環境注意到、最常在正式環境（部署、OOM 重啟）發生。

</details>
