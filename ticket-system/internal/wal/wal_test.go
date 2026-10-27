package wal

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWAL_WriteAndCommit(t *testing.T) {
	w := New()

	entry, _ := w.Write("deduct_stock", `{"event_id":1,"quantity":2}`)
	assert.Equal(t, uint64(1), entry.ID)
	assert.Equal(t, StatusPending, entry.Status)
	assert.Equal(t, "deduct_stock", entry.Operation)

	// Commit 後不應出現在 Recover 中
	require.NoError(t, w.Commit(entry.ID))
	pending := w.Recover()
	assert.Empty(t, pending)
}

func TestWAL_WriteAndFail(t *testing.T) {
	w := New()

	entry, _ := w.Write("deduct_stock", `{"event_id":1}`)
	require.NoError(t, w.Fail(entry.ID))

	pending := w.Recover()
	assert.Empty(t, pending, "failed 的記錄不應出現在 Recover 中")
}

func TestWAL_Recover_OnlyReturnsPending(t *testing.T) {
	w := New()

	e1, _ := w.Write("op1", "data1") // 會 commit
	e2, _ := w.Write("op2", "data2") // 維持 pending
	e3, _ := w.Write("op3", "data3") // 會 fail

	w.Commit(e1.ID)
	w.Fail(e3.ID)

	pending := w.Recover()
	require.Len(t, pending, 1)
	assert.Equal(t, e2.ID, pending[0].ID)
	assert.Equal(t, "op2", pending[0].Operation)
	assert.Equal(t, "data2", pending[0].Payload)
}

func TestWAL_CommitNonexistent_ReturnsError(t *testing.T) {
	w := New()
	assert.Error(t, w.Commit(999))
}

func TestWAL_FailNonexistent_ReturnsError(t *testing.T) {
	w := New()
	assert.Error(t, w.Fail(999))
}

func TestWAL_IDsAreIncremental(t *testing.T) {
	w := New()

	e1, _ := w.Write("op1", "")
	e2, _ := w.Write("op2", "")
	e3, _ := w.Write("op3", "")

	assert.Equal(t, uint64(1), e1.ID)
	assert.Equal(t, uint64(2), e2.ID)
	assert.Equal(t, uint64(3), e3.ID)
}

func TestWAL_Len(t *testing.T) {
	w := New()
	assert.Equal(t, 0, w.Len())

	w.Write("op1", "")
	w.Write("op2", "")
	assert.Equal(t, 2, w.Len())
}

func TestWAL_ConcurrentWriteAndCommit(t *testing.T) {
	w := New()

	var wg sync.WaitGroup
	const goroutines = 100

	entries := make([]Entry, goroutines)
	var mu sync.Mutex

	// 併發寫入
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			entry, _ := w.Write("op", "data")
			mu.Lock()
			entries[n] = entry
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	assert.Equal(t, goroutines, w.Len())

	// 併發 Commit 一半、Fail 一半
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				w.Commit(entries[n].ID)
			} else {
				w.Fail(entries[n].ID)
			}
		}(i)
	}
	wg.Wait()

	// 沒有 pending 了（全部都被 commit 或 fail）
	pending := w.Recover()
	assert.Empty(t, pending)
}

func TestWAL_Open_SurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.wal")

	// 第一次啟動：寫三筆，commit 一筆、fail 一筆、一筆停在 pending
	w1, err := Open(path)
	require.NoError(t, err)
	e1, err := w1.Write("op1", "data1")
	require.NoError(t, err)
	e2, err := w1.Write("op2", "data2")
	require.NoError(t, err)
	e3, err := w1.Write("op3", "data3")
	require.NoError(t, err)
	require.NoError(t, w1.Commit(e1.ID))
	require.NoError(t, w1.Fail(e3.ID))
	require.NoError(t, w1.Close())

	// 模擬崩潰後重啟：重新開檔，pending 的那筆還在
	w2, err := Open(path)
	require.NoError(t, err)
	defer w2.Close()

	assert.Equal(t, 1, w2.Len(), "已完成的記錄不會留在記憶體裡")
	pending := w2.Recover()
	require.Len(t, pending, 1)
	assert.Equal(t, e2.ID, pending[0].ID)
	assert.Equal(t, "data2", pending[0].Payload)

	// 新記錄的 ID 接續在舊記錄之後，不會重複
	e4, err := w2.Write("op4", "")
	require.NoError(t, err)
	assert.Equal(t, uint64(4), e4.ID)
}

func TestWAL_Open_SkipsTornLastLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.wal")

	w1, err := Open(path)
	require.NoError(t, err)
	_, err = w1.Write("op1", "data1")
	require.NoError(t, err)
	require.NoError(t, w1.Close())

	// 模擬崩潰時最後一行只寫了一半
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	_, err = f.WriteString(`{"id":2,"operation":"op2","pay`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	w2, err := Open(path)
	require.NoError(t, err)
	defer w2.Close()
	assert.Equal(t, 1, w2.Len(), "寫到一半的記錄應被略過")
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return strings.Count(string(data), "\n")
}

func TestWAL_CompactsWhileRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.wal")
	w, err := Open(path)
	require.NoError(t, err)
	defer w.Close()

	// 寫 1000 筆並全部完成，總共會寫 2000 行，超過壓縮門檻
	for i := 0; i < compactMinLines; i++ {
		e, err := w.Write("op", "")
		require.NoError(t, err)
		require.NoError(t, w.Commit(e.ID))
	}
	keep, err := w.Write("op", "still pending")
	require.NoError(t, err)

	assert.Less(t, countLines(t, path), compactMinLines, "檔案應已被壓縮，不會無限長大")
	assert.Equal(t, 1, w.Len())

	// 壓縮後仍能正常寫入與恢復
	require.NoError(t, w.Close())
	w2, err := Open(path)
	require.NoError(t, err)
	defer w2.Close()
	pending := w2.Recover()
	require.Len(t, pending, 1)
	assert.Equal(t, keep.ID, pending[0].ID)
}

func TestWAL_Open_CompactsFinishedEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.wal")
	w1, err := Open(path)
	require.NoError(t, err)
	for i := 0; i < 10; i++ {
		e, err := w1.Write("op", "")
		require.NoError(t, err)
		require.NoError(t, w1.Fail(e.ID))
	}
	require.NoError(t, w1.Close())
	assert.Equal(t, 20, countLines(t, path))

	w2, err := Open(path)
	require.NoError(t, err)
	defer w2.Close()
	assert.Equal(t, 0, countLines(t, path), "重新開啟時應只保留 pending 的記錄")
}

func TestWAL_RecoverReturnsCopy(t *testing.T) {
	w := New()
	w.Write("op1", "data1")

	pending1 := w.Recover()
	require.Len(t, pending1, 1)

	// 修改回傳值不影響 WAL 內部
	pending1[0].Status = StatusCommitted

	pending2 := w.Recover()
	require.Len(t, pending2, 1)
	assert.Equal(t, StatusPending, pending2[0].Status, "修改回傳值不應影響 WAL 內部")
}
