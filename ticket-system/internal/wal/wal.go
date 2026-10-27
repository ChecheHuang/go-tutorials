// Package wal 實作 Write-Ahead Log，確保程式崩潰後能找出「做到一半」的操作（第 40 課）
//
// WAL 的核心概念：
//   - 在執行任何副作用操作（扣庫存、建訂單等）之前，先將操作寫入日誌
//   - 操作完成後，將日誌標記為已提交（committed）或失敗（failed）
//   - 如果系統崩潰，重啟時可以透過 Recover() 找出所有 pending 的操作並善後
//
// 持久化方式：append-only 的 JSON Lines 檔案，每一行是一筆 Entry 的「最新狀態快照」。
// Write / Commit / Fail 都只在檔案尾端追加一行並 fsync；Open 時從頭讀一遍，
// 同一個 ID 以最後一行為準，就能還原崩潰前的狀態。
//
// 不會無限長大（第 49 課「記憶體一直漲」的教訓）：
//   - 記憶體中只保留 pending 的記錄，Commit / Fail 之後就移除
//   - 檔案會壓縮（compaction）：Open 時、以及檔案行數遠多於 pending 數時，
//     把檔案改寫成「只剩 pending 的記錄」
//
// 搭配搶票系統的使用情境：
//   - 使用者搶票 → 先寫 WAL（pending）→ 扣庫存 → 建訂單 → 送付款佇列
//   - 付款 Worker 處理完 → 標記 WAL（committed / failed）
//   - 程式崩潰重啟 → 讀取所有 pending 的 WAL 記錄 → 取消卡在半路的訂單
package wal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// compactMinLines 檔案至少累積這麼多行才考慮壓縮，避免頻繁改寫檔案
const compactMinLines = 1000

// EntryStatus 代表 WAL 記錄的狀態
type EntryStatus string

const (
	StatusPending   EntryStatus = "pending"   // 已寫入但尚未完成
	StatusCommitted EntryStatus = "committed" // 操作已成功完成
	StatusFailed    EntryStatus = "failed"    // 操作失敗
)

