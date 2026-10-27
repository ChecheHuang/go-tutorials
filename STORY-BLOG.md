# 故事版：三年二班的魔法公布欄 📌

> 這篇是**寫給小朋友也看得懂**的故事版。用一個「三年二班教室後面那面魔法公布欄」的故事，幫你「感覺」出這整個部落格系統是怎麼運作的——誰負責收件、誰負責檢查名牌、誰決定規矩、誰把東西收進鐵櫃。故事裡不講程式名詞，名詞都放在 `>` 小框框和最後的對照表裡。先享受故事，別急著背。

---

## 教室後面的那面公布欄

三年二班的教室後面，有一面很大的公布欄。

全班同學都可以把自己寫的作文貼上去，大家下課時就跑去看。看到喜歡的作文，還可以在旁邊貼一張**便利貼**，寫上「好好笑！」或「我也養過烏龜！」。

可是公布欄越來越熱鬧，林老師發現事情變得亂七八糟：有人貼別人的名字、有人把別人的作文撕掉、有人一次貼一大疊紙把整面牆蓋住。

於是林老師決定：**請幾位同學分工，每個人只管一件事。**

> 這就是整個 **部落格 API**：公布欄是系統，作文是**文章（Article）**，便利貼是**留言（Comment）**，同學是**使用者（User）**。「每個人只管一件事」就是 **分層架構**：`internal/domain/`、`internal/repository/`、`internal/usecase/`、`internal/handler/` 各管一層。

---

## 第一張紙：「作文長什麼樣子」

林老師先在講台上貼了一張**規格卡**：

> **一篇作文要有：① 標題（不能空白，最多 200 個字） ② 內容（不能空白） ③ 是誰寫的**
>
> **一張便利貼要有：① 寫了什麼 ② 貼在哪篇作文旁邊 ③ 是誰貼的**

這張卡上沒有寫「誰去收」「收到哪裡」，只寫「長什麼樣子」。之後每一位幫忙的同學，都要照這張卡來做事。

> 這就是 **Domain 層**：`internal/domain/article.go`、`comment.go`、`user.go`。裡面定義 `Article`、`Comment`、`User` 長什麼樣子，還有「標題必填、最多 200 字」這種規則（`binding:"required,max=200"`）。它也寫好了「鐵櫃管理員要會做哪些事」的清單（`ArticleRepository` 介面），但不管是誰來做。

---

## 收件窗口的阿凱

班長**阿凱**坐在公布欄旁邊的小桌子，他是**收件窗口**。

想貼作文的人，要先把紙交給阿凱。阿凱只做三件事：

1. **看格式對不對**：標題空白？退回去。「第幾篇」寫成「第ㄅ篇」？退回去。
2. **把紙交給林老師**，等老師決定。
3. **把老師的決定寫成回條**交還給同學。

阿凱的回條很整齊，永遠是同一種格式：最上面寫一個號碼（成功是 200，找不到是 404……），中間寫一句話，下面附上東西。所以同學一看回條就知道發生什麼事。

阿凱**不自己決定**誰可以貼、誰不行。那是老師的事。

> 這就是 **Handler 層**：`internal/handler/article_handler.go`。`ShouldBindJSON` 就是「看格式對不對」，然後呼叫 usecase，最後用 `pkg/response/` 寫成統一格式的回條（`code`、`message`、`data`）。錯誤要回 404 還是 403，由 `handler/error_helper.go` 看錯誤種類決定。

---

## 拿到老師蓋章的名牌

開學第一天，每個同學都要先到林老師那邊**登記**：寫下名字，再寫一個只有自己知道的**秘密暗號**。

林老師很聰明，她不把暗號原原本本抄在本子上，而是用一種**只能打亂、不能還原**的方法把暗號攪一攪再記下來。就算有人偷看本子，也猜不出原本的暗號。下次你說暗號，老師就用同樣方法攪一次，看結果一不一樣。

暗號對了，老師會給你一張**名牌**。名牌上寫著你的座號，還蓋著老師獨一無二的**印章**，並寫著「**有效期限：今天放學前**」。

> 這就是 **註冊、登入與 JWT**：`internal/usecase/user_usecase.go`。「只能打亂、不能還原」是 **bcrypt** 雜湊；名牌是 **JWT Token**，裡面放 `user_id` 和過期時間 `exp`；老師的印章是用 `JWT.Secret` 做的 **簽章**，別人沒有這顆印章就偽造不出來。

---

## 門口的風紀股長小晴

風紀股長**小晴**站在公布欄前面的地上畫了一條線。

