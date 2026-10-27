package config

import (
	"log"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	WAL      WALConfig
	Redis    RedisConfig
	Log      LogConfig
	GRPC     GRPCConfig
}

type ServerConfig struct {
	Port           string
	Mode           string
	AllowedOrigins []string // WebSocket / CORS 白名單，空陣列時允許所有來源（僅限開發環境）
}

type DatabaseConfig struct {
	DSN             string
	MaxOpenConns    int           // 連線池上限（第 48 課）：不設的話預設無上限，流量一大就把 DB 打爆
	MaxIdleConns    int           // 閒置連線保留數
	ConnMaxLifetime time.Duration // 連線最長存活時間，避免用到被 DB / 防火牆悄悄斷掉的舊連線
}

type WALConfig struct {
	Path string // WAL 檔案路徑（第 40 課），崩潰重啟後靠它找出做到一半的搶票
}

type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

type LogConfig struct {
	Level  string
	Format string
}

type GRPCConfig struct {
	Port string
}

func Load() *Config {
	v := viper.New()
	v.SetConfigName("config")
	v.SetConfigType("yaml")
	v.AddConfigPath(".")

	v.SetDefault("server.port", "8080")
	v.SetDefault("server.mode", "debug")
	v.SetDefault("server.allowed_origins", []string{})
	v.SetDefault("database.dsn", "ticket.db")
	v.SetDefault("database.max_open_conns", 10)
	v.SetDefault("database.max_idle_conns", 10)
	v.SetDefault("database.conn_max_lifetime", "30m")
	v.SetDefault("wal.path", "ticket.wal")
	v.SetDefault("redis.addr", "localhost:6379")
	v.SetDefault("redis.password", "")
	v.SetDefault("redis.db", 0)
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "text")
	v.SetDefault("grpc.port", "9090")

	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		log.Printf("[設定] 未找到 config.yaml，使用預設值")
	}

	return &Config{
		Server: ServerConfig{
			Port:           v.GetString("server.port"),
			Mode:           v.GetString("server.mode"),
			AllowedOrigins: v.GetStringSlice("server.allowed_origins"),
		},
		Database: DatabaseConfig{
			DSN:             v.GetString("database.dsn"),
			MaxOpenConns:    v.GetInt("database.max_open_conns"),
			MaxIdleConns:    v.GetInt("database.max_idle_conns"),
			ConnMaxLifetime: v.GetDuration("database.conn_max_lifetime"),
		},
		WAL:   WALConfig{Path: v.GetString("wal.path")},
		Redis: RedisConfig{Addr: v.GetString("redis.addr"), Password: v.GetString("redis.password"), DB: v.GetInt("redis.db")},
		Log:   LogConfig{Level: v.GetString("log.level"), Format: v.GetString("log.format")},
		GRPC:  GRPCConfig{Port: v.GetString("grpc.port")},
	}
}
