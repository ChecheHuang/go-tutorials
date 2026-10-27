// Package saga 實作 Saga 補償模式，處理分散式交易的自動回滾（第 40 課）
//
// Saga 模式的核心概念：
//   - 將一個長交易拆成多個步驟（Step），每個步驟有「執行」和「補償」兩個動作
//   - 依序執行每個步驟，如果某個步驟失敗，就反向執行已完成步驟的補償動作
//   - 這樣可以在不需要分散式鎖的情況下，保持最終一致性（Eventual Consistency）
//
// 搭配搶票系統的使用情境：
//   - Step 1: 扣 Redis 庫存       ← 補償：回補庫存
//   - Step 2: 建立訂單到 DB        ← 補償：刪除訂單
//   - Step 3: 發送付款請求到 MQ    ← 補償：發送取消訊息
//   - 如果 Step 3 失敗 → 自動回滾 Step 2（刪訂單）→ 回滾 Step 1（回補庫存）
package saga

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// compensateTimeout 整段補償的時間上限
const compensateTimeout = 10 * time.Second

// safeCall 安全地執行函式，將 panic 轉換為 error 回傳
// 確保即使步驟 panic，Saga 也能繼續執行後續的補償動作
// TS: try { await fn() } catch (e) { return e }。差別：Go 的一般錯誤走回傳值，只有 panic 才需要 recover；而 recover 只能寫在 defer 裡，所以要包這層。
func safeCall(fn func(ctx context.Context) error, ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn(ctx)
}

// Step 代表 Saga 中的一個步驟
//
// 每個步驟包含：
//   - Name:       步驟名稱，用於日誌和錯誤訊息
//   - Execute:    正向操作（例如扣庫存）
//   - Compensate: 補償操作（例如回補庫存），在後續步驟失敗時被呼叫
//
// TS: type Step = { name: string; execute: (signal: AbortSignal) => Promise<void>; compensate: (signal: AbortSignal) => Promise<void> }。差別：函式型別一樣能當欄位，只是回傳 error 而非 Promise。
type Step struct {
	Name       string
	Execute    func(ctx context.Context) error
	Compensate func(ctx context.Context) error
}

// Result 代表 Saga 執行的結果
type Result struct {
	Success    bool    // 整個 Saga 是否成功
	FailedStep string  // 失敗的步驟名稱（如果有的話）
	CompErrors []error // 補償過程中發生的錯誤
}

// Saga 是 Saga 模式的編排器（Orchestrator）
//
// 負責依序執行步驟，並在失敗時反向補償
// TS: Node 生態沒有內建 saga，常見是自己寫 orchestrator，或用 Temporal TS SDK 的 workflow + 補償。差別：這裡是單一 process 的同步編排，沒有 Temporal 那種持久化狀態與自動重試。
type Saga struct {
	name  string
	steps []Step
}

// New 建立一個新的 Saga 實例
//
// name 用於日誌識別，例如 "搶票交易"
func New(name string) *Saga {
	return &Saga{
		name:  name,
		steps: make([]Step, 0),
	}
}

// AddStep 新增一個步驟到 Saga
//
// 步驟會依照加入順序執行，補償時則反向執行
//
// 範例：
//
//	saga.AddStep("扣除庫存", deductStock, restoreStock)
//	saga.AddStep("建立訂單", createOrder, deleteOrder)
func (s *Saga) AddStep(name string, execute, compensate func(ctx context.Context) error) {
	s.steps = append(s.steps, Step{
		Name:       name,
		Execute:    execute,
		Compensate: compensate,
	})
}

// Run 執行 Saga 中的所有步驟
//
// 執行邏輯：
//  1. 依序執行每個步驟的 Execute 函式
//  2. 如果某個步驟失敗，停止執行後續步驟
//  3. 反向執行已完成步驟的 Compensate 函式（最後完成的先補償）
//  4. 回傳 Result，包含失敗資訊和補償過程中的錯誤
//
// 範例：
//
//	result, err := saga.Run(ctx)
//	if err != nil {
//	    // Saga 失敗，已自動補償
//	    log.Printf("交易失敗於步驟 %s: %v", result.FailedStep, err)
//	}
func (s *Saga) Run(ctx context.Context) (*Result, error) {
	slog.Info("Saga 開始執行", "saga", s.name, "steps", len(s.steps))

	// 記錄已成功執行的步驟索引，用於失敗時的反向補償
	completedSteps := make([]int, 0, len(s.steps))

	// TS: for (const [i, step] of steps.entries()) { try { await step.execute() } catch (e) { await compensate(done); throw e } }。差別：沒有 try/catch，失敗是 if err != nil 分支。
	for i, step := range s.steps {
		slog.Info("Saga 執行步驟",
			"saga", s.name,
			"step", step.Name,
			"index", i+1,
			"total", len(s.steps),
		)

		if err := safeCall(step.Execute, ctx); err != nil {
			slog.Error("Saga 步驟失敗，開始補償",
				"saga", s.name,
				"failed_step", step.Name,
				"error", err,
			)

			// 反向補償所有已完成的步驟
			// 補償一定要做完：原本的 ctx 可能已經被取消（例如使用者斷線），
			// 用 WithoutCancel 保留 ctx 裡的值（trace 等）但不受取消影響，再加上逾時避免補償卡住
			compCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), compensateTimeout)
			compErrors := s.compensate(compCtx, completedSteps)
			cancel()

			result := &Result{
				Success:    false,
				FailedStep: step.Name,
				CompErrors: compErrors,
			}

			return result, fmt.Errorf("saga [%s] 在步驟 [%s] 失敗: %w", s.name, step.Name, err)
		}

		completedSteps = append(completedSteps, i)
		slog.Info("Saga 步驟完成", "saga", s.name, "step", step.Name)
	}

	slog.Info("Saga 全部完成", "saga", s.name)
	return &Result{Success: true}, nil
}

// compensate 反向執行已完成步驟的補償動作
//
// 從最後一個已完成的步驟開始，往前逐一補償
// 即使某個補償動作失敗，也會繼續補償其他步驟（收集所有錯誤）
func (s *Saga) compensate(ctx context.Context, completedSteps []int) []error {
	compErrors := make([]error, 0)

	// 反向遍歷已完成的步驟
	// TS: for (const idx of [...completed].reverse()) { ... }，錯誤收進 AggregateError。差別：Go 沒有 reverse 迭代語法，用倒數的 for；錯誤收集成 []error 回傳。
	for i := len(completedSteps) - 1; i >= 0; i-- {
		stepIdx := completedSteps[i]
		step := s.steps[stepIdx]

		slog.Info("Saga 補償步驟", "saga", s.name, "step", step.Name)

		if step.Compensate == nil {
			slog.Warn("Saga 步驟無補償函式，跳過", "step", step.Name)
			continue
		}

		if err := safeCall(step.Compensate, ctx); err != nil {
			slog.Error("Saga 補償失敗",
				"saga", s.name,
				"step", step.Name,
				"error", err,
			)
			compErrors = append(compErrors, fmt.Errorf("補償 [%s] 失敗: %w", step.Name, err))
			// 不中斷，繼續補償其他步驟（即使 panic 也已被 recover，不影響後續補償）
		} else {
			slog.Info("Saga 補償完成", "saga", s.name, "step", step.Name)
		}
	}

	return compErrors
}
