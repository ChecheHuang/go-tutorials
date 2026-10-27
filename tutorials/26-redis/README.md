# 第二十六課：Redis 快取

> **一句話總結**：Redis 是一個「超快速的記憶體資料庫」，把常用資料放在記憶體裡，速度比資料庫快 100 倍以上。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | **重點**：Redis 快取是效能最佳化的第一步 |
| 🔴 資深工程師 | 快取策略（Cache-Aside/Write-Through）、快取雪崩/穿透/擊穿 |

## 你會學到什麼？

- 什麼是 Redis，為什麼需要它（冰箱 vs 超市比喻）
- `github.com/redis/go-redis/v9` 套件的基本用法
- **Cache-Aside 模式**：最常見的快取策略
- **Session 儲存**：用 Redis 管理使用者登入狀態
- **Rate Limiting**：限制每個用戶的 API 請求頻率
- **排行榜**：用 Sorted Set 實作即時排名
- **計數器**：用 INCR 實作原子計數（文章瀏覽數）

## 啟動 Redis（三選一）

### 選項 A：Docker（推薦，最簡單）

```bash
# 在專案根目錄執行
docker-compose -f docker-compose.dev.yml up -d

# 確認 Redis 正在運行
docker-compose -f docker-compose.dev.yml ps

# 用 redis-cli 測試
docker exec -it go-tutorials-redis redis-cli ping
# 應該回傳：PONG
```

### 選項 B：Upstash 雲端免費

