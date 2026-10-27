package main

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"
)

// TestLRUHasUpperBound 快取放再多東西，筆數也不能超過上限，而且最舊的先被踢掉
func TestLRUHasUpperBound(t *testing.T) {
	c := newLRU(100)
	for i := range 1000 {
		c.Put(fmt.Sprintf("k%d", i), []byte{byte(i)})
	}
	if c.Len() != 100 {
		t.Fatalf("快取筆數 %d，預期上限 100", c.Len())
	}
	if _, ok := c.Get("k0"); ok {
		t.Fatal("最舊的 k0 應該已經被淘汰")
	}
	if _, ok := c.Get("k999"); !ok {
		t.Fatal("最新的 k999 應該還在")
	}
}

// TestCacheKeyIgnoresQueryString 同一篇文章、不同追蹤參數，要命中同一個 key
func TestCacheKeyIgnoresQueryString(t *testing.T) {
	a := cacheKey("/articles/7?utm_source=line&ts=1")
	b := cacheKey("/articles/7?utm_source=fb&ts=2")
	if a != b || a != "/articles/7" {
		t.Fatalf("cacheKey 結果不同：%q vs %q", a, b)
	}
}

// TestFixedTokenDoesNotPinBody 存下來的 token 不能再抓著 32 KB 的原始 body
func TestFixedTokenDoesNotPinBody(t *testing.T) {
	s := newFixedServer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.handle(ctx, newRequest(1))
	tok := s.lastToken[1]
	if len(tok) != tokenLen {
		t.Fatalf("token 長度 %d，預期 %d", len(tok), tokenLen)
	}
	// 切片的 cap 代表它背後抓著多大的陣列；修好版只該是幾十 bytes，而不是 32 KB
	if cap(tok) > 1024 {
		t.Fatalf("token 的 cap=%d，還抓著原始 body 的底層陣列", cap(tok))
	}
}

// TestFixedServerMemoryIsBounded 連跑多輪後：goroutine 回到基準、GC 後 heap 沒有隨輪數一直長
func TestFixedServerMemoryIsBounded(t *testing.T) {
	baseG := runtime.NumGoroutine()
	s := newFixedServer()

	// 先跑一輪暖身（快取填滿到穩定狀態），再量基準
	runRound(s, 0, 200)
	base := snapshot()

	for r := 1; r <= 5; r++ {
		runRound(s, r*200, 200)
	}

	// 心跳 goroutine 在 ctx 取消後才結束，給一點時間
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseG+3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	end := snapshot()

	if end.goroutines > baseG+3 {
		t.Fatalf("goroutine 沒有回來：%d → %d", baseG, end.goroutines)
	}
	if cl, _ := s.stats(); cl > cacheCapacity {
		t.Fatalf("快取筆數 %d 超過上限 %d", cl, cacheCapacity)
	}
	// 有問題的版本同樣 5 輪（每輪 200 個請求）會多出約 40 MB；修好版給 10 MB 的寬鬆容忍
	if grow := end.heapInuseMB - base.heapInuseMB; grow > 10 {
		t.Fatalf("GC 後 HeapInuse 成長 %.1f MB（%.1f → %.1f），記憶體沒有上限", grow, base.heapInuseMB, end.heapInuseMB)
	}
}
