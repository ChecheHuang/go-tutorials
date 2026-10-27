# 第四十五課：逃逸分析與記憶體配置（Escape Analysis）

> **一句話總結**：變數放 stack 還是 heap 是編譯器用「逃逸分析」決定的——放 stack 幾乎免費、函式結束自動消失；逃逸到 heap 就要等 GC 來收。用 `go build -gcflags=-m` 看它的決定，用 benchmark 的 `allocs/op` 驗證你的優化。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟡 中級工程師 | 知道 stack / heap 的差別、預先配置 slice 容量、用 `strings.Builder` |
| 🔴 資深工程師 | **必備**：讀得懂 `-gcflags=-m`、知道哪些寫法會逃逸、能用 `allocs/op` 證明優化有效 |
| 🏢 SRE/效能工程師 | 在熱路徑上把 allocs/op 壓到最低、正確使用 `sync.Pool` |

## 你會學到什麼？

- stack 和 heap 的差別，為什麼 heap 配置比較貴
- 逃逸分析的規則：編譯器什麼時候「不得不」把變數放 heap
- 四種最常見的逃逸原因：回傳指標、存進 interface、閉包捕獲、大小未知的 slice
- `go build -gcflags=-m` 輸出逐行怎麼讀（含 `-m=2` 看原因）
- 減少配置的技巧：預先配置容量、`strings.Builder`、string ↔ []byte 免複製寫法、`sync.Pool`
- 在 `main` 裡用 `testing.Benchmark` 直接量 `allocs/op`

## 執行方式

```bash
# 直接執行：在 main 裡跑 benchmark，印出 ns/op、B/op、allocs/op 比較表
go run ./tutorials/45-escape-analysis

# 看編譯器的逃逸分析結果（-o /dev/null：只要分析訊息，不要留下執行檔）
go build -gcflags=-m -o /dev/null ./tutorials/45-escape-analysis

# 看「為什麼」逃逸（輸出很多，建議 grep）
go build -gcflags=-m=2 -o /dev/null ./tutorials/45-escape-analysis 2>&1 | grep -A4 "escapes to heap in"

# 關掉 inline 再看（-l），結果更貼近「每個函式單獨分析」
go build -gcflags='-m -l' -o /dev/null ./tutorials/45-escape-analysis

# Windows PowerShell：把 /dev/null 換成 NUL
go build -gcflags=-m -o NUL ./tutorials/45-escape-analysis
```

> 不加 `-o` 的話，`go build` 會在目前目錄留下一個 `45-escape-analysis`（Windows 是 `.exe`）執行檔。

## 生活比喻：美勞教室

```
桌上的小盤子      ：stack —— 這堂課自己用，下課鈴響自動收掉，不用人整理
送進烤窯的作品    ：heap —— 下課後還要留著，最後要工友（GC）來整理
「作品要帶回家」  ：逃逸 —— 東西要活得比這堂課久，只能送去烤窯
老師在上課前判斷  ：逃逸分析 —— 編譯時決定，不是執行時
共用調色盤回收箱  ：sync.Pool —— 用完洗一洗放回去，下一個人直接拿
```

## stack vs heap

| | stack | heap |
|---|---|---|
| 誰管理 | 編譯器：函式進入時挪出空間、回傳時整塊丟掉 | runtime 配置器 + GC |
| 配置成本 | 幾乎為 0（移動 stack pointer） | 要找空位、可能要搶鎖、要清零 |
| 回收成本 | 0 | 要等 GC 標記、清除 |
| 對 GC 的影響 | 無 | 每個物件都增加 GC 工作量（第 44 課） |
| 什麼東西放這 | 不會活得比函式久的區域變數 | 「可能」活得比函式久的東西 |

> 每個 goroutine 有自己的 stack（起始幾 KB，會自動長大縮小），所以 stack 上的東西不用擔心併發問題。

## 逃逸分析的核心規則

編譯器只問一個問題：**「這個值在函式回傳後，還有沒有可能被別人用到？」**