// Entry 代表一筆 WAL 記錄
//
// 每次對外部系統的寫入操作，都會先產生一筆 Entry：
//   - Operation: 操作類型（例如 "grab_ticket"）
//   - Payload:   操作的資料（JSON 序列化的內容）
//   - Status:    記錄目前的狀態（pending → committed 或 failed）
type Entry struct {
	ID        uint64      `json:"id"`
	Operation string      `json:"operation"`
	Payload   string      `json:"payload"`
	Status    EntryStatus `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
}

// WAL 是 Write-Ahead Log 的實作
//
// 使用 sync.Mutex 確保多個 goroutine 同時寫入時的執行緒安全
// file 為 nil 時是純記憶體模式（測試用）；用 Open 開啟時每次變更都會寫入檔案
type WAL struct {
	mu        sync.Mutex
	pending   []Entry // 只放還沒完成的記錄
	nextID    uint64
	path      string
	file      *os.File
	fileLines int // 檔案目前有幾行（用來決定何時壓縮）
}

// New 建立一個純記憶體的 WAL（不寫檔案，程式結束就消失，適合測試）
func New() *WAL {
	return &WAL{
		pending: make([]Entry, 0),
		nextID:  1,
	}
}

// Open 開啟（或建立）WAL 檔案，並從檔案還原所有 pending 記錄
//
// 檔案格式是 JSON Lines：每一行是一筆 Entry 的完整快照，
// 同一個 ID 出現多次時，以最後一行為準（例如先 pending 後 committed）。
// 讀完後會把檔案壓縮成只剩 pending 的記錄。
func Open(path string) (*WAL, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("開啟 WAL 檔案失敗: %w", err)
	}

	latest := make(map[uint64]Entry) // ID → 最新狀態
	order := make([]uint64, 0)       // 保留第一次出現的順序
	w := New()
	lines := 0

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines++
		var e Entry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			// 崩潰時最後一行可能只寫了一半，跳過即可（那筆操作還沒真正開始）
			slog.Warn("WAL 略過損毀的記錄", "error", err)
			continue
		}
		if _, ok := latest[e.ID]; !ok {
			order = append(order, e.ID)
		}
		latest[e.ID] = e
		if e.ID >= w.nextID {
			w.nextID = e.ID + 1
		}
	}
	if err := scanner.Err(); err != nil {
		f.Close()
		return nil, fmt.Errorf("讀取 WAL 檔案失敗: %w", err)
	}

	for _, id := range order {
		if e := latest[id]; e.Status == StatusPending {
			w.pending = append(w.pending, e)
		}
	}

	w.path = path
	w.file = f
	w.fileLines = lines

	if lines > len(w.pending) {
		w.mu.Lock()
		err := w.compact()
		ok := w.file != nil
		w.mu.Unlock()
		if !ok {
			return nil, err
		}
		if err != nil {
			// 壓縮只是最佳化：舊檔案仍完整，照常使用即可
			slog.Warn("WAL 開啟時壓縮失敗，沿用未壓縮的檔案", "error", err)
		}
	}

	slog.Info("WAL 已開啟", "path", path, "pending", len(w.pending))
	return w, nil
}

// Close 關閉 WAL 檔案（純記憶體模式下不做任何事）
func (w *WAL) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// persist 把一筆 Entry 追加到檔案並 fsync（呼叫端必須持有 w.mu）
//
// fsync 確保資料真的落到磁碟，而不是停在作業系統的快取裡——
// 「先寫日誌」只有在日誌真的寫進去之後才有意義
func (w *WAL) persist(e Entry) error {
	if w.file == nil {
		return nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := w.file.Write(append(line, '\n')); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	w.fileLines++
	return nil
}

// compact 把檔案改寫成只剩 pending 的記錄（呼叫端必須持有 w.mu）
//
// 步驟：先寫到暫存檔並 fsync → 關閉舊檔 → rename 蓋過舊檔 → 重新以 append 模式開啟。
// rename 是原子操作：就算壓縮到一半崩潰，磁碟上不是舊檔就是完整的新檔，不會半新半舊。
//
// 注意：如果全部記錄都已完成，壓縮後檔案是空的，下次啟動 ID 會從 1 重新開始。
// 這沒有問題，因為舊的 ID 都已經完成、不會再被查詢。
func (w *WAL) compact() error {
	if w.file == nil {
		return nil
	}
	tmpPath := w.path + ".tmp"
	tmp, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("WAL 壓縮失敗: %w", err)
	}
	bw := bufio.NewWriter(tmp)
	for _, e := range w.pending {
		line, err := json.Marshal(e)
		if err != nil {
			tmp.Close()
			return err
		}
		bw.Write(append(line, '\n'))
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		return fmt.Errorf("WAL 壓縮失敗: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("WAL 壓縮失敗: %w", err)
	}
	tmp.Close()

	// Windows 不能 rename 蓋過還開著的檔案，所以先關閉舊檔
	if err := w.file.Close(); err != nil {
		return fmt.Errorf("WAL 壓縮失敗: %w", err)
	}
	renameErr := os.Rename(tmpPath, w.path)

	// 不論 rename 成功與否都要重新開檔，否則之後的 Write 會失敗
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		w.file = nil
		return fmt.Errorf("WAL 壓縮後重新開檔失敗: %w", err)
	}
	w.file = f
	if renameErr != nil {
		return fmt.Errorf("WAL 壓縮失敗: %w", renameErr)
	}

	slog.Debug("WAL 已壓縮", "before_lines", w.fileLines, "after_lines", len(w.pending))
	w.fileLines = len(w.pending)
	return nil
}

// maybeCompact 檔案行數遠多於 pending 數時壓縮（呼叫端必須持有 w.mu）
func (w *WAL) maybeCompact() {
	if w.fileLines < compactMinLines || w.fileLines < 4*len(w.pending) {
		return
	}
	if err := w.compact(); err != nil {
		// 壓縮失敗不影響正確性：舊檔案仍完整，只是比較大
		slog.Error("WAL 壓縮失敗，稍後再試", "error", err)
	}
}

// Write 寫入一筆 pending 狀態的 WAL 記錄
//
// 在執行實際操作之前呼叫，確保即使後續操作失敗或系統崩潰，
// 我們仍然有記錄可以知道「有一個操作開始了」
// 寫檔失敗時回傳 error，呼叫端不應繼續執行後續操作
//
// 範例：
//
//	entry, err := wal.Write("grab_ticket", `{"event_id":1,"quantity":2}`)
//	if err != nil { return err }
//	// 接著扣庫存、建訂單 ...
//	wal.Commit(entry.ID)
func (w *WAL) Write(operation, payload string) (Entry, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	entry := Entry{
		ID:        w.nextID,
		Operation: operation,
		Payload:   payload,
		Status:    StatusPending,
		CreatedAt: time.Now(),
	}
	if err := w.persist(entry); err != nil {
		return Entry{}, fmt.Errorf("WAL 寫入失敗: %w", err)
	}
	w.nextID++
	w.pending = append(w.pending, entry)

	slog.Debug("WAL 寫入",
		"id", entry.ID,
		"operation", operation,
		"status", StatusPending,
	)

	return entry, nil
}

// Commit 將指定 ID 的記錄標記為已提交
//
// 在整個操作成功完成後呼叫，
// 表示這筆操作已經完成，不需要在崩潰恢復時處理
func (w *WAL) Commit(id uint64) error {
	return w.finish(id, StatusCommitted)
}

// Fail 將指定 ID 的記錄標記為失敗
//
// 在操作確定失敗、且已經善後（例如庫存已加回）時呼叫
func (w *WAL) Fail(id uint64) error {
	return w.finish(id, StatusFailed)
}

// finish 寫入最終狀態，並把記錄從記憶體中移除
func (w *WAL) finish(id uint64, status EntryStatus) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	for i := range w.pending {
		if w.pending[i].ID == id {
			done := w.pending[i]
			done.Status = status
			if err := w.persist(done); err != nil {
				return fmt.Errorf("WAL 更新狀態失敗: %w", err)
			}
			w.pending = append(w.pending[:i], w.pending[i+1:]...)
			slog.Debug("WAL 更新狀態", "id", id, "status", status)
			w.maybeCompact()
			return nil
		}
	}

	return fmt.Errorf("WAL 記錄不存在或已完成: id=%d", id)
}

// Recover 回傳所有 pending 狀態的記錄，用於崩潰後的恢復
//
// 系統重啟時呼叫此方法，取得所有「已寫入但尚未完成」的操作，
// 然後逐一善後（重新執行或補償），處理完再 Commit / Fail
//
// 範例：
//
//	for _, entry := range wal.Recover() {
//	    // 根據 entry.Operation 和 entry.Payload 決定怎麼善後
//	    compensate(entry)
//	    wal.Fail(entry.ID)
//	}
func (w *WAL) Recover() []Entry {
	w.mu.Lock()
	defer w.mu.Unlock()

	// 回傳複本，呼叫端修改不會影響 WAL 內部
	pending := make([]Entry, len(w.pending))
	copy(pending, w.pending)

	slog.Info("WAL 恢復", "pending_count", len(pending))
	return pending
}

// Len 回傳目前尚未完成（pending）的記錄數
func (w *WAL) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending)
}
