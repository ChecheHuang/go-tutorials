# 故事版：星星樂團演唱會的售票亭 🎫

> 這篇是**寫給小朋友也看得懂**的故事版。用一個「一萬個人同時搶一百張演唱會門票」的故事，幫你「感覺」出這整個搶票系統是怎麼運作的——票為什麼不會多賣、付錢為什麼不用排在窗口前面等、大螢幕上的數字為什麼會自己跳。故事裡不講程式名詞，名詞都放在 `>` 小框框和最後的對照表裡。先享受故事，別急著背。

---

## 早上十點整，一萬個人一起按

星星樂團要開演唱會了，**只有 100 張票**。

售票亭的店長**莉莉**知道，十點一到，會有一萬個人**同時**衝過來。如果只開一個窗口，大家會排到天黑。

所以莉莉的售票亭很特別：**來一個人，就自動多開一個窗口**。一萬個人來，就有一萬個窗口同時在收單。

每個窗口的售票員都只做一件事：看你的單子填對沒有——**哪一場演唱會、你是誰、要幾張**。而且有一條規定：**一個人一次最多買 4 張**。填錯了、想買 5 張？直接退回去。

> 這就是 **高併發的 HTTP 入口**：Go 的伺服器會替每個請求開一個 goroutine（自動多開的窗口）。`POST /api/v1/tickets/grab` 由 `internal/handler/ticket_handler.go` 的 `GrabTicket` 接住，`domain.OrderCommand` 的 `binding:"required,min=1,max=4"` 就是「最多 4 張」。

---

## 魔法計票板：絕對不會多賣

一萬個窗口同時收單，最可怕的是什麼？**賣出 101 張票**。

想像兩個售票員同時抬頭看黑板：「還剩 1 張！」兩個人都說「好，賣給你」，各自把數字擦掉改成 0——結果賣出兩張，但只有一個座位。

所以莉莉用的是一塊**魔法計票板**。它有一個規矩：

> **「看夠不夠」和「扣掉」，一定要一口氣做完，中間誰都不能插手。**

你說要 2 張，計票板會在同一瞬間檢查「剩下的有沒有 2 張」並且「扣掉 2 張」。如果只剩 1 張，它就直接說「**賣完了**」，一張都不扣。

萬一那塊魔法計票板壞了（沒插電），莉莉會拿出一本**紙本計數簿**頂替——比較慢一點，但一樣不會多賣。

> 這就是 **原子扣庫存**：`internal/usecase/ticket_usecase.go` 呼叫 `stock.DecrIfSufficient`。魔法計票板是 `pkg/stockstore/redis.go` 的 **Redis Lua script**（在 Redis 裡一次執行完，沒有競爭）；紙本計數簿是 `pkg/stockstore/memory.go` 的 **CAS 迴圈**（`atomic.Int64`）。Redis 連不上時，`internal/di/providers.go` 的 `ProvideStockStore` 自動換成記憶體版。

---

## 黃色小卡：先佔位，再付錢

扣到票之後，售票員**不會叫你站在窗口前面等付款**。那樣後面的人會等到天荒地老。

售票員會寫一張**黃色小卡**：「小安，星星樂團，2 張，5600 元，**等待付款**」，把小卡收進訂單本子裡，然後跟你說：

「**搶到了！我們正在幫你處理付款，結果會出現在大螢幕上。**」

你就可以離開窗口了。

如果寫小卡的時候筆突然沒水、小卡寫不成，售票員會**馬上把剛剛扣掉的 2 張票加回計票板**，免得票不見了卻沒有人買到。（後面的「反悔清單」會講得更仔細。）

> 這就是 **建立 pending 訂單 + 立即回應**：`GrabTicket` 用 `orderWrite.Create` 建立 `OrderPending` 狀態的訂單，回 `201`「搶票成功，訂單處理中」。「筆沒水就把票加回去」是 Saga 裡「建立訂單」失敗時，自動執行「扣除庫存」那一步的補償 `stock.IncrBy`。

---

## 一個人只能拿一張黃色小卡

小安太緊張了，在窗口前**連喊了兩次**「我要 2 張！」

如果售票員照單全收，小安就會拿到兩張黃色小卡、被扣兩次錢，別人也少了 2 張票可以買。

