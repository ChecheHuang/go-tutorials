# 第四十六課：Go 常見陷阱（Go Gotchas）

> **一句話總結**：Go 的坑大多來自「它跟你以為的資料模型不一樣」——interface 是 (型別, 值) 兩個欄位、slice 是共用陣列的視窗、struct 是值不是參考、`defer` 綁的是函式不是區塊——搞懂底層表示法，九成的坑就自動避開了。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟢 初學者 | 先記住規則：`return nil`、用索引改 slice 元素、`defer resp.Body.Close()`、`strconv.Itoa` |
| 🟡 中級工程師 | **重點**：理解每個坑背後的底層表示法，code review 時能一眼看出來 |
| 🔴 資深工程師 | 知道哪些坑 `go vet` / `-race` 抓得到、哪些抓不到，把檢查放進 CI |

## 你會學到什麼？

| # | 坑 | 一句話 | 工具抓得到嗎？ |
|---|-----|-------|--------------|
| 1 | interface 包著 nil 指標 | `err != nil` 但裡面是 nil | ❌（`staticcheck` / `nilness` 部分可抓） |
| 2 | loop 變數捕獲 | Go 1.22 起已修正，但舊專案還在 | `go vet` 的 `loopclosure`（只對舊版本語意報告） |
| 3 | map 併發寫入 | `fatal error`，recover 救不了 | `-race` |
| 4 | slice 共用底層陣列 + append | 改到別人的資料 | ❌ |
| 5 | `defer` 在迴圈裡 | 資源到函式結束才釋放 | ❌（部分 linter 可抓） |
| 6 | `range` 複製 struct | 改了個寂寞 | ❌（`staticcheck` 部分可抓） |
| 7 | `time.After` 在迴圈裡 | 語意錯誤 + 每圈配置（Go 1.23 前還會累積） | ❌ |
| 8 | 忘了關 `resp.Body` | 連線無法重用、goroutine 累積 | `bodyclose` linter |
| 9 | `string(int)` | 得到字元不是數字字串 | `go vet` 的 `stringintconv` ✅ |

## 執行方式

```bash
# 依序重現 9 個坑（map 併發寫入只示範安全版，不會讓程式掛掉）
go run ./tutorials/46-go-gotchas

# 讓工具幫你抓坑
go vet ./tutorials/46-go-gotchas
go run -race ./tutorials/46-go-gotchas   # 需要 CGO（Windows 要裝 gcc）
```

## 生活比喻：鬼屋探險

```
鬼屋裡有七個機關，每個機關都長得很普通，踩下去才知道有問題。
STORY.md 把九個坑排成七個機關：
  第一關  空盒子貼名牌        → 1. interface 包著 nil 指標
  第二關  大家拍到同一張照片  → 2. loop 變數捕獲
  第三關  兩人同時寫留言簿    → 3. map 併發寫入
  第四關  共用的抽屜          → 4. slice 共用底層陣列
  第五關  影印本              → 6. range 複製 struct
  第六關  數字變怪字          → 9. string(int)
  第七關  出口走廊（三扇門）  → 5. defer 在迴圈、7. time.After、8. resp.Body
```

---

## 坑 1：interface 包著 nil 指標 != nil

```
interface 值 = ( 型別 , 值 )

var err error                 → ( nil      , nil )  → err == nil  ✅
var p *MyError = nil
var err error = p             → ( *MyError , nil )  → err != nil  ❗
```

```go
// ❌ 成功時回傳的是「*MyError 型別的 nil」，包進 error 之後就不是 nil 了
func validateBad(ok bool) error {
	var e *MyError
	if !ok {
		e = &MyError{Code: 400}
	}
	return e
}

// ✅ 成功時直接 return nil
func validateGood(ok bool) error {
	if !ok {
		return &MyError{Code: 400}
	}
	return nil
}
```

main.go 輸出：

```
=== 1. interface 包著 nil 指標 ===
❌ validateBad(true)  : err == nil ? false（型別 *main.MyError）
✅ validateGood(true) : err == nil ? true（型別 <nil>）
```

**規則**：回傳 `error`（或任何 interface）的函式，「沒有錯誤」時一律寫字面上的 `return nil`；不要把具體型別的變數直接 return。

---

## 坑 2：loop 變數捕獲（Go 1.22 改了語意）

