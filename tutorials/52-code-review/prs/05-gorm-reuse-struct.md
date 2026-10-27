# PR #5：測試：驗證 WAL 恢復後的訂單狀態

**作者**：@tom　**檔案**：`ticket-system/internal/usecase/ticket_usecase_test.go`　**難度**：⭐⭐

## PR 描述

> 補上 `RecoverFromWAL` 的整合測試：erin 付款完成、frank 搶到票但還沒付款就「崩潰」，重啟後 frank 的訂單應該被取消、erin 的不受影響。
>
> - 用同一個 `domain.Order` 變數查兩筆訂單，省得宣告一堆變數
> - ⚠️ 本機跑起來第二個 `First` 回 `record not found`，我猜是 SQLite 在 WAL 恢復後還沒 commit？先加了 `t.Skip`，之後再查

## Diff

```diff
+func TestRecoverFromWAL_CancelsUnfinishedOrders(t *testing.T) {
+	env := newTestEnv(t, 10)
+	ctx := context.Background()
+
+	// erin 付款完成；frank 搶到票但付款還沒處理就「崩潰」了
+	paid, err := env.grab("erin", 2)
+	require.NoError(t, err)
+	require.NoError(t, env.uc.CompletePayment(ctx, paid, true))
+	stuck, err := env.grab("frank", 3)
+	require.NoError(t, err)
+
+	// 模擬重啟：重新開 WAL 檔、建新的 usecase
+	restarted := env.newUsecase(t)
+	require.NoError(t, restarted.RecoverFromWAL(ctx))
+
+	var o domain.Order
+	require.NoError(t, env.db.First(&o, stuck.ID).Error)
+	assert.Equal(t, domain.OrderCancelled, o.Status, "崩潰前卡住的訂單應被取消")
+
+	if err := env.db.First(&o, paid.ID).Error; err != nil {
+		t.Skip("TODO: SQLite 好像還沒 commit，之後再查", err)
+	}
+	assert.Equal(t, domain.OrderPaid, o.Status, "已完成的訂單不受影響")
+}
```

## 你的 review

1. 第二次 `db.First(&o, paid.ID)` 時，`o.ID` 是多少？GORM 會怎麼用它？
2. 作者的猜測（SQLite 沒 commit）合理嗎？你要怎麼**證明**真正的原因？
3. `t.Skip` 讓這個測試變成什麼狀態？CI 會發現嗎？
4. 除了這行，這個測試還有沒有沒驗到的東西？
5. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

GORM 的 `First(&o, id)` 是「把結果填進你傳進來的 struct」，而且會把 struct 上**已經有值的主鍵當成查詢條件**。第一次查完，`o.ID == stuck.ID`；第二次查 `paid.ID` 時，SQL 變成：

```sql
SELECT * FROM `orders` WHERE `orders`.`id` = ? AND `orders`.`id` = ? ORDER BY `orders`.`id` LIMIT 1
-- 參數：[paid.ID, stuck.ID]  → 一個 id 不可能同時等於兩個值 → record not found
```

跟 SQLite、transaction、WAL 都沒有關係。

更大的問題是 `t.Skip`：測試不會失敗，CI 一片綠，**「已完成的訂單不受影響」這條規則實際上沒有被驗證**——比沒有測試更危險，因為大家以為有。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 5
```

```
  ❌ 錯誤版： 訂單 1="paid"、訂單 2=""，err=record not found
  ✅ 修正版： 訂單 1="paid"、訂單 2="pending"，err=<nil>
  → GORM 實際產生的 SQL：SELECT * FROM `cr_orders` WHERE `cr_orders`.`id` = ? AND `cr_orders`.`id` = ? ORDER BY `cr_orders`.`id` LIMIT 1（參數 [2 1]）
```

證明方式：用 `db.Debug().First(&o, paid.ID)` 或 `db.Session(&gorm.Session{DryRun: true})` 把 SQL 印出來，一眼就看到兩個 `id = ?`。

### 建議修法

每次查詢用新的變數（或在查詢前把 `o` 歸零：`o = domain.Order{}`）：

```go
var stuckAfter, paidAfter domain.Order
require.NoError(t, env.db.First(&stuckAfter, stuck.ID).Error)
assert.Equal(t, domain.OrderCancelled, stuckAfter.Status, "崩潰前卡住的訂單應被取消")
require.NoError(t, env.db.First(&paidAfter, paid.ID).Error)
assert.Equal(t, domain.OrderPaid, paidAfter.Status, "已完成的訂單不受影響")
```

順便建議補上兩個斷言：

- 再呼叫一次 `RecoverFromWAL()` 不會重複處理（冪等）
- 重啟後記憶體佔位消失了，但 erin 再搶仍然要回 `ErrConflict`（靠 DB 的 `HasActiveOrder`）

### 好的 review comment 範例

> **[blocking]** `record not found` 不是 SQLite 沒 commit，是 GORM 的行為：`First(&o, id)` 會把 `o` 上已經有值的主鍵也當成條件。第一次查完 `o.ID = stuck.ID`，第二次的 SQL 變成 `WHERE id = paid.ID AND id = stuck.ID`。可以用 `env.db.Debug().First(&o, paid.ID)` 看到實際 SQL。
>
> 改成每次查詢用新的變數就好（`var stuckAfter, paidAfter domain.Order`）。
>
> 另外請拿掉 `t.Skip`：現在這個測試在 CI 永遠是綠的，但「已付款訂單不受影響」其實沒有被驗證到。測試失敗應該讓它紅，而不是跳過。

### 嚴重度

🟠 **Blocking（測試品質）**：正式程式碼沒有 bug，但這個 PR 的目的就是驗證恢復流程，`t.Skip` 讓它形同沒有。順手教一下 GORM 的這個行為，團隊其他人下次就不會再踩。

</details>
