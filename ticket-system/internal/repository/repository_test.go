package repository

import (
	"context"
	"path/filepath"
	"testing"

	"ticket-system/internal/domain"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestRepository_CanceledContext ctx 被取消後，repository 不會再去跟 DB 要連線，直接回傳 context.Canceled
// （HTTP 客戶端斷線時，handler 傳下來的 ctx 就是這樣被取消的）
func TestRepository_CanceledContext(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&domain.Event{}, &domain.Order{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })

	events := NewEventRepository(db)
	event := &domain.Event{Name: "測試演唱會", TotalTickets: 10, Price: 1000}
	require.NoError(t, events.Create(context.Background(), event))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = events.FindByID(ctx, event.ID)
	assert.ErrorIs(t, err, context.Canceled)

	_, err = NewOrderWriteRepository(db).HasActiveOrder(ctx, event.ID, "alice")
	assert.ErrorIs(t, err, context.Canceled)

	_, err = NewOrderReadRepository(db).FindByUserID(ctx, "alice")
	assert.ErrorIs(t, err, context.Canceled)
}