| 版本 | `for i := 0; i < 3; i++ { fns = append(fns, func() int { return i }) }` |
|------|------|
| Go 1.21 以前 | 整個迴圈只有一個 `i` → 全部印 `3 3 3` |
| Go 1.22 以後 | 每一圈都有自己的 `i` → 印 `0 1 2` |

```
=== 2. loop 變數捕獲 ===
Go 1.22+ 每圈新的 i     ：0 1 2
模擬舊語意（共用變數）  ：3 3 3
```

- 新語意是看 **go.mod 的 `go` 版本**（≥ 1.22）決定的，不是看你安裝的 Go 版本。這個 repo 是 `go 1.26.1`，所以已經是新語意
- 坑還沒完全消失：舊專案（go.mod < 1.22）、或「變數宣告在迴圈外」（`var i int; for i = 0; ...`）時，還是共用同一個變數
- 第 25 課的 `go func(workerID int){...}(i)` 寫法在新版本已經不必要，但寫了也沒錯

---

## 坑 3：map 併發寫入 → fatal error

```go
m := map[int]int{}
for i := 0; i < 100; i++ {
	go func() { m[i] = i }() // ❌ 多個 goroutine 同時寫
}
```

實際跑起來（就算 `main` 有 `defer recover()` 也一樣）：

```
fatal error: concurrent map writes

goroutine 27 [running]:
internal/runtime/maps.fatal({0x7ff7ef3033ad?, 0x0?})
	C:/Program Files/Go/src/runtime/panic.go:1181 +0x18
main.main.func2()
	.../fatal1/main.go:14 +0x6c
created by main.main in goroutine 1
```

- 這是 **`fatal error`，不是 `panic`**：`recover()` 接不住，整個程序立刻結束。Web 服務的話，**所有正在處理的請求一起陪葬**
- runtime 的偵測是「盡力而為」：沒被抓到時，可能是更糟的靜默資料損壞
- 所以 main.go **不實際執行**錯誤版本，只示範加 `sync.Mutex` 的安全版

| 解法 | 適合 |
|------|------|
| `sync.Mutex` / `sync.RWMutex` + 普通 map | 大部分情況（讀多寫少用 RWMutex） |
| `sync.Map` | key 集合穩定、讀遠多於寫；或每個 goroutine 寫不同的 key |
| 只讓一個 goroutine 擁有 map，其他人用 channel 跟它溝通 | 狀態集中管理（actor 風格） |

> 只有「同時讀」是安全的；只要有一個在寫，其他人讀也不安全。

---

## 坑 4：slice 共用底層陣列 + append

```
seats := []string{"A1","A2","A3","A4"}   底層陣列：[A1][A2][A3][A4]
vip := seats[:2]                          vip 看到：[A1][A2]  但 cap = 4！
vip = append(vip, "VIP-加座")             cap 夠 → 直接寫進第 3 格
                                          底層陣列：[A1][A2][VIP-加座][A4]
                                          seats 的 A3 被蓋掉了
```

```
=== 4. slice 共用底層陣列 + append ===
❌ seats = [A1 A2 VIP-加座 A4]（A3 被蓋掉了！）
✅ seats = [A1 A2 A3 A4]，vip = [A1 A2 VIP-加座]
```

| 解法 | 寫法 |
|------|------|
| 完整切片運算式，把 cap 限制住 | `vip := seats[:2:2]` → append 時一定配置新陣列 |
| 直接複製 | `vip := slices.Clone(seats[:2])` |

> 同樣的坑也出現在「函式參數」：把 slice 傳進函式、函式裡 append，可能改到呼叫端的資料，也可能沒改到（取決於 cap）——這種「有時候會、有時候不會」最難 debug。

---

## 坑 5：defer 寫在迴圈裡

```go
// ❌ 1000 個檔案全部開著，直到函式結束才一起關
for _, path := range paths {
	f, _ := os.Open(path)
	defer f.Close()
}

// ✅ 每圈包成一個函式，defer 在每圈結束時就執行
for _, path := range paths {
	func() {
		f, _ := os.Open(path)
		defer f.Close()
	}()
}
```

```
=== 5. defer 寫在迴圈裡 ===
❌ 迴圈裡直接 defer：最多同時開著 1000 個檔案
✅ 每圈包一層函式 ：最多同時開著 1 個檔案
```

真實後果：`too many open files`、資料庫連線池耗盡（`rows.Close()` 被 defer 到最後）、交易（transaction）一直沒結束卡住鎖。

