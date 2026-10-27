# 第一課：變數與型別（Variables & Types）

> **一句話總結**：變數就是「有名字的盒子」，型別就是「盒子裡能放什麼」。

> 🧸 想先用故事直覺理解這章？看 [STORY.md](./STORY.md)（小學生都懂的比喻版）。

## 適合哪個階段的工程師？

| 階段 | 說明 |
|------|------|
| 🟢 初學者 | **入門必修**：所有程式設計的基礎，第一課 |
| 🟡 中級工程師 | 複習 Go 與其他語言的型別差異（值型別/指標型別） |

## 你會學到什麼？

- 什麼是變數？什麼是型別？為什麼需要它們？
- Go 語言的 4 種基本型別：`string`、`int`、`float64`、`bool`
- 3 種建立變數的方法（`var`、`var` 省略型別、`:=`）
- 零值是什麼？為什麼 Go 要有這個設計？
- `fmt` 套件怎麼用？怎麼把東西印到螢幕上？
- Go 的整數家族：`int`、`uint`、`int8`、`int64` 差在哪？

## 執行方式

```bash
go run ./tutorials/01-variables-types
```

## 用生活來理解

### 變數 = 盒子

想像你有很多盒子，每個盒子上都有**名字**：

```
┌──────────┐  ┌──────────┐  ┌──────────┐
│  name    │  │   age    │  │  height  │
│ "Alice"  │  │   25     │  │  165.5   │
│ (文字)   │  │ (整數)   │  │ (小數)   │
└──────────┘  └──────────┘  └──────────┘
```

- **變數名稱**（name、age）= 盒子上的標籤
- **值**（"Alice"、25）= 盒子裡裝的東西
- **型別**（string、int）= 這個盒子「只能裝什麼」

### 型別 = 盒子的規格

Go 是「靜態型別」語言，意思是：**每個盒子在建立時就要決定它能裝什麼**，而且之後不能改。

- `string` 盒子只能裝文字
- `int` 盒子只能裝整數
- 你不能把文字塞進 `int` 盒子裡（Go 會在編譯時就告訴你錯了）

這跟 JavaScript、Python 不一樣——它們的盒子什麼都能裝（動態型別）。

## Go 的 4 種基本型別

| 型別 | 中文 | 能裝什麼 | 範例 | 零值 |
|------|------|----------|------|------|
| `string` | 字串 | 文字 | `"hello"`、`"你好"` | `""`（空字串） |
| `int` | 整數 | 沒有小數點的數字 | `42`、`-10`、`0` | `0` |
| `float64` | 浮點數 | 有小數點的數字 | `3.14`、`165.5` | `0` |
| `bool` | 布林 | 只有「是」或「否」 | `true`、`false` | `false` |

> **為什麼叫 float64？**
> "float" 是浮點數（floating point），"64" 代表用 64 個位元來儲存，精度比較高。另外還有 `float32`（32 位元，精度較低），但一般都用 `float64`。

## 三種建立變數的方法

```go
// 方法 1：var + 型別（最完整，像填表格一樣每格都填）
var name string = "Alice"

// 方法 2：var + 省略型別（Go 會看值自動判斷型別）
var name = "Alice"

// 方法 3：:=（最常用！最簡潔！只能在函式裡面用）
name := "Alice"
```

### 什麼時候用哪一種？

| 情境 | 建議用法 | 原因 |
|------|---------|------|
| 在函式裡面宣告 | `:=` | 最簡潔，Go 工程師最常用 |
| 在函式外面宣告（全域） | `var` | `:=` 不能在函式外面用 |
| 只宣告不給值（要用零值） | `var x int` | `:=` 一定要給值 |
| 一次宣告很多個 | `var ( ... )` | 用小括號包起來比較整齊 |

## 零值（Zero Value）

```go
var x int    // x 自動是 0
var s string // s 自動是 ""
var b bool   // b 自動是 false
```

> **為什麼 Go 要有零值？**
> 很多語言（如 C）如果你宣告了變數但沒給值，裡面會是「亂七八糟的垃圾資料」，這很危險。Go 的設計者認為：**每個變數從出生的那一刻起，就應該有一個安全、可預測的值**。所以 Go 會自動幫你填入零值。

## Go 的整數家族

Go 不是只有一種 `int`，它有一整個家族：

### 有號整數（可以是負數）

| 型別 | 能存的範圍 | 佔多少記憶體 |
|------|-----------|------------|
| `int8` | -128 ~ 127 | 1 byte |
| `int16` | -32,768 ~ 32,767 | 2 bytes |
| `int32` | 約 -21 億 ~ 21 億 | 4 bytes |
| `int64` | 超級大的數字 | 8 bytes |
| `int` | 跟電腦位元數一樣（通常 = int64） | 4 或 8 bytes |

### 無號整數（只能是 0 或正數）

| 型別 | 能存的範圍 | 佔多少記憶體 |
|------|-----------|------------|
| `uint8`（= `byte`） | 0 ~ 255 | 1 byte |
| `uint16` | 0 ~ 65,535 | 2 bytes |
| `uint32` | 0 ~ 約 42 億 | 4 bytes |
| `uint64` | 超級大的正數 | 8 bytes |
| `uint` | 跟電腦位元數一樣（通常 = uint64） | 4 或 8 bytes |

> **在部落格專案中**，資料庫的 ID 用 `uint`（無號整數），因為 ID 不可能是負數。
> 你會在 `internal/domain/user.go` 看到 `ID uint`。

## fmt 套件——你的第一個好朋友

`fmt`（讀作 "fumpt"）是 Go 內建的「格式化輸入輸出」套件。

### 三個最重要的函式

