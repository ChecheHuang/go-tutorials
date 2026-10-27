# PR #2：OTel：Resource 加上 semconv Schema URL，符合規範

**作者**：@amy　**檔案**：`tutorials/37-opentelemetry/main.go`　**難度**：⭐⭐

## PR 描述

> OpenTelemetry 規範建議 Resource 要帶 Schema URL，後端（Jaeger / Tempo）才能知道屬性名稱是哪一版 semantic conventions。
> 官方範例也是這樣寫的：`resource.NewWithAttributes(semconv.SchemaURL, ...)`。
>
> - `NewSchemaless` → `NewWithAttributes(semconv.SchemaURL, ...)`
> - 純粹補上 metadata，不影響功能
> - 我本機 `go build ./...` 過了 ✅

## Diff

```diff
@@ func initTracer() (func(context.Context) error, error) {
 	// Resource：描述這個服務本身的屬性
-	// 用 NewSchemaless 而不是 NewWithAttributes(semconv.SchemaURL, ...)：
-	// resource.Default() 帶的是 SDK 內建的 semconv 版本，跟這裡 import 的 v1.26.0 不同，
-	// 兩個不同 Schema URL 合併會回傳 error（conflicting Schema URL）。
+	// Resource 帶上 Schema URL，符合 OTel 規範
 	res, err := resource.Merge(
 		resource.Default(),
-		resource.NewSchemaless(
+		resource.NewWithAttributes(
+			semconv.SchemaURL,
 			semconv.ServiceName("tutorial-37-otel"), // 服務名稱
 			semconv.ServiceVersion("1.0.0"),         // 版本
 			attribute.String("environment", "development"),
 		),
 	)
 	if err != nil {
 		return nil, err
 	}
```

（相關背景）

```go
import semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
// go.mod：go.opentelemetry.io/otel/sdk v1.43.0

func main() {
	shutdown, err := initTracer()
	if err != nil {
		panic(err)
	}
	...
}
```

## 你的 review

1. `resource.Default()` 自己有沒有帶 Schema URL？是哪一版？（提示：去 `$(go env GOMODCACHE)/go.opentelemetry.io/otel/sdk@v1.43.0/resource/` 找）
2. `resource.Merge(a, b)` 遇到兩個**不同**的 Schema URL 會怎樣？
3. 作者說「`go build` 過了」——這個 bug 是編譯期還是執行期才會出現？
4. 如果現在剛好版本一致，下次誰升級 SDK 會發生什麼事？
5. 你會留什麼 comment？嚴重程度？

<details><summary>參考 review</summary>

### 問題

`resource.Default()` 用的是 **SDK 內建**的 semconv 版本（SDK v1.43.0 的 `resource/builtin.go` import 的是 `semconv/v1.40.0`），Schema URL 是 `https://opentelemetry.io/schemas/1.40.0`；這個 PR 的 Resource 用 `semconv/v1.26.0`，Schema URL 是 `.../1.26.0`。

`resource.Merge` 的規則（`sdk/resource/resource.go`）：兩邊 Schema URL 都不是空的、又不相同 → 回傳 `ErrSchemaURLConflict`。`initTracer` 把它當成 error 回傳，`main` 就 `panic`：

```
panic: conflicting Schema URL: https://opentelemetry.io/schemas/1.40.0 and https://opentelemetry.io/schemas/1.26.0
```

「`go build` 過了」沒有意義——這是**執行期**錯誤。而且它跟 `go.mod` 的 SDK 版本綁在一起：就算今天剛好一致，下次 Dependabot 升級 SDK 就會在 CI（或正式環境啟動時）爆掉。

### 重現方式

```bash
go run ./tutorials/52-code-review -pr 2      # 照抄 Merge 規則的最小重現
go run ./tutorials/37-opentelemetry          # 套用這個 PR 之後直接跑原章節，會 panic
```

```
  ❌ 錯誤版： panic: conflicting Schema URL: https://opentelemetry.io/schemas/1.40.0 and https://opentelemetry.io/schemas/1.26.0
  ✅ 修正版： schema=https://opentelemetry.io/schemas/1.40.0 attrs=map[service.name:tutorial-37-otel telemetry.sdk.language:go]
```

### 建議修法

二選一：

```go
// A. 不帶 Schema URL，合併後沿用 Default() 的（原本的寫法）
resource.Merge(resource.Default(), resource.NewSchemaless(semconv.ServiceName("..."), ...))

// B. 真的要帶自己的 Schema URL：不要和 Default() 合併，用 resource.New 一次組好
res, err := resource.New(ctx,
	resource.WithSchemaURL(semconv.SchemaURL),
	resource.WithAttributes(semconv.ServiceName("...")), // WithAttributes 產生的是 schemaless，不會衝突
)
```

注意 B 的陷阱：`resource.WithTelemetrySDK()`、`WithHost()` 這些內建 detector 也是用 **SDK 內建的** semconv 版本建 Resource（見 `sdk/resource/builtin.go`），跟 `WithSchemaURL(v1.26.0)` 一起用會得到同一個 `conflicting Schema URL` 錯誤。

如果團隊真的要求 Schema URL，就要讓 `semconv` 的 import 版本跟著 SDK 升級，並在 CI 加一個「啟動 tracer 不 panic」的 smoke test。

### 好的 review comment 範例

> **[blocking]** 這會在執行期 panic：`resource.Default()` 帶的是 SDK 內建 semconv v1.40.0 的 Schema URL，我們 import 的是 v1.26.0，`resource.Merge` 遇到兩個不同的 Schema URL 會回 `conflicting Schema URL`（見 `sdk/resource/resource.go` 的 `Merge`）。
>
> 我在本機套用這個 PR 後跑 `go run ./tutorials/37-opentelemetry`，輸出：`panic: conflicting Schema URL: https://opentelemetry.io/schemas/1.40.0 and https://opentelemetry.io/schemas/1.26.0`。
>
> 建議維持 `NewSchemaless`（原本註解有寫原因），或改用 `resource.New(ctx, resource.WithSchemaURL(...), resource.WithAttributes(...))` 不和 `Default()` 合併（但不能再加 `WithTelemetrySDK()`，理由同上）。可以順便加一個呼叫 `initTracer()` 的測試，之後升級 SDK 時 CI 就會先抓到。

### 嚴重度

🔴 **Blocking**：程式啟動就 panic。也值得在 comment 裡提一句「原本的註解已經說明為什麼不能這樣改」——刪掉解釋性註解的 PR 要特別小心。

</details>
