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
	mu      sync.Mutex
	entries []Entry
	nextID  uint64
	file    *os.File
}

// New 建立一個純記憶體的 WAL（不寫檔案，程式結束就消失，適合測試）
func New() *WAL {
	return &WAL{
		entries: make([]Entry, 0),
		nextID:  1,
	}
}

// Open 開啟（或建立）WAL 檔案，並從檔案還原所有記錄
//
// 檔案格式是 JSON Lines：每一行是一筆 Entry 的完整快照，
// 同一個 ID 出現多次時，以最後一行為準（例如先 pending 後 committed）
func Open(path string) (*WAL, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("開啟 WAL 檔案失敗: %w", err)
	}

	w := New()
	index := make(map[uint64]int) // ID → entries 中的位置

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var e Entry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			// 崩潰時最後一行可能只寫了一半，跳過即可（那筆操作還沒真正開始）
			slog.Warn("WAL 略過損毀的記錄", "error", err)
			continue
		}
		if i, ok := index[e.ID]; ok {
			w.entries[i] = e
		} else {
			index[e.ID] = len(w.entries)
			w.entries = append(w.entries, e)
		}
		if e.ID >= w.nextID {
			w.nextID = e.ID + 1
		}
	}
	if err := scanner.Err(); err != nil {
		f.Close()
		return nil, fmt.Errorf("讀取 WAL 檔案失敗: %w", err)
	}

	w.file = f
	slog.Info("WAL 已開啟", "path", path, "entries", len(w.entries))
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
	return w.file.Sync()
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
	w.entries = append(w.entries, entry)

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
	return w.setStatus(id, StatusCommitted)
}

// Fail 將指定 ID 的記錄標記為失敗
//
// 在操作確定失敗、且已經善後（例如庫存已加回）時呼叫
func (w *WAL) Fail(id uint64) error {
	return w.setStatus(id, StatusFailed)
}

func (w *WAL) setStatus(id uint64, status EntryStatus) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	for i := range w.entries {
		if w.entries[i].ID == id {
			updated := w.entries[i]
			updated.Status = status
			if err := w.persist(updated); err != nil {
				return fmt.Errorf("WAL 更新狀態失敗: %w", err)
			}
			w.entries[i] = updated
			slog.Debug("WAL 更新狀態", "id", id, "status", status)
			return nil
		}
	}

	return fmt.Errorf("WAL 記錄不存在: id=%d", id)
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

	// 收集所有 pending 狀態的記錄（不修改原始 slice）
	pending := make([]Entry, 0)
	for _, entry := range w.entries {
		if entry.Status == StatusPending {
			pending = append(pending, entry)
		}
	}

	slog.Info("WAL 恢復", "pending_count", len(pending))
	return pending
}

// Len 回傳目前 WAL 中的總記錄數（含所有狀態）
func (w *WAL) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.entries)
}
