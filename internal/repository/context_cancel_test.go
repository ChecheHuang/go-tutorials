package repository

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"blog-api/internal/domain"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newTestDB 在 t.TempDir() 建立一個真實的 SQLite 檔案資料庫，測試結束自動清掉
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := filepath.Join(t.TempDir(), "test.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&domain.User{}, &domain.Article{}, &domain.Comment{}))

	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })

	return db
}

// TestRepository_CanceledContext 證明 ctx 真的有傳到資料層：
// ctx 已取消時，repository 不會執行查詢，而是回傳 context.Canceled
func TestRepository_CanceledContext(t *testing.T) {
	db := newTestDB(t)
	articleRepo := NewArticleRepository(db)
	userRepo := NewUserRepository(db)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 先取消，模擬 client 已經斷線

	t.Run("ArticleRepository.FindAll", func(t *testing.T) {
		_, _, err := articleRepo.FindAll(ctx, domain.ArticleQuery{})
		require.Error(t, err)
		require.True(t, errors.Is(err, context.Canceled), "應該是 context.Canceled，但得到：%v", err)
	})

	t.Run("ArticleRepository.Create（交易）", func(t *testing.T) {
		err := articleRepo.Create(ctx, &domain.Article{Title: "t", Content: "c", UserID: 1})
		require.Error(t, err)
		require.True(t, errors.Is(err, context.Canceled), "應該是 context.Canceled，但得到：%v", err)
	})

	t.Run("UserRepository.FindByEmail", func(t *testing.T) {
		_, err := userRepo.FindByEmail(ctx, "alice@example.com")
		require.Error(t, err)
		require.True(t, errors.Is(err, context.Canceled), "應該是 context.Canceled，但得到：%v", err)
	})

	t.Run("對照組：未取消的 ctx 正常執行", func(t *testing.T) {
		_, total, err := articleRepo.FindAll(context.Background(), domain.ArticleQuery{})
		require.NoError(t, err)
		require.Equal(t, int64(0), total)
	})
}