- 證明「不可能」→ 放 stack
- 證明不了 → 保守起見放 heap（逃逸）

另外兩條硬規則：

- 太大的東西（隱式宣告超過 64KB，例如 `make([]byte, 100_000)`）直接放 heap
- 編譯時不知道大小的東西，stack frame 沒辦法預留空間（但 Go 1.25+ 有例外，見下面）

## 四種常見的逃逸原因

main.go 第 1 段的實測結果（`testing.Benchmark`，每個跑約 100ms）：

```
--- 回傳值 vs 回傳指標 ---
     ns/op     B/op  allocs/op  名稱
       2.4        0          0  newPointValue（回傳值）
      28.0       16          1  newPointPtr（回傳指標）

--- 存進 interface ---
     ns/op     B/op  allocs/op  名稱
      17.3        8          1  storeInInterface(1000)
       3.6        0          0  storeInInterface(7)（0～255 特例）

--- 閉包捕獲 ---
     ns/op     B/op  allocs/op  名稱
      56.0       24          2  makeCounter（閉包被回傳）
       5.3        0          0  sumWithClosure（閉包只在內部用）

--- slice 大小已知 vs 未知 ---
     ns/op     B/op  allocs/op  名稱
      32.5        0          0  fixedSlice（make 常數 128）
     198.0     1024          1  dynamicSlice（make 變數 n=128）
       2.0        0          0  dynamicSlice（make 變數 n=4）
```

### 1. 回傳指標

```go
func newPointPtr(x, y int) *Point {
	p := Point{X: x, Y: y} // moved to heap: p
	return &p              // 位址被交出去了，p 必須活得比函式久
}
```

> 💡 回傳指標**不一定**會逃逸：如果函式被 inline 進呼叫端，而呼叫端沒有再把指標傳出去，編譯器可能把它留在呼叫端的 stack 上。main.go 用 `//go:noinline` 擋掉 inline，才能穩定看到逃逸。

### 2. 存進 interface

```go
var sinkAny any
func storeInInterface(n int) {
	sinkAny = n // n escapes to heap：interface 需要一個「指向資料的指標」，值被裝箱到 heap
}
```

`fmt.Println(x)` 的參數是 `...any`，這也是為什麼 `fmt` 系列函式常常有配置。runtime 對 0～255 的小整數、單一 byte 的值有內建的靜態表，所以 `storeInInterface(7)` 是 0 allocs。

### 3. 閉包捕獲

```go
func makeCounter() func() int {
	count := 0          // moved to heap: count
	return func() int { // func literal escapes to heap
		count++
		return count
	}
}
```

閉包被回傳，它捕獲的 `count` 就必須跟著活下去。反過來，閉包只在函式內部呼叫（`sumWithClosure`）就不會逃逸，甚至會被 inline 掉。

### 4. 大小未知的 slice

```go
buf := make([]int, 128) // 常數大小 → does not escape → stack
buf := make([]int, n)   // 變數大小 → 執行期才知道
```

> ⚠️ **Go 1.25 的改變**：以前 `make([]int, n)` 一律 `escapes to heap`。Go 1.25 起，編譯器會在 stack 上預留一塊 **32 bytes** 的小緩衝，執行時 `n` 夠小就用它，所以 `-m` 會顯示 `does not escape`。但 `n=128`（1024 bytes）放不下，**執行時仍然向 heap 要** → allocs/op 還是 1。**`does not escape` 不等於一定 0 配置**，最終還是要靠 benchmark 驗證。

## 讀懂 `go build -gcflags=-m`

```bash
go build -gcflags=-m -o /dev/null ./tutorials/45-escape-analysis
```

實際輸出（Go 1.26、Windows，節錄跟上面函式有關的行）：

