package main

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// 每個測試都只驗證「修正版」的行為；錯誤版的行為由 go run -pr N 展示

func TestPR1_ReplayDoesNotDuplicateEvents(t *testing.T) {
	versions, err := cqrsScenario(false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(versions, []int{1, 2}) {
		t.Fatalf("EventStore 應該只有 v1、v2，實際 %v", versions)
	}
}

func TestPR2_SchemalessMergeDoesNotConflict(t *testing.T) {
	res, err := initResource(false)
	if err != nil {
		t.Fatalf("NewSchemaless 不該和 Default() 衝突：%v", err)
	}
	if res.schemaURL != sdkSchemaURL || res.attrs["service.name"] == "" {
		t.Fatalf("合併結果不對：%+v", res)
	}
	// 也把規則本身釘住：兩個不同的 schema URL 一定衝突
	if _, err := initResource(true); !errors.Is(err, errSchemaURLConflict) {
		t.Fatalf("不同 schema URL 應回 errSchemaURLConflict，實際 %v", err)
	}
}

func TestPR3_RemainingCountsTicketsOfActiveOrders(t *testing.T) {
	db, cleanup, err := openTempDB()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := seedOrders(db); err != nil {
		t.Fatal(err)
	}
	got, err := remainingAfterRestart(db, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if got != 4 {
		t.Fatalf("10 張票賣出 paid 4 + pending 2，應剩 4 張，實際 %d", got)
	}
}

func TestPR4_TryMarkChargesOnce(t *testing.T) {
	for range 20 { // 競態要多跑幾次才有說服力
		if n := chargeDuplicates(8, false); n != 1 {
			t.Fatalf("同一筆訂單只能扣款一次，實際 %d 次", n)
		}
	}
}

func TestPR5_SeparateStructsFindBothOrders(t *testing.T) {
	db, cleanup, err := openTempDB()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := seedOrders(db); err != nil {
		t.Fatal(err)
	}
	s1, s2, err := findTwoOrders(db, 1, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if s1 != "paid" || s2 != "pending" {
		t.Fatalf("應該查到 paid、pending，實際 %q、%q", s1, s2)
	}
}

func TestPR6_FailedPaymentReturnsStockAndAllowsRegrab(t *testing.T) {
	o := ticketScenario(false)
	if o.ordersByAlice != 1 {
		t.Errorf("連點兩下只能成立 1 筆，實際 %d 筆", o.ordersByAlice)
	}
	if o.stockAfter != 10 {
		t.Errorf("付款失敗後票要還回去，庫存應為 10，實際 %d", o.stockAfter)
	}
	if o.regrabErr != nil {
		t.Errorf("付款失敗後應該可以重搶，實際 %v", o.regrabErr)
	}

	tk := newMiniTicket(10, false)
	if _, err := tk.Grab("bob", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Grab("bob", 1); !errors.Is(err, errConflict) {
		t.Errorf("進行中的訂單還在時，第二筆應回 errConflict，實際 %v", err)
	}
}

func TestPR9_ShutdownKeepsOrderPending(t *testing.T) {
	if got := processPaymentOnShutdown(false, 5*time.Millisecond); got[:7] != "pending" {
		t.Errorf("關機中斷時應保持 pending，實際 %q", got)
	}
	if got := processPaymentOnShutdown(false, time.Second); got != "paid" {
		t.Errorf("沒有關機時應該付款成功，實際 %q", got)
	}
}
