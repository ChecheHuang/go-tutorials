package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newFixedDB 在 t.TempDir() 建一個修好版設定的 DB（測試結束自動關閉、刪檔）
func newFixedDB(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Cleanup 是後進先出：先關 DB，TempDir 才刪得掉檔案
	t.Cleanup(func() { db.Close() })
	if err := seed(db); err != nil {
		t.Fatal(err)
	}
	if err := configure(db, true); err != nil {
		t.Fatal(err)
	}
	return db
}

// waitInUseZero 等連線全部歸還（給 database/sql 一點時間處理 ctx 取消後的收尾）
func waitInUseZero(db *sql.DB, timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	for {
		inUse := db.Stats().InUse
		if inUse == 0 || time.Now().After(deadline) {
			return inUse
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFixedEndpointsReturnConnections 三個修好的 API 都要把連線還回去，包含「沒有優惠券」這條 early return
func TestFixedEndpointsReturnConnections(t *testing.T) {
	db := newFixedDB(t)
	ctx := context.Background()

	if _, err := listOrdersFixed(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := latestOrderFixed(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	// user 164 的餘額是 68（< 100），會走 early return
	if _, err := checkCouponFixed(ctx, db, 164); !errors.Is(err, errNoCoupon) {
		t.Fatalf("預期 errNoCoupon，得到 %v", err)
	}
	if _, err := checkCouponFixed(ctx, db, 44); err != nil {
		t.Fatal(err)
	}

	if inUse := waitInUseZero(db, time.Second); inUse != 0 {
		t.Fatalf("呼叫完之後 InUse=%d，有連線沒歸還", inUse)
	}
}

// TestFixedServiceUnderLoad 併發打 300 個請求（含會觸發舊 bug 的編號），結束後 InUse 必須是 0
func TestFixedServiceUnderLoad(t *testing.T) {
	db := newFixedDB(t)
	s := &service{db: db, fixed: true}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for id := range 300 {
		wg.Go(func() {
			if err := s.handle(context.Background(), id); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("有 %d 個請求失敗，第一個：%v", len(errs), errs[0])
	}
	st := db.Stats()
	if inUse := waitInUseZero(db, time.Second); inUse != 0 {
		t.Fatalf("流量結束後 InUse=%d（Max=%d），有連線沒歸還", inUse, st.MaxOpenConnections)
	}
}

// TestFixedQueryUsesIndex 修好的版本要有索引：查詢計畫是 SEARCH ... USING INDEX，不是 SCAN
func TestFixedQueryUsesIndex(t *testing.T) {
	db := newFixedDB(t)
	plan, err := explain(db, listOrdersSQL, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "USING INDEX idx_orders_user_created") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("查詢計畫沒有用到索引：%s", plan)
	}
}