```
# blog-api/tutorials/45-escape-analysis
tutorials\45-escape-analysis/main.go:75:9: can inline makeCounter.func1
tutorials\45-escape-analysis/main.go:86:9: can inline sumWithClosure.func1
tutorials\45-escape-analysis/main.go:88:6: inlining call to sumWithClosure.func1
tutorials\45-escape-analysis/main.go:56:2: moved to heap: p
tutorials\45-escape-analysis/main.go:67:12: n escapes to heap
tutorials\45-escape-analysis/main.go:74:2: moved to heap: count
tutorials\45-escape-analysis/main.go:75:9: func literal escapes to heap
tutorials\45-escape-analysis/main.go:97:13: make([]int, 128) does not escape
tutorials\45-escape-analysis/main.go:115:13: make([]int, n) does not escape
tutorials\45-escape-analysis/main.go:132:13: append escapes to heap
tutorials\45-escape-analysis/main.go:141:11: make([]int, 0, n) escapes to heap
tutorials\45-escape-analysis/main.go:178:14: string(key) escapes to heap
tutorials\45-escape-analysis/main.go:190:28: string(key) does not escape
tutorials\45-escape-analysis/main.go:202:12: new(bytes.Buffer) escapes to heap
```

| 訊息 | 意思 |
|------|------|
| `moved to heap: p` | 區域變數 `p` 本來應該在 stack，因為逃逸被搬到 heap（通常是因為取了位址 `&p`） |
| `n escapes to heap` | 這個**值**被複製到 heap（常見於轉成 interface） |
| `func literal escapes to heap` | 閉包本身（含捕獲的變數）配置在 heap |
| `make(...) does not escape` | 留在 stack（但動態大小的見上面警告） |
| `append escapes to heap` | append 擴容時新配置的陣列在 heap |
| `leaking param: b` | 參數 `b` 會「流出」這個函式（例如被存起來或回傳），呼叫端傳進來的東西可能因此逃逸 |
| `leaking param content: cases` | 參數本身沒流出，但它**指向的內容**流出了 |
| `... argument does not escape` | 傳給 variadic 參數（如 `fmt.Printf`）的那個 slice 沒逃逸 |
| `can inline f` / `inlining call to f` | 函式夠小可以內聯；inline 之後逃逸分析會在呼叫端重新做，結果可能不同 |

想知道**為什麼**逃逸，用 `-m=2`：

```bash
go build -gcflags=-m=2 -o /dev/null ./tutorials/45-escape-analysis 2>&1 | grep -B4 "moved to heap: p$"
```

```
tutorials\45-escape-analysis/main.go:56:2: p escapes to heap in newPointPtr:
tutorials\45-escape-analysis/main.go:56:2:   flow: ~r0 ← &p:
tutorials\45-escape-analysis/main.go:56:2:     from &p (address-of) at tutorials\45-escape-analysis/main.go:57:9
tutorials\45-escape-analysis/main.go:56:2:     from return &p (return) at tutorials\45-escape-analysis/main.go:57:2
tutorials\45-escape-analysis/main.go:56:2: moved to heap: p
```

讀法：`p` 被取位址（`&p`）→ 流向回傳值 `~r0`（第一個回傳值的內部名稱）→ 回傳值活得比函式久 → 搬到 heap。

> 在 macOS / Linux 上路徑會是 `tutorials/45-escape-analysis/main.go`，格式相同。

## 減少配置的技巧

main.go 第 2 段：

```
--- slice 預先配置容量（1000 個元素） ---
     ns/op     B/op  allocs/op  名稱
   11847.8    25153          9  appendNoCap
    5301.9     8192          1  appendWithCap

--- 字串串接（100 個數字） ---
     ns/op     B/op  allocs/op  名稱
    7820.4     9744         99  concatPlus（+=）
     774.2      320          1  concatBuilder（Builder+Grow）

--- string ↔ []byte 轉換 ---
     ns/op     B/op  allocs/op  名稱
      42.3       16          1  lookupWithCopy（k := string(b)）
      12.8        0          0  lookupNoCopy（m[string(b)]）

--- sync.Pool 重複使用 buffer ---
     ns/op     B/op  allocs/op  名稱
    1129.5      496          4  renderNoPool
     717.6        0          0  renderWithPool
```