所以莉莉在窗口旁邊放了一面**名牌牆**：每場演唱會，每個人只能掛一個名牌。

- 小安第一次喊，售票員把「小安」的名牌掛上牆，開始幫她寫小卡。
- 第二次喊，售票員看到牆上**已經有小安的名牌**了，就說：「你已經有一張小卡囉！」
- 掛名牌這個動作**一瞬間就完成**，就算小安兩次喊得一模一樣快，牆上也只會出現一個名牌。

如果小安的錢最後刷不過，名牌會被**拿下來**，她就可以再排一次。

名牌牆是掛在店裡的，停電重開時牆會空掉。所以售票員除了看牆，還會**翻一下訂單本子**，確認小安是不是早就有一張小卡了。

> 這就是 **每人每場限一筆**：`GrabTicket` 用 `idempotency.Store` 的 `TryMark("grab:event:<id>:user:<id>", 0)` 掛名牌——它用 `sync.Map.LoadOrStore` 做到「檢查 + 標記」一次完成，同時送來的請求只有一個會成功，其他回 `409`。重啟後記憶體裡的名牌會消失，所以還會用 `OrderWriteRepository.HasActiveOrder` 查 DB 有沒有 pending / paid 的訂單。付款失敗時 `Unmark` 拿下名牌。

---

## 輸送帶和三位收銀員

售票員把黃色小卡**放上一條輸送帶**，就繼續服務下一位客人了。

輸送帶的另一頭，坐著三位收銀員：**大寶、二寶、小寶**。他們三個**同時**在工作，誰的手空了，就從輸送帶上拿下一張小卡來處理。

輸送帶上最多只能放 1000 張小卡。萬一真的塞滿了，售票員**不會硬把小卡塞上去**，而是把剛扣的票放回計票板、把小卡塗成灰色，跟客人說：「現在太多人了，請等一下再來。」這樣就不會有小卡掉到地上、沒人處理。而且這條輸送帶是**店裡自己的**，如果整間店突然停電，輸送帶上的小卡就全部不見了。所以真正的大型售票網站，會換成一條**有備份的工業輸送帶**。

> 這就是 **Message Queue + Worker Pool**：輸送帶是 `internal/mq/broker.go`（用 Go channel 做的 in-memory MQ，buffer 1000）。售票員用 `TryPublish("order.created", order)` 放小卡，佇列滿了會回傳 `ErrQueueFull`，Saga 補償後回給客人 **503**；剩餘票數這種丟了也沒關係的通知才用會直接丟棄的 `Publish`，三位收銀員是 `internal/worker/payment_worker.go` 開的 **3 個 goroutine**，一起 `Subscribe("order.created")` 搶著消費。正式環境要換成 Kafka / RabbitMQ / Redis Streams。

---

## 打給銀行的專線電話

收銀員拿到小卡後，要打電話給**銀行的王阿姨**收錢。

這支電話很特別，是一支**專線**：雙方事先講好「我要說哪幾個欄位、你要回我哪幾個欄位」——訂單號碼、誰、多少錢；回答是「成功沒有、交易編號、一句說明」。照著格式講，就不會雞同鴨講。

王阿姨的銀行其實就在**同一棟大樓裡**，但大家還是照規矩用專線打。以後銀行真的搬到別的城市，收銀員的講法一個字都不用改。

王阿姨也不是每次都順利：她每次要想 0.1 秒，而且大約**每 5 通就有 1 通**會說「這筆刷不過」。

> 這就是 **gRPC 支付服務**：`internal/grpc/payment/`。「事先講好的格式」是 `proto.go` 裡的 `PaymentRequest` / `PaymentResponse` 與服務介面；「同一棟大樓」是 `bufconn`（記憶體內連線，見 `di/providers.go` 的 `ProvideGRPC`）；為了不用裝 protoc，這裡用 JSON codec 取代 protobuf。`NewServer(0.2, 100*time.Millisecond)` 就是 20% 失敗率、100ms 延遲。

---

## 銀行一直不接，先別打了

有一天王阿姨那邊電話線出問題，收銀員打一通失敗、兩通失敗……

如果每個收銀員還是拚命一直打，只會讓銀行更忙、讓輸送帶越堆越多。所以收銀員們有個約定：