---

## 坑 6：range 拿到的是複製品

```go
orders := []Order{{ID: 1}, {ID: 2}, {ID: 3}}
for _, o := range orders {
	o.Paid = true // ❌ o 是複製品
}
for i := range orders {
	orders[i].Paid = true // ✅ 直接改 slice 裡的元素
}
```

```
=== 6. range 複製 struct 值 ===
❌ for _, o := range：[{ID:1 Paid:false Note:} {ID:2 Paid:false Note:} {ID:3 Paid:false Note:}]
✅ for i := range  ：[{ID:1 Paid:true Note:} {ID:2 Paid:true Note:} {ID:3 Paid:true Note:}]
```

- `map[string]Order` 也一樣：`m["a"].Paid = true` 根本編譯不過，要「取出 → 修改 → 放回」或改存 `map[string]*Order`
- struct 很大時，`for _, o := range` 每圈複製也有效能成本

---

## 坑 7：time.After 寫在迴圈裡

```go
for {
	select {
	case msg := <-ch:
		handle(msg)
	case <-time.After(5 * time.Second): // ❌ 每圈都建立一個新的 5 秒計時器
		log.Println("timeout")
	}
}
```

**問題一（語意）**：計時器每圈重新開始，只要 5 秒內有任何訊息，「逾時」就永遠不會觸發。你要的是「整體 5 秒」（用 `context.WithTimeout`）還是「閒置 5 秒」（用一個 Timer 每圈 `Reset`）？

**問題二（資源）**：

| 版本 | 行為 |
|------|------|
| Go 1.22 以前 | 還沒觸發的 Timer **不會被 GC**，高頻迴圈 × 長逾時 = 大量 Timer 累積到逾時才釋放 → 記憶體暴漲 |
| Go 1.23 以後 | 沒人引用的 Timer 可以被 GC 回收，不再累積；但**每圈配置**的成本還在 |

```
=== 7. time.After 寫在迴圈裡 ===
❌ 每圈 time.After  ：300070 次配置
✅ 重複使用同一個 Timer：0 次配置
```

```go
// ✅ 只建一個 Timer，每圈 Reset
timer := time.NewTimer(5 * time.Second)
defer timer.Stop()
for {
	timer.Reset(5 * time.Second) // Go 1.23+：Reset 保證不會收到舊的到期訊號
	select {
	case msg := <-ch:
		handle(msg)
	case <-timer.C:
		log.Println("idle timeout")
	}
}
```

> Go 1.23 的 Timer 改動跟 loop 變數一樣，看的是 **go.mod 的 `go` 版本**；也可以用 `GODEBUG=asynctimerchan=1` 切回舊行為。

---

## 坑 8：忘了關 resp.Body

```go
resp, err := http.Get(url)
if err != nil {
	return err
}
defer resp.Body.Close()      // ✅ 先檢查 err，再 defer Close
io.Copy(io.Discard, resp.Body) // 需要重用連線時，把 body 讀完
```

```
=== 8. 忘了關 resp.Body ===
❌ 20 個請求都不關 body ：goroutine 多了 60 個
✅ 20 個請求都讀完並關閉：goroutine 多了 3 個（只用一條連線）
```

為什麼是 60？每個沒關 body 的請求都佔住一條 TCP 連線，下一個請求只好開新的。每條連線在 **client 端有讀、寫兩個背景 goroutine**，在（同一個程序裡的）**測試 server 端有一個**，20 × 3 = 60。

- 只 `Close` 沒讀完：連線會被關掉而不是放回連線池，下次要重新握手（TLS 更貴）
- 讀完 + `Close`：連線回到池子，下一個請求直接重用
- `defer resp.Body.Close()` 一定要放在 `err` 檢查**之後**——`err != nil` 時 `resp` 可能是 nil

---

## 坑 9：string(int) 不是數字轉字串

```go
n := 65
string(n)          // "A"  ← 把 65 當成 Unicode 碼位
strconv.Itoa(n)    // "65" ✅
fmt.Sprint(n)      // "65" ✅（比較慢）
```

這個坑 `go vet` 會擋下來（所以 main.go 用 `string(rune(n))` 來展示同樣的效果）：

```
$ go vet vet1/main.go     # vet1/main.go 裡寫了 n := 65; fmt.Println(string(n))
vet1\main.go:7:14: conversion from int to string yields a string of one rune, not a string of digits
```

