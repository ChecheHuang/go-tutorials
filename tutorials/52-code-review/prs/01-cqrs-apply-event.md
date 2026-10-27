# PR #1：CQRS：把事件記錄集中到 applyEvent，少寫一行 append

**作者**：@kevin　**檔案**：`tutorials/33-cqrs/main.go`　**難度**：⭐⭐

## PR 描述

> `raise()` 只是 `applyEvent()` 再加一行 `append`，兩個函式幾乎一樣，新人常常搞不清楚該呼叫哪個。
> 這個 PR 把 `raise()` 合併進 `applyEvent()`：**所有狀態變更都經過同一個入口**，事件一定會被記錄，不會有人忘記 append。
>
> - 刪掉 `raise()`，三個業務方法改呼叫 `applyEvent()`
> - 行為不變，`go run ./tutorials/33-cqrs` 輸出和原本一樣 ✅
> - 少了 6 行程式碼 🎉

## Diff

```diff
@@ func NewArticle(id, title, content, authorID string) (*Article, error) {
 	a := &Article{}
 	// 套用事件（所有狀態變更都通過事件）
-	a.raise(Event{
+	a.applyEvent(Event{
 		ID:          fmt.Sprintf("evt-%s-1", id),
 		Type:        EventArticleCreated,
 		AggregateID: id,
@@ func (a *Article) Publish() error {
 	if a.Status == "deleted" {
 		return errors.New("已刪除的文章無法發布")
 	}
-	a.raise(Event{
+	a.applyEvent(Event{
 		ID:          fmt.Sprintf("evt-%s-%d", a.ID, a.Version+1),
 		Type:        EventArticlePublished,
@@ func (a *Article) Update(title, content string) error {
-	a.raise(Event{
+	a.applyEvent(Event{
 		ID:          fmt.Sprintf("evt-%s-%d", a.ID, a.Version+1),
 		Type:        EventArticleUpdated,
@@ func (a *Article) applyEvent(evt Event) {
 	case EventArticleDeleted:
 		a.Status = "deleted"
 		a.UpdatedAt = evt.OccurredAt
 	}
 
 	a.Version = evt.Version
-}
-
-// raise 產生「新」事件：套用到狀態，並放進待儲存清單
-// 重播歷史事件時只呼叫 applyEvent，不能用 raise，否則舊事件會被重複寫回 EventStore
-func (a *Article) raise(evt Event) {
-	a.applyEvent(evt)
 	a.pendingEvents = append(a.pendingEvents, evt)
 }
```

（沒有改到的相關程式碼，review 時請一起看）

```go
// PublishArticle 發布文章命令
func (s *CommandService) PublishArticle(id string) error {
	events := s.eventStore.GetEvents(id)
	...
	article := &Article{}
	for _, evt := range events {
		article.applyEvent(evt) // 從歷史事件重建
	}
	if err := article.Publish(); err != nil {
		return err
	}
	newEvents := article.TakePendingEvents()
	if err := s.eventStore.Append(id, newEvents, events[len(events)-1].Version); err != nil {
		return err
	}
	...
}
```

## 你的 review

1. `applyEvent` 現在在**兩種情境**下被呼叫，分別是什麼？兩種情境下 `pendingEvents` 應該長什麼樣？
2. `PublishArticle` 從 EventStore 讀出 1 個事件重建，再 `Publish()`——`TakePendingEvents()` 會拿到幾個事件？
3. `EventStore.Append` 的樂觀鎖（`expectedVersion`）擋得住嗎？為什麼？
4. 作者說「輸出和原本一樣」，你要怎麼**證明**它不一樣？
5. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

`applyEvent` 同時被用在「產生新事件」和「重播歷史事件」。合併之後，`PublishArticle` 重建聚合根時，**每一個舊事件都被放進 `pendingEvents`**，接著跟新事件一起寫回 EventStore：

```
EventStore 原本：[v1 created]
重建後 pending：[v1 created]（重播進來的）
Publish 之後 pending：[v1 created, v2 published]
Append 之後：[v1 created, v1 created, v2 published]   ← v1 重複了
```

樂觀鎖沒擋到：`Append` 只比對「store 目前最後一筆的版本」和 `expectedVersion`（都是 1），不檢查「要寫入的這批事件版本是否從 2 開始」。之後每執行一次命令，整段歷史就再複製一次；Read Model 如果訂閱事件，也會重複套用（例如瀏覽數、計數器被加兩次）。

`go run ./tutorials/33-cqrs` 輸出「看起來一樣」，是因為示範只看最終狀態（重複套用 `created` 不會改變最終狀態），沒有印 EventStore 的事件數。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 1
```

```
  ❌ 錯誤版： 建立 → 發布後，EventStore 裡的事件版本：[1 1 2]（err=<nil>）
  ✅ 修正版： 建立 → 發布後，EventStore 裡的事件版本：[1 2]（err=<nil>）
```

在原專案寫成測試：

```go
func TestPublishArticle_DoesNotDuplicateHistory(t *testing.T) {
	store := NewEventStore()
	svc := NewCommandService(store, NewArticleReadModel())
	require.NoError(t, svc.CreateArticle("a1", "標題", "內容", "u1"))
	require.NoError(t, svc.PublishArticle("a1"))

	var versions []int
	for _, e := range store.GetEvents("a1") {
		versions = append(versions, e.Version)
	}
	assert.Equal(t, []int{1, 2}, versions)
}
```

### 建議修法

保留兩個入口，並讓名字說清楚差別（這也是 `@nestjs/cqrs` 的 `apply(event, isFromHistory)` / `loadFromHistory` 的設計）：

```go
// applyEvent 只改狀態——重播歷史事件用
func (a *Article) applyEvent(evt Event) { ... a.Version = evt.Version }

// raise 產生「新」事件：套用到狀態，並放進待儲存清單
func (a *Article) raise(evt Event) {
	a.applyEvent(evt)
	a.pendingEvents = append(a.pendingEvents, evt)
}
```

另外建議強化 `Append`：檢查 `events[0].Version == expectedVersion+1`，讓這類錯誤在寫入時就失敗。

### 好的 review comment 範例

> **[blocking]** `applyEvent` 現在也會在 `PublishArticle` 重播歷史時被呼叫（main.go 的 `for _, evt := range events { article.applyEvent(evt) }`），所以舊事件會被放進 `pendingEvents`，再被 `Append` 寫回 store。
>
> 重現：Create → Publish 之後，`store.GetEvents("a1")` 的版本是 `[1 1 2]`，預期 `[1 2]`（附上測試 `TestPublishArticle_DoesNotDuplicateHistory`）。樂觀鎖沒擋到，因為 `Append` 只比對最後一筆版本。
>
> 建議保留 `raise()`（新事件）和 `applyEvent()`（重播）兩個入口，或像 Nest 一樣加 `isFromHistory` 參數。如果擔心新人搞混，可以在 `applyEvent` 的註解寫「只給重播用，業務方法請呼叫 raise」。

### 嚴重度

🔴 **Blocking**：資料正確性問題，Event Store 是唯一事實來源（source of truth），寫進去的重複事件很難事後清理。

</details>