- **連續失敗 5 次**，就在電話上貼一張「**暫停**」貼紙，這段時間拿到的小卡直接標成失敗，不打了。
- **10 秒後**，撕掉一半貼紙，**試打幾通**看看。
- 試打成功，就恢復正常；又失敗，就再貼回去。

> 這就是 **Circuit Breaker（熔斷器）**：`pkg/circuitbreaker/breaker.go` 包裝 `sony/gobreaker`，連續失敗 5 次進入 **Open**，10 秒後進入 **Half-Open**（最多放 3 個請求試探）。收銀員透過 `breaker.Execute(...)` 打電話，熔斷中直接拿到錯誤，訂單標成 `failed`。

---

## 刷不過的票，要放回計票板

小卡被標成「付款失敗」之後，那 2 張票怎麼辦？總不能就這樣消失。

所以收銀員會做三件事：

1. 把小卡塗成**紅色**（付款失敗）。
2. 把那 2 張票**加回魔法計票板**，大螢幕馬上跳出「星星樂團：剩 39 張」，別人又可以搶了。
3. 把小安的**名牌從牆上拿下來**，小安想再試一次也可以。

> 這就是 **付款失敗時歸還庫存**：`PaymentWorker` 拿到付款結果後呼叫 `TicketUsecase.CompletePayment(ctx, order, paid)`。失敗時它會 `UpdateStatus(failed)`、`stock.IncrBy` 把票加回去、`Unmark` 釋放「每人每場限一筆」的佔位，再 `Publish("stock.updated")` 讓大螢幕更新。重啟時 `seedEvents` 依 DB 重算庫存，也只把 pending / paid 的票算成已售出。

---

## 廣場上的大螢幕

售票亭外面的廣場有一面**大螢幕**。每個在手機上打開售票頁面的人，都等於站在廣場上看著它。

- 每賣出一次票，螢幕上就跳出「**星星樂團：剩 37 張**」。
- 每次收銀員收錢成功或失敗，螢幕上就跳出「**第 128 號小卡：付款成功**」或「**付款失敗**」。

大家不用一直跑回窗口問「我的票好了沒？」，螢幕會**自己告訴你**。

不過要注意：這面螢幕是**給全廣場看的**，每個人都看得到所有訊息。小安要自己找「第 128 號」那一行。

> 這就是 **WebSocket 即時推送**：`GET /ws` 由 `handler/ws_handler.go` 升級連線，`internal/ws/hub.go` 的 `Hub` 記住所有連線並 `Broadcast` 給每一個人。剩餘票數由 `worker/stock_broadcaster.go` 訂閱 `stock.updated` 後推送；訂單狀態由 `PaymentWorker.notifyOrderStatus` 推送。目前是**全體廣播**，沒有只推給單一使用者。

---

## 寫小卡的本子，和查小卡的櫃台

售票亭有兩個地方會碰到小卡：

- **寫**：售票員和收銀員只在**訂單本子**上「新增一張」或「把顏色改掉」（黃→綠、黃→紅），動作簡單、越快越好。
- **查**：旁邊有一個**查詢櫃台**。你問「我的訂單呢？」，櫃台阿姨會把你的小卡找出來，**順便把演唱會名字也抄上去**，整理成一張好讀的單子給你。

寫的人只管寫，查的人只管查，各自做到最順手。

> 這就是 **CQRS 讀寫分離**：`domain.OrderWriteRepository`（`Create`、`UpdateStatus`）和 `domain.OrderReadRepository`（`FindByID`、`FindByUserID`）是兩個介面；讀取端 `internal/repository/order_read_repository.go` 用 `JOIN events` 組出 `OrderView`（多了 `event_name`）。對應 `GET /api/v1/orders/:id`、`GET /api/v1/users/:user_id/orders`。

---

## 莉莉的三本「防出包」手冊

莉莉還準備了三本手冊，每天開店都**真的拿出來用**。

### 第一本：動手前先寫日記

售票員動計票板**之前**，先在日記本上寫一行：「**小安要買星星樂團 2 張。**」等收銀員那邊收完錢，再回來在那行後面**打勾**；刷不過、票已經放回去了，就**打叉**。

日記本是一本**真的紙本子**，就算停電，寫上去的字也不會不見。