- **只是來看作文、看便利貼的人**：直接走過去，不用名牌。
- **要貼作文、改作文、撕作文、貼便利貼的人**：先給小晴看名牌。

小晴不用每次都跑去翻老師的登記本。她只檢查三件事：**印章是不是真的？有沒有過期？上面有沒有座號？** 都沒問題，她就在你手背上蓋一個座號小章，讓你進去找阿凱。有一項不對，她就說「不行，請先去拿名牌」，你連阿凱都見不到。

其實門口不只小晴一個人。還有：

- **記錄員**：在本子上寫下「幾點幾分、誰來、做了什麼、花了多久」。
- **救護員**：如果裡面有人跌倒（出大事），他會把人扶起來，讓公布欄繼續開放，而不是整間教室停課。
- **量紙員**：一次塞超過一大疊紙的，直接擋下來。
- **計數員**：數今天來了幾個人、每個人等了多久。

> 這就是 **Middleware（中介層）**：`internal/middleware/`。小晴是 `jwt.go`——驗證 Token 後用 `c.Set("user_id", ...)` 蓋手背章，不合格就 `c.Abort()`。記錄員是 `logger.go`、救護員是 `recovery.go`（接住 panic）、量紙員是 `bodylimit.go`（1MB）、計數員是 `metrics.go`。「哪些路要給小晴看名牌」寫在 `internal/handler/router.go` 的 `authenticated` 群組。

---

## 林老師決定規矩

阿凱把紙交給**林老師**。老師腦袋裡有一本「班規」：

- 想**改**或**撕掉**一篇作文？老師先看手背上的座號——**只有作者本人可以**。小宇想撕掉小芸的作文？「不行，那不是你的。」
- 想在作文旁邊**貼便利貼**？老師先確認那篇作文**真的還在**，不能對著空氣貼。
- 要改作文時，只寫了新標題沒寫新內容？那就**只換標題**，內容保持原樣。

老師**不管紙要放哪一格**，也**不管回條怎麼寫**。她只負責「這件事可不可以、該怎麼做」。

> 這就是 **Usecase 層**：`internal/usecase/article_usecase.go`、`comment_usecase.go`。「只有作者本人」是 `article.UserID != userID` 時回傳 `ErrForbidden`；「作文還在嗎」是 `commentUsecase.Create` 先 `FindByID`。老師只認得「鐵櫃管理員的工作清單」（介面），不知道鐵櫃到底長怎樣。

---

## 鐵櫃管理員小芸

所有作文的正本，其實都收在教室角落的**大鐵櫃**裡。公布欄上看到的，只是從鐵櫃裡拿出來給大家看的。

**小芸**是唯一可以開鐵櫃的人。老師說「把這篇收好」，小芸就收進去；老師說「把 3 號作文拿來」，小芸就把 3 號作文，連同作者是誰、旁邊所有便利貼，一次整理好拿過來。

小芸有兩個小習慣：

- **撕掉的作文不會丟進垃圾桶**。她會收進一個寫著「已撤下」的抽屜。公布欄上看不到了，但真的需要的時候還找得回來。
- 大家最常看的那幾篇，她會**多影印一份放在桌上**。有人要看就直接拿影印本，不用每次都開鐵櫃。作文一被修改或撕掉，她就把桌上那份舊影印本丟掉，免得大家看到舊版。

> 這就是 **Repository 層**：`internal/repository/article_repository.go`。鐵櫃是資料庫（GORM + SQLite），「連同作者和便利貼一起拿來」是 `Preload("User").Preload("Comments")`；「已撤下抽屜」是 `gorm.DeletedAt` **軟刪除**。桌上的影印本是 `article_cache_repository.go` 的 **Redis 快取**（沒開 Redis 就沒有影印本，照樣能用）。

---

## 公布欄太滿了：翻頁夾和找字

一學期過去，作文多到貼不下。小芸想了一個辦法：

- 把作文夾成一本**翻頁夾**，**最新的放最前面**。一頁放 10 篇，你也可以說「我要一頁 20 篇」，但最多一頁 100 篇——太多就拿不動了。
- 你可以說：「幫我找**標題或內容**裡有『恐龍』兩個字的作文。」或是「只要**小宇**寫的。」
- 每次給你翻頁夾，她都會順便告訴你：「一共有 37 篇，現在是第 2 頁，總共 4 頁。」

