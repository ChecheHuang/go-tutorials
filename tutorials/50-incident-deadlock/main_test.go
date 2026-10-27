package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// 只測「修好的版本」：錯誤版會留下永遠卡住的 goroutine，不適合放進測試

// finishWithin 在 d 內跑完 f，否則判定卡住
func finishWithin(t *testing.T, d time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		f()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("超過 %v 沒有完成，疑似死鎖；卡住的 goroutine：%+v", d, stuckGoroutines(""))
	}
}

func TestTransferFixed_OppositeDirectionsDoNotDeadlock(t *testing.T) {
	b := newBank(true)
	a, c := b.accounts["A"], b.accounts["B"]

	finishWithin(t, 3*time.Second, func() {
		var wg sync.WaitGroup
		for i := range 40 {
			wg.Go(func() {
				if i%2 == 0 {
					_ = transferFixed(a, c, 1)
				} else {
					_ = transferFixed(c, a, 1)
				}
			})
		}
		wg.Wait()
	})

	if got := b.total(); got != 4000 {
		t.Fatalf("總餘額應該守恆為 4000，實際 %d", got)
	}
}

func TestTransferFixed_RejectsSelfAndInsufficient(t *testing.T) {
	b := newBank(true)
	a, c := b.accounts["A"], b.accounts["B"]
	if err := transferFixed(a, a, 1); err == nil {
		t.Fatal("轉給自己應該回錯誤（否則同一把鎖會被鎖兩次）")
	}
	if err := transferFixed(a, c, 5000); !errors.Is(err, errInsufficient) {
		t.Fatalf("餘額不足應回 errInsufficient，實際 %v", err)
	}
}

func TestWithdrawFixed_NoReentrantLock(t *testing.T) {
	w := &Wallet{balance: 300}
	finishWithin(t, time.Second, func() {
		if err := w.WithdrawFixed(100); err != nil {
			t.Errorf("提領失敗：%v", err)
		}
		if err := w.WithdrawFixed(1000); !errors.Is(err, errInsufficient) {
			t.Errorf("餘額不足應回 errInsufficient，實際 %v", err)
		}
	})
	if got := w.Balance(); got != 200 {
		t.Fatalf("餘額應為 200，實際 %d", got)
	}
}

func TestReconcileFixed_Completes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sum, err := reconcile(ctx, true)
	if err != nil {
		t.Fatalf("修正版對帳不應逾時：%v", err)
	}
	if sum != 200 {
		t.Fatalf("合計應為 200，實際 %d", sum)
	}
}

func TestCtxMutex_TimesOutInsteadOfHanging(t *testing.T) {
	m := NewCtxMutex()
	if err := m.Lock(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := m.Lock(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("鎖被佔用時應該逾時，實際 %v", err)
	}

	m.Unlock()
	if err := m.Lock(context.Background()); err != nil {
		t.Fatalf("釋放後應該拿得到鎖：%v", err)
	}
	m.Unlock()
}

func TestRunBankFixed(t *testing.T) {
	res := runBank(true, false)
	if res.pairOK != 2 {
		t.Fatalf("A→B / B→A 應該都成功，實際 %d/2", res.pairOK)
	}
	if res.stressOK != res.stressTotal || res.totalBalance != 4000 {
		t.Fatalf("壓力測試應全部成功且總額守恆：%+v", res)
	}
}