如果做到一半突然停電，重新開店時，莉莉第一件事就是翻開日記：**沒打勾也沒打叉的那幾行**，就是「票扣了、小卡寫了，可是不知道錢收了沒」的單子。莉莉的規矩是：**這種單子一律作廢**，小卡塗成灰色，票放回計票板，寫上叉叉。

> 這就是 **WAL（Write-Ahead Log）**：`internal/wal/wal.go`。`wal.Open("ticket.wal")` 開一個 append-only 的 JSON Lines 檔案；`GrabTicket` 動庫存前先 `Write` 一筆 `pending`，`CompletePayment` 付款成功 `Commit`、失敗 `Fail`。每次寫入都會 `fsync`，停電也不會掉。啟動時 `main.go` 先呼叫 `TicketUsecase.RecoverFromWAL(ctx)`：把 `Recover()` 找到的 `pending` 記錄對應的訂單改成 `cancelled`，接著 `seedEvents` 依 DB 重算庫存，票就回來了。

### 第二本：反悔清單

買一張票其實有好幾步：**扣票 → 寫小卡 → 放上輸送帶**。每一步旁邊，莉莉都寫了「**如果要反悔，該怎麼收回**」：

| 往前做 | 反悔時怎麼收回 |
|------|------|
| 扣票 | 把票加回計票板 |
| 寫小卡 | 把小卡塗成灰色（作廢） |
| 放上輸送帶 | （最後一步，後面沒有步驟會失敗，不用收回） |

照順序往前做。只要中間有一步失敗，就**從最後做完的那一步開始，倒著一步一步收回**。就算某一步收回時又出包，也不會停下來，會繼續把其他步驟收回，再把出包的地方記下來。

> 這就是 **Saga 補償模式**：`internal/saga/saga.go`。`GrabTicket` 用 `saga.New("搶票交易")` 加三個步驟：「扣除庫存」（補償 `IncrBy`）→「建立訂單」（補償改成 `cancelled`）→「送進付款佇列」。`Run` 依序執行，失敗就反向呼叫已完成步驟的 `Compensate`，補償錯誤收集在 `Result.CompErrors`；連 panic 也會被 `safeCall` 接住。

### 第三本：已處理印章簿

輸送帶偶爾會**打嗝**，把同一張小卡送出來兩次。如果收銀員照收不誤，小安就會被**扣兩次錢**。

所以收銀員桌上放了一本**印章簿**：拿到小卡，先在簿子上「第 128 號」那格蓋章——

- **蓋得上去** → 這張還沒人處理，去收錢。
- **那格已經有章了** → 別人處理過或正在處理，直接跳過。

「看有沒有章」和「蓋章」是**同一個動作**，兩位收銀員同時拿到同一張小卡，也只有一個人蓋得上去。

印章不用永遠留著，蓋了 10 分鐘就會自動褪色，簿子才不會越來越厚；有一位工讀生每隔一陣子就來把褪色的章擦掉。

> 這就是 **冪等性（Idempotency）**：`internal/idempotency/store.go`。`PaymentWorker.processOrder` 用 `TryMark("payment:order:<id>", 10*time.Minute)` 原子地「檢查 + 標記」，標不上就代表重複投遞、直接跳過，不會扣兩次款。同一個 `Store` 也用來做前面「一個人只能拿一張黃色小卡」的名牌牆。背景 `cleanupLoop` 定期清掉過期的 key。

---

## 開店前的排班表，和打烊的順序

**開店前**，誰坐哪個窗口、誰顧輸送帶、收銀員要找哪支電話……這些關係很多很複雜。莉莉不想每天手寫，就用一台**排班表產生器**：她只要寫下「誰需要誰」，機器就**事先印好**一張完整排班表，照著表把人安排好就好。

**打烊時**，順序很重要：

1. 先把**窗口關起來**，不收新客人。
2. 跟收銀員說「**可以收工了**」。
3. **等**每位收銀員把手上那張小卡處理完。
4. 最後才**關掉輸送帶**——不然收銀員還在伸手拿小卡，輸送帶卻被關掉了，會出事。