> 這就是 **分頁與搜尋**：`GET /api/v1/articles?page=2&page_size=10&search=恐龍&user_id=2`。規則寫在 `domain.ArticleQuery`（`max=100`），查詢在 `article_repository.go` 的 `FindAll`：先 `Count` 算總數，再 `Order("created_at DESC").Offset().Limit()` 拿這一頁；回條用 `response.Paginated` 附上 `total`、`total_pages`。

---

## 開學前一天和放學鐘聲

這一切是怎麼安排好的？

**開學前一天**，林老師照順序找人：先請小芸顧鐵櫃，再告訴自己「我要找小芸拿東西」，然後告訴阿凱「有事來找我」，最後請小晴站到門口。**由裡到外，一個接一個交代好**，第二天公布欄才開放。

**放學鐘響**的時候，大家不是丟下手邊的事就跑。阿凱先停止收新的紙，但手上已經收到的，會在 30 秒內處理完、回條交出去，才鎖門回家。

> 這就是 **`cmd/server/main.go`**：「由裡到外交代好」是**手動依賴注入**——先 `NewXxxRepository`，再 `NewXxxUsecase`，再 `NewXxxHandler`，最後 `SetupRouter`。「放學鐘」是 **Graceful Shutdown**：收到 `SIGINT/SIGTERM` 後 `srv.Shutdown(ctx)`，最多等 30 秒。

---

## 回到現實：故事 ↔ 程式碼對照表

| 故事裡的東西 | 真正的程式概念 | 在哪個檔案 |
|------|------|------|
| 魔法公布欄 | 部落格 REST API | 整個 repo |
| 作文 / 便利貼 / 同學 | `Article` / `Comment` / `User` | `internal/domain/` |
| 講台上的規格卡 | Domain 實體、請求結構、`binding` 驗證規則 | `internal/domain/article.go` |
| 「鐵櫃管理員要會的事」清單 | `ArticleRepository` 介面 | `internal/domain/article.go` |
| 收件窗口阿凱 | **Handler**：綁定請求、呼叫 usecase、回應 | `internal/handler/article_handler.go` |
| 永遠同格式的回條 | 統一回應 `{code, message, data}` | `pkg/response/response.go` |
| 回條上的號碼（404、403） | 錯誤種類 → HTTP 狀態碼 | `pkg/apperror/error.go`、`handler/error_helper.go` |
| 只能打亂、不能還原的暗號 | **bcrypt** 密碼雜湊 | `internal/usecase/user_usecase.go` |
| 蓋了老師印章的名牌 | **JWT Token**（`user_id` + `exp` + 簽章） | `internal/usecase/user_usecase.go` |
| 風紀股長小晴 | **JWT Middleware** | `internal/middleware/jwt.go` |
| 地上那條線（看不用名牌、貼要名牌） | 路由群組 `authenticated` | `internal/handler/router.go` |
| 記錄員 / 救護員 / 量紙員 / 計數員 | Logger / Recovery / BodyLimit / Metrics 中介層 | `internal/middleware/` |
| 林老師和班規 | **Usecase**：業務規則（只有作者能改） | `internal/usecase/article_usecase.go` |
| 鐵櫃管理員小芸 | **Repository**：資料存取 | `internal/repository/article_repository.go` |
| 大鐵櫃 | 資料庫（GORM + SQLite） | `cmd/server/main.go` 的 `gorm.Open` |
| 「已撤下」抽屜 | **軟刪除** `gorm.DeletedAt` | `internal/domain/article.go` |
| 桌上的影印本 | **Redis 快取**（Cache-Aside） | `internal/repository/article_cache_repository.go` |
| 翻頁夾、一頁 10 篇、最多 100 | **分頁** `page` / `page_size` | `domain.ArticleQuery`、`FindAll` |
| 找有「恐龍」的作文 | **搜尋** `LIKE` 查詢 | `article_repository.go` 的 `FindAll` |
| 開學前一天由裡到外交代 | **手動依賴注入** | `cmd/server/main.go` |
| 放學鐘響，做完手上的事才走 | **Graceful Shutdown** | `cmd/server/main.go` |

---

## 一句話記住

> **公布欄靠分工才不會亂：規格卡說「長什麼樣」（domain），小芸顧鐵櫃（repository），林老師定規矩（usecase），阿凱收件回條（handler），小晴在門口看蓋章名牌（JWT middleware）——每個人只管一件事。**

---

想看更技術的版本？回到 [GUIDE-BLOG.md](./GUIDE-BLOG.md)（閱讀導覽，含「對照 TypeScript」段落）或 [TUTORIAL.md](./TUTORIAL.md)（逐層解析）。