1. 前往 [https://upstash.com](https://upstash.com) 免費註冊（不需要信用卡）
2. 建立 Redis Database → 選最近的地區
3. 複製 `REDIS_URL`（格式：`rediss://default:xxx@xxx.upstash.io:6379`）
4. 設定環境變數：
```bash
export REDIS_URL="rediss://default:你的密碼@你的端點.upstash.io:6379"
```

### 選項 C：本地安裝

```bash
# macOS
brew install redis
brew services start redis

# Ubuntu/Debian
sudo apt install redis-server
sudo service redis-server start

# 驗證安裝
redis-cli ping  # 應該回傳 PONG
```

## 執行方式

```bash
# 確認 Redis 已啟動後
go run ./tutorials/26-redis
```

## 生活比喻：冰箱 vs 超市

```
你需要一樣東西（使用者資料、商品資訊、排行榜...）

沒有快取：
  每次都去超市（資料庫） → 耗時 50-500ms
  10 個人同時查 → 超市大排長龍

有 Redis 快取：
  先看冰箱（Redis） → 耗時 0.1ms
  冰箱有（Cache Hit） → 直接拿，超快！
  冰箱沒有（Cache Miss） → 去超市買，買回來順便放冰箱
  下次 10 個人查 → 全從冰箱拿，超市不用動

Redis 就是你的超大冰箱：
  - 比超市快 100-1000 倍
  - 但東西有保存期限（TTL，過期自動刪除）
  - 空間有限（比硬碟小得多）
```

## 什麼是 go-redis/v9？

`github.com/redis/go-redis/v9` 是 Redis 官方推薦的 Go 客戶端：

```bash
go get github.com/redis/go-redis/v9
```

```go
import "github.com/redis/go-redis/v9"

// 連接 Redis
client := redis.NewClient(&redis.Options{
    Addr: "localhost:6379",
})

// 或者用連線字串
opt, _ := redis.ParseURL("redis://localhost:6379")
client := redis.NewClient(opt)

// 所有操作都需要 Context
ctx := context.Background()
```

## Redis 指令速查

| 操作 | Go 程式碼 | 說明 |
|------|----------|------|
| 儲存（有期限）| `client.Set(ctx, "key", "val", 5*time.Minute)` | 5 分鐘後自動刪除 |
| 儲存（永久）| `client.Set(ctx, "key", "val", 0)` | 不過期 |
| 取得 | `val, err := client.Get(ctx, "key").Result()` | `redis.Nil` = 不存在 |
| 刪除 | `client.Del(ctx, "key1", "key2")` | 可一次刪多個 |
| 是否存在 | `client.Exists(ctx, "key").Result()` | 回傳 1 或 0 |
| 剩餘時間 | `client.TTL(ctx, "key").Result()` | 剩幾秒過期 |
| 計數 +1 | `count, _ := client.Incr(ctx, "key").Result()` | 原子操作 |
| 計數 +N | `client.IncrBy(ctx, "key", 100)` | 一次加 N |
| 批量取得 | `client.MGet(ctx, "k1", "k2").Result()` | 一次取多個 |

## Cache-Aside 模式

最常見的快取策略，讀取時先查快取，寫入時讓快取失效：

```go
func getUser(client *redis.Client, userID int) (*User, error) {
    cacheKey := fmt.Sprintf("user:%d", userID)

    // 1. 先查 Redis
    data, err := client.Get(ctx, cacheKey).Result()
    if err == nil {
        // Cache Hit！直接用快取
        var user User
        json.Unmarshal([]byte(data), &user)
        return &user, nil
    }

    // 2. Cache Miss → 查資料庫
    user := db.FindUser(userID)

    // 3. 存入快取（下次就快了）
    jsonData, _ := json.Marshal(user)
    client.Set(ctx, cacheKey, jsonData, 5*time.Minute)

    return user, nil
}

// 更新時讓快取失效
func updateUser(client *redis.Client, user *User) {
    db.Save(user)
    client.Del(ctx, fmt.Sprintf("user:%d", user.ID))  // 刪除快取
    // 下次讀取時會重新從 DB 載入最新資料
}
```

## Rate Limiting

```go
func checkRateLimit(client *redis.Client, userID int, maxReqs int) bool {
    key := fmt.Sprintf("rate:%d:%d", userID, time.Now().Minute())

    count, _ := client.Incr(ctx, key).Result()
    if count == 1 {
        client.Expire(ctx, key, time.Minute)  // 只有第一次才設定過期
    }

    return count <= int64(maxReqs)
}
```

## 排行榜（Sorted Set）

```go
// 新增/更新分數
client.ZAdd(ctx, "leaderboard", redis.Z{Score: 5000, Member: "Bob"})

// 增加分數
client.ZIncrBy(ctx, "leaderboard", 100, "Alice")

// 取前 3 名（從高到低）
top3, _ := client.ZRevRangeWithScores(ctx, "leaderboard", 0, 2).Result()

// 查詢某人的排名（0 = 第 1 名）
rank, _ := client.ZRevRank(ctx, "leaderboard", "Alice").Result()
fmt.Printf("第 %d 名", rank+1)
```

## 在部落格專案中的應用

| 功能 | Redis 用法 | key 格式 |
|------|-----------|----------|
| 文章列表快取 | Cache-Aside | `articles:page:{page}` |
| 用戶資料快取 | Cache-Aside | `user:{id}` |
| 登入 Session | String + TTL | `session:{uuid}` |
| API 限流 | INCR + EXPIRE | `rate:{user_id}:{minute}` |
| 文章瀏覽數 | INCR | `article:{id}:views` |
| 熱門文章排行 | Sorted Set | `articles:trending` |

## Redis Key 命名慣例

```
✅ 好的命名（用冒號分層）：
  user:42
  user:42:profile
  article:100:views
  session:abc123

❌ 不好的命名：
  user42
  User_42_Profile
  articleviews100
```

## 對照 TypeScript

| 概念 | TypeScript（ioredis） | Go（go-redis/v9） |
|------|-----------|-----|
| 建立客戶端 | `new Redis("redis://localhost:6379")` | `redis.NewClient(opt)`（`opt` 來自 `redis.ParseURL`） |
| 連線模型 | 每個 client 一條連線，靠 pipelining 多工；斷線自動重連 | 內建**連線池**（預設大小約 `10 × GOMAXPROCS`），可被很多 goroutine 同時使用 |
| 每次呼叫要帶什麼 | 不用 | **每個指令第一個參數都是 `ctx`**（可設超時、取消） |
| 設定 TTL | `await redis.set(key, val, "EX", 300)` | `client.Set(ctx, key, val, 5*time.Minute)`（`0` = 不過期） |
| key 不存在 | `get` 回傳 **`null`**（不是錯誤） | `Get(...).Result()` 回傳 **`redis.Nil` 錯誤** |
| 取結果 | `await` 拿到值 | `.Result()` 拿 `(值, error)`；只要錯誤用 `.Err()` |
| 回傳型別 | 大多是 `string` / `string[]`，數字要自己 `Number()` | 依指令有型別：`Incr` → `int64`、`ZRevRangeWithScores` → `[]redis.Z` |
| 物件存取 | `JSON.stringify` / `JSON.parse` | `json.Marshal` / `json.Unmarshal`（`[]byte` 可以直接丟給 `Set`） |
| Pipeline | `redis.pipeline().incr(k).expire(k, 60).exec()` | `client.Pipelined(ctx, func(p redis.Pipeliner) error { ... })` |

```ts
// TS + ioredis：Cache-Aside
import Redis from "ioredis";
const redis = new Redis(process.env.REDIS_URL ?? "redis://localhost:6379");

async function getUser(id: number): Promise<User> {
  const key = `user:${id}`;
  const cached = await redis.get(key);   // 不存在 → null
  if (cached !== null) return JSON.parse(cached) as User;

  const user = await db.findUser(id);    // Cache Miss → 查資料庫
  await redis.set(key, JSON.stringify(user), "EX", 300);
  return user;
}
```

```go
// Go + go-redis：Cache-Aside
func getUser(ctx context.Context, client *redis.Client, id int) (*User, error) {
	key := fmt.Sprintf("user:%d", id)
	cached, err := client.Get(ctx, key).Result()
	switch {
	case err == nil: // Cache Hit
		var u User
		if err := json.Unmarshal([]byte(cached), &u); err != nil {
			return nil, err
		}
		return &u, nil
	case errors.Is(err, redis.Nil): // 不存在 → 繼續往下查 DB（不是錯誤！）
	default: // 真正的錯誤：連線失敗、超時……
		return nil, fmt.Errorf("redis: %w", err)
	}

	user := db.FindUser(id)
	data, _ := json.Marshal(user)
	client.Set(ctx, key, data, 5*time.Minute)
	return user, nil
}
```

**心智轉換**：

- **「不存在」在 Go 是一個 error**。ioredis 用 `null` 表示沒有這個 key，你只要 `if (cached === null)`；go-redis 回傳的是 `redis.Nil` 錯誤，如果只寫 `if err != nil { return err }`，**每一次 Cache Miss 都會被當成失敗**。一定要先判斷 `redis.Nil`。
- **每個指令都要傳 `ctx`**。這不是囉嗦：HTTP 請求的 `ctx` 一路傳進來，客戶端斷線或超時時，Redis 指令也會跟著取消。TS 裡要達到同樣效果得自己管 `AbortSignal`（ioredis 指令本身不吃 signal）。
- **一個 `*redis.Client` 全程共用就好**。它內建連線池、可以安全地被多個 goroutine 同時使用；不要每個請求 `NewClient` 一次。這和 Node 裡「建一個 ioredis 實例到處 import」的習慣其實一樣，只是背後從「一條連線」變成「一組連線」。
- **回傳值有型別，少做轉換**。ioredis 的 `zrevrange(..., "WITHSCORES")` 回傳扁平的字串陣列，要自己兩兩配對再 `Number()`；go-redis 直接給 `[]redis.Z{Score, Member}`、`Incr` 直接給 `int64`。

## 常見問題 FAQ

### Q: 快取和資料庫的資料不一致怎麼辦？

這叫做「快取穿透/擊穿/雪崩」問題，有幾種解決方式：
- **Cache-Aside**（我們這課學的）：更新 DB 時刪除快取，讀取時重新載入
- **Write-Through**：寫入 DB 的同時更新快取（強一致性）
- **TTL 兜底**：就算沒主動刪除，快取也會在 TTL 後自動過期

通常用 Cache-Aside + 合理的 TTL 就夠了。

### Q: Redis 的資料斷電後會消失嗎？

預設情況是的（記憶體）。但我們的 docker-compose.dev.yml 啟用了 `--appendonly yes`（AOF 持久化），Redis 會把每個寫入操作記錄到磁碟，重啟後可以恢復。

### Q: redis.Nil 是什麼？

`redis.Nil` 是一個特殊的 error 值，表示「key 不存在」。需要特別判斷：

```go
val, err := client.Get(ctx, "key").Result()
if err == redis.Nil {
    // key 不存在（這是正常情況）
} else if err != nil {
    // 真正的錯誤（連線問題等）
} else {
    // 成功取得 val
}
```

### Q: 要不要每個功能都加快取？

**不要**！快取讓系統更複雜，只在真正需要時才加：
- 讀多寫少的資料（用戶個人資料、文章內容）
- 計算複雜的結果（排行榜、統計）
- 需要計數但不想每次查 DB（瀏覽數）

## 練習

1. **快取失效實驗**：修改 `getUser`，在第一次 Cache Miss 後，立刻刪除 Redis 的 key，再呼叫第二次，觀察每次都是 Cache Miss 的情況
2. **多層快取 key**：修改 Rate Limiting，改為「每小時最多 100 次」（提示：用 `time.Now().Hour()`）
3. **文章排行榜**：用 Sorted Set 實作「最近 24 小時熱門文章」排行榜，每次有人瀏覽就加分
4. **Session 續期**：在 Session 儲存示範中，加入「每次驗證成功時自動續期」的邏輯

## 下一課預告

**第二十七課：WebSocket 即時通訊** —— 學習用 `gorilla/websocket` 實作聊天室：把 HTTP 連線升級成長連線，用 Hub 模式管理所有連線並即時廣播訊息。