```
=== 9. string(int) ===
❌ string(rune(65)) = "A"（這就是 string(n) 會做的事）
✅ strconv.Itoa(65) = "65"
✅ fmt.Sprint(65)   = "65"（較慢，有配置）
```

---

## 在部落格 / 搶票專案中的應用

| 坑 | 專案裡可能出現的地方 |
|----|------------------|
| 1. nil interface | 如果哪天在 `pkg/apperror` 加一個自訂錯誤型別（例如 `*ValidationError`），usecase 裡寫 `var verr *ValidationError; ...; return verr`，handler 的 `if err != nil` 會永遠成立 → 每個請求都回錯誤。目前 `apperror.Wrap` 回傳的是 `error` 介面，沒有這個問題 |
| 2. loop 變數 | 舊版 Go 的 worker pool；或把 `for _, order := range orders { go process(&order) }` 移植到 go.mod < 1.22 的服務 |
| 3. map 併發寫入 | 想在部落格加一層記憶體快取（目前 `pkg/cache` 用的是 Redis）；搶票的冪等鍵儲存（`ticket-system/internal/idempotency/store.go` 用 `sync.Map`）、WebSocket hub 的連線表（`ticket-system/internal/ws/hub.go` 用 `sync.Mutex`）都是已經處理好的範例——任何 Gin handler 裡共用的 map 都是多個 goroutine 同時存取 |
| 4. slice append | 從一份「全部座位」切出「VIP 區」再 append 加座，覆寫到一般區的座位 |
| 5. defer 迴圈 | 批次匯出文章時逐筆開檔 / 逐筆 `db.Begin()` 再 defer `Rollback` |
| 6. range 複製 | 付款完成後 `for _, o := range orders { o.Status = "paid" }`，結果 DB 存回去的還是舊狀態 |
| 7. time.After | 支付 Worker 的 `select` 迴圈（`ticket-system/internal/worker/payment_worker.go`）如果加上逾時，要用 Timer + Reset 或 context |
| 8. resp.Body | 呼叫外部支付 API、Webhook 通知；忘了關會讓連線數和 goroutine 一路漲，第 36 課的 goroutine profile 會看到一堆 `readLoop` / `writeLoop` |
| 9. string(int) | 組 Redis key：`"ticket:" + string(id)` 會得到亂碼 key，快取永遠 miss |

## 對照 TypeScript

| 概念 | TypeScript / Node | Go |
|------|-----------|-----|
| 空值 | `null` / `undefined`，`=== null` 一定判斷得出來 | interface 有「有型別的 nil」，`!= nil` 不代表裡面有東西 |
| 迴圈變數捕獲 | `var`：共用一個；`let`：每圈一個 | Go 1.21-：像 `var`；Go 1.22+：像 `let` |
| 併發寫同一個 Map | 不可能（單執行緒） | 會 `fatal error`，要加鎖 |
| 切片 | `arr.slice()` 一定複製；只有 `TypedArray.subarray()` 共用 buffer | `s[a:b]` 共用底層陣列 |
| 迴圈取到的元素 | `for (const o of orders)` 拿到物件參考，改了會生效 | `for _, o := range` 拿到 struct 複製品，改了沒用 |
| 資源釋放綁定 | `try/finally`、`using`（TS 5.2）綁「區塊」 | `defer` 綁「函式」 |
| 迴圈裡的計時器 | `setTimeout` 不 `clearTimeout` 會一直留在 event loop | `time.After` 每圈配置新 Timer |
| HTTP body 沒讀 | `fetch`（undici）沒讀完 / 沒 `cancel()` 的 body 會讓連線不能重用 | 一樣，而且還會留下背景 goroutine |
| 數字轉字串 | `String(65)` → `"65"`；`String.fromCharCode(65)` → `"A"` | `strconv.Itoa(65)` → `"65"`；`string(rune(65))` → `"A"` |

```ts
// TS：這些在 JS 裡都「正常」
for (var i = 0; i < 3; i++) setTimeout(() => console.log(i)); // 3 3 3（var 的坑）
for (let i = 0; i < 3; i++) setTimeout(() => console.log(i)); // 0 1 2

const orders = [{ id: 1, paid: false }];
for (const o of orders) o.paid = true; // ✅ 會生效（物件是參考）

const seats = ["A1", "A2", "A3", "A4"];
const vip = seats.slice(0, 2);
vip.push("VIP-加座"); // seats 不受影響（slice 一定複製）

console.log(String(65)); // "65"
```