### 1. slice 預先配置容量

```go
s := make([]int, 0, n) // 知道大概要放幾個，就先要好容量
```

沒給容量時，append 會在容量不夠時配置新陣列並複製（小 slice 約 2 倍成長，大 slice 約 1.25 倍）。1000 個元素要擴容 9 次，總共配置了 25KB（最後只用 8KB）。

### 2. `strings.Builder`

Go 字串不可變，`s += x` 每次都配置新字串並複製全部內容 → O(n²)。`strings.Builder` 內部是 `[]byte`，最後 `String()` **不複製**直接轉成字串；再加上 `Grow` 預估長度，通常只配置一次。

### 3. string ↔ []byte 轉換

`string(b)` 和 `[]byte(s)` 一般都要**複製**一份（因為 string 不可變，[]byte 可變）。但編譯器認得幾種「轉完馬上用掉」的寫法，不會配置：

| 寫法 | 會配置嗎 |
|------|---------|
| `m[string(b)]`（map 查詢） | ❌ 不會 |
| `string(b) == "abc"`（比較） | ❌ 不會 |
| `for i, c := range []byte(s)` | ❌ 不會 |
| `"prefix" + string(b)`（結果再被用掉） | 轉換本身不另外配置，但串接結果要配置 |
| `k := string(b); 存起來` | ✅ 會 |
| 很短（≤ 32 bytes）且不逃逸的轉換 | 通常用 stack 上的小緩衝，不會配置 |

真的需要零複製（而且保證不會再修改原本的 bytes）時，可以用 `unsafe.String(&b[0], len(b))`——但這是 `unsafe`，用錯會讓「不可變」的字串被改掉，除非 profile 證明這裡是瓶頸，否則別用。

### 4. `sync.Pool`

```go
var bufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

buf := bufPool.Get().(*bytes.Buffer)
buf.Reset()          // ⚠️ 一定要清空，上一個人留下的內容還在
defer bufPool.Put(buf)
```

| 注意事項 | 說明 |
|---------|------|
| Pool 裡的東西**隨時可能被 GC 清掉** | 它是快取，不是連線池；不能拿來放「一定要留著」的東西 |
| 拿出來先 `Reset` | 否則會讀到上一個使用者的資料（資安問題！） |
| `Put` 之後就不能再用 | 別人可能已經拿走了 |
| 別放太大的物件 | 一個請求把 buffer 撐到 10MB 再放回去，之後所有人都拿到 10MB 的 buffer。可以在 `Put` 前檢查 `buf.Cap()`，太大就丟掉 |
| 適合 | 短命、頻繁建立、大小相近的物件：`bytes.Buffer`、編碼器、暫存 slice |

## 用 `testing.Benchmark` 在 main 裡驗證

不想另外寫 `_test.go` 時，可以在 `main` 裡直接跑 benchmark：

```go
testing.Init()                           // 註冊 testing 的旗標
_ = flag.Set("test.benchtime", "100ms")  // 每個 benchmark 跑 100ms（預設 1 秒）

r := testing.Benchmark(func(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {          // Go 1.24+：取代 for i := 0; i < b.N; i++
		sink = newPointPtr(1, 2)
	}
})
fmt.Println(r.AllocsPerOp(), r.AllocedBytesPerOp())
```

正式專案還是建議寫在 `_test.go`，用 `go test -bench=. -benchmem` 跑（第 22 課）。

> ⚠️ benchmark 裡的結果一定要「被用掉」（存到全域變數 `sink`），否則編譯器可能把整個呼叫優化掉，量到假的 0 ns/op。

## 在部落格 / 搶票專案中的應用

