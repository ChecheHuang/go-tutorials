package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 只測「修好的版本」：錯誤版會製造重試風暴，不適合放進測試

func TestFixedAPI_SurvivesSlowDownstream(t *testing.T) {
	res := runIncident(true) // 約 2 秒
	s := summarize(res)

	if s.okRate < 0.35 {
		t.Errorf("下游剩一半處理能力時，修正版成功率應 ≥ 35%%，實際 %.0f%%", s.okRate*100)
	}
	if s.amplify > 1.5 {
		t.Errorf("修正版不該放大流量，下游呼叫 / 請求 應 ≤ 1.5，實際 %.1f", s.amplify)
	}
	if s.peakGoroutines > 80 {
		t.Errorf("修正版 goroutine 不該堆積，高峰應 ≤ 80，實際 %d", s.peakGoroutines)
	}
	if s.p99 >= userTimeout {
		t.Errorf("修正版 p99 應低於使用者逾時 %v，實際 %v", userTimeout, s.p99)
	}
	last := res.rounds[len(res.rounds)-1]
	if last.errRate() > 0.1 {
		t.Errorf("下游恢復後錯誤率應 ≤ 10%%，實際 %.0f%%", last.errRate()*100)
	}
}

func TestFixedAPI_ShedsWhenBulkheadFull(t *testing.T) {
	api := newFixedAPI(newDownstream())
	for range cap(api.bulkhead) {
		api.bulkhead <- struct{}{}
	}
	start := time.Now()
	err := api.Handle(context.Background())
	if !errors.Is(err, errShed) {
		t.Fatalf("bulkhead 滿了應該回 errShed，實際 %v", err)
	}
	if d := time.Since(start); d > 10*time.Millisecond {
		t.Fatalf("load shedding 應該立刻回應，實際花了 %v", d)
	}
}

func TestFixedAPI_RespectsCallerContext(t *testing.T) {
	d := newDownstream()
	d.latency.Store(int64(time.Second))
	api := newFixedAPI(d)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := api.Handle(ctx); err == nil {
		t.Fatal("下游要 1 秒，使用者只等 50ms，應該回錯誤")
	}
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("使用者離開後應該馬上停止，實際花了 %v", d)
	}
}

func TestBreaker_OpensAndRecovers(t *testing.T) {
	b := &breaker{threshold: 3, cooldown: 30 * time.Millisecond}
	for range 3 {
		if !b.Allow() {
			t.Fatal("Closed 狀態應該放行")
		}
		b.Record(false)
	}
	if b.Allow() {
		t.Fatal("連續失敗 3 次後應該熔斷")
	}

	time.Sleep(40 * time.Millisecond)
	if !b.Allow() {
		t.Fatal("冷卻後應該放一個探路請求（Half-Open）")
	}
	if b.Allow() {
		t.Fatal("Half-Open 期間只放一個")
	}
	b.Record(true)
	if !b.Allow() {
		t.Fatal("探路成功後應該回到 Closed")
	}
}

func TestRetryBudget_LimitsRetries(t *testing.T) {
	rb := &retryBudget{ratio: 0.1, max: 10}
	for range 100 {
		rb.onRequest()
	}
	retries := 0
	for rb.tryRetry() {
		retries++
	}
	if retries != 10 {
		t.Fatalf("100 個請求、10%% 預算，最多重試 10 次，實際 %d", retries)
	}
}

func TestLoadTest_BelowCapacityHasNoErrors(t *testing.T) {
	srv := capacityServer()
	defer srv.Close()
	r := loadTest(srv.Client(), srv.URL, 200, 200*time.Millisecond)
	if r.sent == 0 || r.ok != r.sent {
		t.Fatalf("200 RPS 遠低於上限 800 RPS，應全部成功：%+v", r)
	}
}
