# PR #7：統一各章節標題的輸出格式

**作者**：@ben　**檔案**：`tutorials/16-error-wrapping/main.go`（另有 20、21、24、28 章同樣的改法）　**難度**：⭐

## PR 描述

> 每個段落標題後面都要空一行，現在有的章節寫兩行（`Println(標題)` + `Println()`），有的用 `Printf`，很亂。
> 這個 PR 統一成**一行**：`fmt.Println("=== 標題 ===\n")`，印出來的效果完全一樣。
>
> 另外把幾個「其實沒有要格式化」的 `Printf("%s\n", ...)` 改回 `Println`，比較好讀。
>
> - 純排版，不影響邏輯
> - 每一章都 `go run` 過，輸出逐字比對一樣 ✅

## Diff

```diff
@@ func main() {
-	fmt.Println("=== 1. fmt.Errorf %w 基本包裝 ===")
-	fmt.Println()
+	fmt.Println("=== 1. fmt.Errorf %w 基本包裝 ===\n")
@@
-	fmt.Println("\n=== 2. 自訂錯誤類型（Custom Error Type）===")
-	fmt.Println()
+	fmt.Println("\n=== 2. 自訂錯誤類型（Custom Error Type）===\n")
@@
-	fmt.Printf("%s\n", `  1. 用 %v 不用 %w（無法用 errors.Is 判斷）：`)
-	fmt.Printf("%s\n", `     ❌ return fmt.Errorf("失敗: %v", err)`)
+	fmt.Println(`  1. 用 %v 不用 %w（無法用 errors.Is 判斷）：`)
+	fmt.Println(`     ❌ return fmt.Errorf("失敗: %v", err)`)
```

## 你的 review

1. 作者說「輸出逐字一樣」——這句話對嗎？那這個 PR 還有什麼問題？
2. 這個 repo 的 CI 會跑哪些檢查？（提示：`.github/workflows/ci.yml`）
3. 第二段改動裡的 `%v`、`%w` 會被誰誤會？
4. 這種問題值得擋 PR 嗎？你的 comment 要怎麼寫才不會讓作者覺得被挑剔？
5. 嚴重程度？

<details><summary>參考 review</summary>

### 問題

作者說得對：**執行結果一模一樣**。但 `go vet` 會擋下這兩種寫法，CI 會紅燈：

```
./main.go:6:2: fmt.Println arg list ends with redundant newline
./main.go:7:2: fmt.Println call has possible Printf formatting directive %v
```

- `Println` 自己會加換行，字串結尾的 `\n` 被 vet 視為「多半是打錯」。
- `Println` 的字串裡出現 `%v`，vet 會懷疑你其實想用 `Printf`。這裡是刻意印出 `%v` 給讀者看，所以原本的 `Printf("%s\n", ...)` 是**刻意的**寫法，不是累贅。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 7
```

```
  執行結果：Println("...\n") 和 Print("...\n\n") 印出來的位元組一樣嗎？true
  → 程式行為沒有錯，但 go vet（CI 的 lint 步驟）會擋下來。實際跑一次 go vet：
    main.go:6:2: fmt.Println arg list ends with redundant newline
    main.go:7:2: fmt.Println call has possible Printf formatting directive %v
  go vet exit code = 1 → CI 紅燈
```

（程式會在暫存目錄建立一個小模組並真的執行 `go vet`。）

### 建議修法

想要一行搞定，用 `Print` 自己寫兩個換行；要印出 `%v` 字樣，用 `Printf("%s\n", ...)`：

```go
fmt.Print("=== 1. fmt.Errorf %w 基本包裝 ===\n\n")
fmt.Printf("%s\n", `  1. 用 %v 不用 %w（無法用 errors.Is 判斷）：`)
```

等等——第一行的 `Print` 裡也有 `%w`，vet 不會抱怨嗎？實測不會：vet 的「可疑格式動詞」清單裡沒有 `%w`（`%w` 只有 `fmt.Errorf` 認得）。但同樣的字串如果是 `%v`，`fmt.Print` 也會被擋（`fmt.Print call has possible Printf formatting directive %v`）。**不要猜，跑一次 `go vet ./tutorials/16-error-wrapping` 就知道**（目前 repo 的寫法 vet 是通過的）。

### 好的 review comment 範例

> **[blocking]** 輸出確實一樣 👍，但 `go vet` 會擋這兩種寫法（CI 的 lint 步驟會跑），我本機跑 `go vet ./tutorials/16-error-wrapping` 的結果：
>
> ```
> fmt.Println arg list ends with redundant newline
> fmt.Println call has possible Printf formatting directive %v
> ```
>
> 建議：標題用 `fmt.Print("...\n\n")`；要印出 `%v` 字樣的那幾行維持原本的 `Printf("%s\n", ...)`——那是刻意繞過 vet 的寫法，可以順手加個註解說明，下一個人就不會再改回來。
>
> 小建議（non-blocking）：可以在 PR 範本加一條「本機跑過 `go vet ./...`」。

### 嚴重度

🟡 **Blocking，但只因為會讓 CI 紅燈**——本質上是 nit 等級的格式問題。語氣要輕：先肯定「輸出確實一樣」，再附上 vet 的實際輸出當證據，讓作者知道問題在工具而不是他的判斷。

**怎麼分 blocking / non-blocking / nit**：

| 等級 | 判斷標準 | 這個 PR 的例子 |
|------|------|------|
| Blocking | 合併後會出錯、資料錯、安全問題、**CI 紅燈** | vet 失敗 |
| Non-blocking（建議） | 可以更好，但現在合併不會壞 | PR 範本加一條 vet |
| Nit | 個人偏好、命名、排版 | 「標題前要不要空行」 |

</details>