| 場景 | 怎麼套用 |
|------|---------|
| **部落格文章列表**（`internal/usecase/article_usecase.go` 的 `GetAll` 回傳 `[]domain.Article`） | 要轉換成回應 DTO 時，已知筆數就 `make([]ArticleResponse, 0, len(articles))`；回應很大時用 `json.NewEncoder(w).Encode` 直接寫出去，不要先 `json.Marshal` 成 `[]byte` 再寫 |
| **搶票的庫存查詢** | 熱路徑上 `log.Printf("%v", order)` 之類的 `any` 參數會讓 `order` 逃逸；用 `slog` 的型別化屬性（`slog.Int`、`slog.String`）並在 level 不夠時直接跳過 |
| **Redis key 組裝**（第 26 課） | `"ticket:" + strconv.Itoa(id)` 比 `fmt.Sprintf("ticket:%d", id)` 少一次 interface 裝箱 |
| **WAL 序列化**（`ticket-system/internal/wal/wal.go`） | 每筆 entry 都要編碼成 bytes 再寫檔 → `bytes.Buffer` 放進 `sync.Pool` 重用 |
| **Repository 回傳 `*Entity` 還是 `Entity`** | 小 struct（幾十 bytes）回傳值通常更快、0 allocs；大 struct 或需要共享修改時才回傳指標。不確定就 benchmark |

> **優化順序永遠是**：先用 pprof 的 `alloc_space` / `alloc_objects`（第 36 課）找出配置最多的地方 → 用 `-gcflags=-m` 看為什麼逃逸 → 改寫 → 用 `allocs/op` 證明有改善。不要在沒有數據的地方犧牲可讀性。

## 對照 TypeScript

| 概念 | TypeScript / Node（V8） | Go |
|------|-----------|-----|
| 物件放哪裡 | 幾乎所有物件都在 heap（小整數 Smi 例外，直接存在值裡） | 編譯器決定：不逃逸就放 stack |
| 逃逸分析 | **有**，但是 TurboFan JIT 在執行期做的（不逃逸的物件做「純量替換」），你無法查詢、無法保證，函式被 deopt 後就失效 | 編譯期決定，`-gcflags=-m` 可以看，每次編譯結果一致 |
| 值型別 | 沒有（物件一律是參考；`{x, y}` 一定是 heap 物件） | `struct` 是值，可以整個放 stack、整個複製 |
| 字串串接 | `+=` 用 rope（ConsString）延後複製，通常不慢 | `+=` 每次複製，要用 `strings.Builder` |
| 陣列預先配置 | `new Array(n)` 會建立 holey array，有時反而變慢；通常直接 push | `make([]T, 0, n)` 是標準做法 |
| 字串 ↔ 位元組 | `TextEncoder` / `TextDecoder`、`Buffer.from(str)`，一定複製 | `[]byte(s)` / `string(b)` 一般複製，但有編譯器免複製特例 |
| 物件池 | 沒有內建；自己寫陣列當 pool | `sync.Pool`（跟 GC 整合，GC 時會被清掉部分） |
| 量配置次數 | 沒有直接對應 allocs/op；看 `--trace-gc`、heap snapshot、DevTools Allocation sampling | `testing.B.ReportAllocs()`、`-benchmem` |

```ts
// TS：你寫不出「保證不配置」的程式碼——要不要配置、放哪裡由 V8 在執行期決定
function newPoint(x: number, y: number) {
  return { x, y }; // 一定是 heap 物件；TurboFan 可能優化掉，但你沒辦法確認
}

let s = "";
for (let i = 0; i < 100; i++) s += i; // V8 用 rope，通常沒事
```

```go
// Go：同樣的意圖，你可以選擇、也可以驗證
func newPoint(x, y int) Point { return Point{x, y} }   // 回傳值：0 allocs
func newPointPtr(x, y int) *Point { return &Point{x, y} } // 回傳指標：可能 1 alloc（-gcflags=-m 告訴你）

var b strings.Builder
b.Grow(300)
for i := 0; i < 100; i++ {
	b.WriteString(strconv.Itoa(i))
}
s := b.String() // 1 alloc
```

