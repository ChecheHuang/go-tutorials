package main

import (
	"runtime"
	"testing"
	"time"
)

// goroutineTolerance 容忍值：runtime / testing 自己偶爾會多開一兩條 goroutine
const goroutineTolerance = 3

// waitForGoroutines 輪詢 runtime.NumGoroutine，直到 ≤ want 或超過 timeout，回傳最後看到的數字。
//
// 這就是 go.uber.org/goleak 的核心概念：測試前後比對 goroutine，
// 但給背景 goroutine 一點時間收尾，不要一結束就量（會誤判）。
func waitForGoroutines(want int, timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	for {
		n := runtime.NumGoroutine()
		if n <= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFixedHandlerDoesNotLeak 修好的 handler：打完一輪請求後 goroutine 要回到基準值
func TestFixedHandlerDoesNotLeak(t *testing.T) {
	before := runtime.NumGoroutine()

	timeouts := runRound(handleFixed, 0, 200)
	if timeouts == 0 {
		t.Fatal("預期有部分請求逾時（下游延遲 0~90ms、逾時 45ms），才能驗證逾時路徑也不洩漏")
	}

	after := waitForGoroutines(before+goroutineTolerance, 2*time.Second)
	if after > before+goroutineTolerance {
		t.Fatalf("goroutine 洩漏：測試前 %d，測試後 %d（容忍 +%d）", before, after, goroutineTolerance)
	}
}

// TestFixedHandlerManyRounds 連跑多輪，goroutine 數不能隨輪數成長
func TestFixedHandlerManyRounds(t *testing.T) {
	before := runtime.NumGoroutine()
	for r := range 5 {
		runRound(handleFixed, r*100, 100)
	}
	after := waitForGoroutines(before+goroutineTolerance, 2*time.Second)
	if after > before+goroutineTolerance {
		t.Fatalf("多輪之後 goroutine 變多：%d → %d", before, after)
	}
}

// TestLeakDetectorCatchesLeakyHandler 反過來確認「偵測方法」本身有用：
// 有問題的 handler 一定會被同一套比對抓到。
// （這個測試會在測試 process 裡留下洩漏的 goroutine，所以放最後跑。）
func TestLeakDetectorCatchesLeakyHandler(t *testing.T) {
	before := runtime.NumGoroutine()

	// 編號 0~19：延遲 0~90ms，其中 50ms 以上的 10 個一定逾時
	runRound(handleLeaky, 0, 20)

	// 等下游都回來（最慢 90ms），那些送不出去的 goroutine 會卡在 ch <- body
	after := waitForGoroutines(before, 300*time.Millisecond)
	if leaked := after - before; leaked < 10 {
		t.Fatalf("預期至少洩漏 10 個 goroutine（每個逾時請求留下 2 個），實際 +%d", leaked)
	}
}