> 這就是 **Wire 依賴注入** 與 **Graceful Shutdown**：`internal/di/wire.go` 寫「誰需要誰」，`wire_gen.go` 是事先產生好的排班表，`cmd/server/main.go` 用 `di.InitializeApp` 一行拿到全部元件。打烊順序就是 `main.go` 結尾的 `srv.Shutdown` → `cancel()` → `PaymentWorker.Wait()` → `Broker.Close()`。

---

## 回到現實：故事 ↔ 程式碼對照表

| 故事裡的東西 | 真正的程式概念 | 在哪個檔案 |
|------|------|------|
| 來一個人就多開一個窗口 | 每個 HTTP 請求一個 goroutine | Gin / `net/http` |
| 售票員看單子、最多 4 張 | Handler + `binding:"max=4"` 驗證 | `internal/handler/ticket_handler.go`、`internal/domain/order.go` |
| 魔法計票板（一口氣檢查＋扣） | Redis **Lua script** 原子扣庫存 | `pkg/stockstore/redis.go` |
| 紙本計數簿 | 記憶體 **CAS**（`atomic.Int64`） | `pkg/stockstore/memory.go` |
| 計票板壞了換紙本 | Redis 連不上就降級 | `internal/di/providers.go` 的 `ProvideStockStore` |
| 黃色小卡（等待付款） | `OrderPending` 訂單 | `internal/usecase/ticket_usecase.go` |
| 筆沒水就把票加回去 | Saga「建立訂單」失敗時補償「扣除庫存」 | `internal/usecase/ticket_usecase.go` |
| 名牌牆（每場一人一個名牌） | 每人每場限一筆：`TryMark` + `HasActiveOrder` | `internal/usecase/ticket_usecase.go`、`internal/idempotency/store.go` |
| 刷不過的票放回計票板 | `CompletePayment`：`failed` + `IncrBy` + `Unmark` | `internal/usecase/ticket_usecase.go` |
| 輸送帶（滿了會掉、停電會不見） | In-memory **Message Queue** | `internal/mq/broker.go` |
| 大寶、二寶、小寶 | **Worker Pool**（3 個 goroutine） | `internal/worker/payment_worker.go` |
| 銀行專線、講好的格式 | **gRPC** + 訊息定義 | `internal/grpc/payment/` |
| 銀行在同一棟大樓 | `bufconn` 記憶體內連線 | `internal/di/providers.go` 的 `ProvideGRPC` |
| 「暫停」貼紙 | **Circuit Breaker** | `pkg/circuitbreaker/breaker.go` |
| 廣場大螢幕 | **WebSocket** Hub 廣播 | `internal/ws/hub.go`、`internal/handler/ws_handler.go` |
| 螢幕上的剩餘票數 | `stock.updated` 推送 | `internal/worker/stock_broadcaster.go` |
| 訂單本子 vs 查詢櫃台 | **CQRS** 寫 / 讀 Repository | `internal/repository/order_write_repository.go`、`order_read_repository.go` |
| 停電也不會不見的日記 | **WAL**（JSON Lines 檔案 + fsync） | `internal/wal/wal.go` |
| 重新開店先翻日記、作廢沒打勾的單 | `RecoverFromWAL(ctx)` 取消崩潰前的 pending 訂單 | `internal/usecase/ticket_usecase.go`、`cmd/server/main.go` |
| 反悔清單 | **Saga**：扣庫存 → 建訂單 → 送付款佇列 | `internal/saga/saga.go`、`internal/usecase/ticket_usecase.go` |
| 已處理印章簿 | **Idempotency**：付款 Worker 的 `TryMark` | `internal/idempotency/store.go`、`internal/worker/payment_worker.go` |
| 排班表產生器 | **Wire** 編譯期依賴注入 | `internal/di/` |
| 打烊順序 | **Graceful Shutdown** | `cmd/server/main.go` |

---

## 一句話記住

> **魔法計票板保證不多賣，名牌牆讓每人只拿一張黃色小卡，輸送帶和收銀員在背後慢慢收錢、刷不過就把票放回去，大螢幕自己告訴你結果；日記、反悔清單、印章簿三本手冊，讓停電、出包、重複送單都不會亂掉。**

---

寫過 Node.js / TypeScript？看 [TS-COMPARE.md](./TS-COMPARE.md)，把這裡的每個機制對到 BullMQ、opossum、socket.io、@grpc/grpc-js 等你熟悉的工具。