| 函式 | 功能 | 會不會印到螢幕 | 會不會換行 |
|------|------|--------------|-----------|
| `fmt.Println(...)` | 印出來 | 會 | 會自動換行 |
| `fmt.Printf(...)` | 格式化印出 | 會 | 不會（要自己加 `\n`） |
| `fmt.Sprintf(...)` | 格式化成字串 | 不會（回傳字串） | — |

### Printf 的佔位符（像填空題）

```go
name := "Alice"
age := 25

// %s 會被 name 的值取代，%d 會被 age 的值取代
fmt.Printf("我叫 %s，今年 %d 歲\n", name, age)
// 印出：我叫 Alice，今年 25 歲
```

| 佔位符 | 用途 | 範例 |
|--------|------|------|
| `%s` | 字串（string） | `fmt.Printf("%s", "hello")` → `hello` |
| `%d` | 整數（decimal） | `fmt.Printf("%d", 42)` → `42` |
| `%f` | 浮點數（float） | `fmt.Printf("%f", 3.14)` → `3.140000` |
| `%.2f` | 浮點數（小數 2 位） | `fmt.Printf("%.2f", 3.14)` → `3.14` |
| `%v` | 任何型別都行（value） | `fmt.Printf("%v", true)` → `true` |
| `%T` | 印出型別名稱（Type） | `fmt.Printf("%T", 42)` → `int` |
| `%t` | 布林值 | `fmt.Printf("%t", true)` → `true` |
| `\n` | 換行 | — |

## 在部落格專案中的應用

### domain/user.go 中的 User 結構

```go
type User struct {
    ID        uint      // uint = 無號整數，因為 ID 不會是負數
    Username  string    // string = 文字
    Email     string
    Password  string
    CreatedAt time.Time // time.Time 是時間型別（之後會學到）
}
```

### domain/article.go 中的請求結構

```go
type CreateArticleRequest struct {
    Title   string `json:"title" binding:"required"`
    Content string `json:"content" binding:"required"`
}
// → string 型別搭配 struct tag（第 13 課會詳細教）
```

## 對照 TypeScript

| 概念 | TypeScript | Go |
|------|-----------|-----|
| 宣告可變變數 | `let age = 25` | `age := 25` / `var age = 25` |
| 宣告常數 | `const appName = "Blog"` | `const appName = "Blog"` |
| 明寫型別 | `let age: number = 25` | `var age int = 25`（型別寫在名字**後面**） |
| 數字型別 | 只有 `number`（全是 64 位元浮點數） | `int`、`int8`…`int64`、`uint`、`float64`… |
| 字串 / 布林 | `string` / `boolean` | `string` / `bool` |
| 沒給值的變數 | `undefined` | **零值**：`0`、`""`、`false` |
| 型別轉換 | `Number("42")`、`String(42)`、常常自動轉 | `float64(x)`、`strconv.Itoa(x)`，**絕不自動轉** |
| 印出 | `console.log(...)` | `fmt.Println(...)` |
| 模板字串 | `` `我叫 ${name}` `` | `fmt.Sprintf("我叫 %s", name)` |
| 查型別 | `typeof x` | `fmt.Printf("%T", x)` |

```ts
// TS：let / const，number 一種打天下，沒給值是 undefined
let age: number = 25;
const appName = "Blog API";
let count: number;            // undefined（strict 模式下用之前會報錯）
const total = age + 0.5;      // number + number，沒問題
console.log(`我叫 ${appName}，${age} 歲`);
```

```go
// Go：型別寫在後面，整數和小數是不同型別，沒給值是零值
var age int = 25
const appName = "Blog API"
var count int                       // 0，可以直接用
total := float64(age) + 0.5         // int 和 float64 不能直接相加，要明確轉換
fmt.Printf("我叫 %s，%d 歲\n", appName, age)
```

**心智轉換**：

- **`:=` 不是 `const`**。Go 的 `:=` 相當於 TS 的 `let`（可以再改值）；真的不能改才用 `const`。而且 Go 的 `const` 只能放編譯期就知道的值（數字、字串、布林），不能像 TS 一樣 `const user = { ... }`。
- **TS 的 `number` 在 Go 裡分家了**。`25` 和 `25.5` 是不同型別，`int + float64` 會編譯失敗。剛開始一定會撞到，習慣就好。
- **沒有 `undefined` / `null` 的困擾**。Go 的基本型別永遠有值（零值），`var s string` 一定是 `""`，不需要 `s ?? ""`。

## 常見問題

### Q: `:=` 和 `=` 有什麼不同？
- `:=` 是「**建立**新變數 + 賦值」（第一次用）
- `=` 是「**更新**已存在的變數」（之後要改值時用）

```go
name := "Alice"  // 建立新變數 name
name = "Bob"     // 更新 name 的值（注意：沒有冒號）
```

### Q: 為什麼 Go 不自動轉型別？
Go 的設計哲學是「**明確大於隱含**」。自動轉換可能導致難以發現的 bug（例如 int 轉 float 時精度遺失）。強制你手動轉換，讓每次轉換都是「有意識的決定」。

### Q: `var` 和 `const` 的差別？
- `var` 宣告的變數**可以改值**
- `const` 宣告的常數**不能改值**（改了會編譯錯誤）

## 練習題

1. **基礎題**：用 `:=` 建立 `temperature` 變數，值為 `36.5`，然後用 `fmt.Printf` 印出「目前體溫：36.5 度」
2. **觀察題**：試試把 `int` 直接賦值給 `float64` 變數，看看 Go 會給你什麼錯誤訊息
3. **思考題**：為什麼 `string` 的零值是 `""`（空字串）而不是 `nil`（空值）？

## 下一課預告

學會了變數和型別，接下來要學**流程控制**——讓程式能「做判斷」和「重複做事」！