**心智轉換**：

- **JS 裡「建一個物件」是零思考的動作，Go 裡值得想一下**：要回傳值還是指標？要存成 `any` 嗎？這些選擇直接決定 heap 配置次數，進而決定 GC 壓力（第 44 課）。
- **指標不是「比較快」的同義詞**。從 JS「物件都是參考」的直覺出發，很容易到處用 `*T`；但在 Go，小 struct 傳值常常更快（不逃逸、對 CPU 快取友善）。
- **你可以「問編譯器」**：V8 的優化是黑盒子，Go 的 `-gcflags=-m` 每行都講清楚。養成「改完熱路徑 → 看 `-m` → 跑 `-benchmem`」的習慣。
- **但不要過度優化**：可讀性 > 0 allocs。只在 profile 證明是熱點的地方做這些事。

## 常見問題

### Q：`moved to heap` 和 `escapes to heap` 有什麼差別？

`moved to heap: x` 是指**變數本身**（通常是因為被取位址 `&x`）被搬到 heap；`x escapes to heap` 是指**這個值**被複製到 heap 上（常見於轉成 interface、傳給會存起來的函式）。兩者結果一樣：產生一次 heap 配置。

### Q：為什麼我加了 `//go:noinline` 結果就不一樣？

inline 之後，被呼叫的函式程式碼會「貼進」呼叫端，逃逸分析在呼叫端重做——原本「回傳指標」的值，在呼叫端可能根本沒逃逸。所以同一個函式在不同呼叫點的配置行為可能不同。`//go:noinline` 只該用在示範或 benchmark，正式程式碼讓編譯器自己決定。

### Q：`sync.Pool` 一定比較快嗎？

不一定。Pool 本身有成本（per-P 的快取、偶爾要跨 P 偷），物件很小（例如幾十 bytes）時，直接配置可能更快。main.go 的例子之所以有效，是因為 `bytes.Buffer` 要反覆長大，Pool 省掉的是「一次 new + 多次擴容」。一樣：benchmark 說了算。

### Q：goroutine 會讓變數逃逸嗎？

會。`go func() { use(x) }()` 中被捕獲的 `x` 要活得比目前函式久（goroutine 可能還沒開始跑），所以會逃逸到 heap。

### Q：`-gcflags=-m` 只看我自己的套件嗎？

`-gcflags=-m` 只套用到命令列指定的套件。想看所有依賴套件：`-gcflags='all=-m'`（輸出會非常多）。

## 練習

1. 執行 `go build -gcflags=-m -o /dev/null ./tutorials/45-escape-analysis`，把 `newPointPtr` 上方的 `//go:noinline` 拿掉，重新執行，`moved to heap: p` 還在嗎？`go run` 時 `newPointPtr` 的 allocs/op 變成多少？解釋原因。
2. 把 `dynamicSlice(4)` 改成 `dynamicSlice(5)`，allocs/op 會變嗎？用「32 bytes 小緩衝」解釋。
3. 為部落格的 `GET /articles` handler 寫一個 benchmark，用 `-benchmem` 量 allocs/op，然後嘗試至少一種本課的技巧把它降下來。
4. 寫一個 `sync.Pool` 的錯誤示範：`Get` 之後忘了 `Reset`，證明第二個使用者會讀到第一個使用者的資料。
5. 比較 `fmt.Sprintf("ticket:%d", id)`、`"ticket:" + strconv.Itoa(id)`、`strconv.AppendInt` 三種寫法的 allocs/op。

## 下一課預告

**第四十六課：Go 常見陷阱（Go Gotchas）** —— 前三課看的是 runtime 的「內部機制」，下一課是這些機制在日常寫程式時挖的坑：interface 包著 nil 卻不等於 nil、slice 共用底層陣列被 append 覆寫、map 併發寫入直接讓程式掛掉、忘了關 `resp.Body` 讓連線越積越多……每一個都附上重現程式和正確寫法。