```go
// Go：同樣的直覺，結果不同
orders := []Order{{ID: 1}}
for _, o := range orders {
	o.Paid = true // ❌ 不會生效（struct 是值）
}

seats := []string{"A1", "A2", "A3", "A4"}
vip := seats[:2]
vip = append(vip, "VIP-加座") // ❌ seats[2] 被蓋掉（共用底層陣列）

fmt.Println(string(rune(65))) // "A"（string(65) 也是，go vet 會警告）
```

**心智轉換**：

- **「值」和「參考」要重新分類**：JS 只有原始值和物件參考兩種；Go 的 struct、陣列是值，slice、map、channel、指標、interface 是「帶有內部指標的小 header」。range、賦值、傳參數時複製的是什麼，要看型別。
- **單執行緒的保護傘沒了**：Node 裡共享的 `Map` 隨便改；Go 裡任何被多個 goroutine 碰到的 map 都要想「誰會同時寫」。把 `go test -race` 放進 CI。
- **資源生命週期要自己想清楚**：沒有 GC 會幫你關連線、關檔案、停計時器。`defer` 是好工具，但它跟的是「函式」。
- **工具會幫忙，但不是全部**：`go vet` 預設就會跑（`go test` 也會自動跑一部分），再加上 `staticcheck`、`golangci-lint`（含 `bodyclose`）能抓到更多。

## 常見問題

### Q：怎麼判斷一個 interface 裡面是不是 nil 指標？

一般不需要——正確做法是從源頭避免（`return nil`）。真的要判斷可以用 `reflect.ValueOf(err).IsNil()`（要先確認 Kind 是指標類），但這通常代表 API 設計有問題。

### Q：Go 1.22 的 loop 變數改動會讓程式變慢嗎？

幾乎不會。編譯器只在變數真的被捕獲（閉包、取位址）時才為每圈建立新變數，沒被捕獲時跟以前一樣。

### Q：map 併發「讀」安全嗎？

只有讀、沒有任何寫入時是安全的（例如程式啟動時建好、之後只讀的設定表）。只要有一個 goroutine 會寫，所有讀寫都要加鎖。

### Q：slice 傳進函式，到底會不會改到原本的？

**改元素**（`s[0] = x`）一定會改到（共用陣列）；**append** 要看 cap：cap 夠就寫進共用陣列（呼叫端的 len 沒變，所以「看起來」沒變，但陣列內容變了），cap 不夠就配置新陣列（完全不影響呼叫端）。要讓呼叫端看到 append 的結果，函式必須回傳新的 slice。

### Q：`resp.Body` 一定要讀完嗎？

要重用連線的話要。如果 body 很大又不需要，可以 `io.CopyN(io.Discard, resp.Body, 4096)` 讀一小段就關掉，讓連線被關閉而不是硬讀完。

## 練習

1. 在 `validateBad` 的呼叫端加一行 `if e, ok := err.(*MyError); ok && e == nil { ... }`，印出「這是一個包著 nil 的 error」，體會 interface 的兩個欄位。
2. 把 main.go 的 `seats[:2:2]` 改回 `seats[:2]`，再把 `seats` 的初始化改成 `make([]string, 4, 4)` 之後只用前 2 格（`seats[:2]`），append 會不會蓋掉？為什麼？
3. 在本機另外建一個資料夾、`go mod init demo`，把 go.mod 的 `go` 版本改成 `1.21`，貼上坑 2 的程式碼，觀察輸出跟 `go vet` 的警告。
4. 寫一個會造成 map 併發寫入的小程式，分別用 `go run` 和 `go run -race` 執行，比較兩者的輸出。（另開資料夾，不要放進這個 repo）
5. 找出部落格或搶票專案中所有 `http.Get` / `client.Do` 的地方（`grep -rn "client.Do\|http.Get"`），檢查是否都有正確關閉 body。

## 下一課預告

**第四十七課：事故演練 — Goroutine 洩漏** —— 這課的坑 7、坑 8 都會「留下東西」：計時器、連線、背景 goroutine。下一課我們把它放大成一次真實事故：服務的記憶體和 goroutine 數一路往上漲，你要用 pprof、`runtime.NumGoroutine` 和這幾課學到的底層知識，一步步找出是誰在洩漏、為什麼洩漏、怎麼修。
