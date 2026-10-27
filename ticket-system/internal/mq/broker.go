// Package mq 用 Go channel 實作 In-Memory Message Queue（第 32 課）
// 生產環境應替換為 Redis Streams / RabbitMQ / Kafka
package mq

import (
	"log/slog"
	"sync"
	"time"
)

// Message 訊息結構
type Message struct {
	Topic     string
	Payload   any
	CreatedAt time.Time
}

// Broker 訊息代理（用 channel 實作的 Pub/Sub）
// TS: 最像 Node 的 EventEmitter（同一個 process 內 pub/sub）；正式環境會換成 BullMQ / kafkajs / amqplib。差別：每個訂閱者拿到的是一條有緩衝的 channel，訊息會排隊等消費者來拿，而 EventEmitter 是 emit 當下同步呼叫 listener。
type Broker struct {
	mu          sync.RWMutex
	subscribers map[string][]chan Message
	bufferSize  int
	closed      bool // 關閉後禁止 Publish，防止 shutdown 期間訊息遺失
}

// NewBroker 建立訊息代理
func NewBroker(bufferSize int) *Broker {
	return &Broker{
		subscribers: make(map[string][]chan Message),
		bufferSize:  bufferSize,
	}
}

// Subscribe 訂閱主題，回傳接收 channel
func (b *Broker) Subscribe(topic string) <-chan Message {
	b.mu.Lock()
	defer b.mu.Unlock()

	// TS: emitter.on(topic, handler)。差別：不是註冊 callback，而是回傳一條唯讀 channel（<-chan），由訂閱者自己用 for/select 去拉訊息。
	ch := make(chan Message, b.bufferSize)
	b.subscribers[topic] = append(b.subscribers[topic], ch)
	slog.Debug("訂閱主題", "topic", topic, "subscribers", len(b.subscribers[topic]))
	return ch
}

// Publish 發布訊息到主題（非阻塞，滿了就丟棄並記錄警告）
//
// 設計要點：
//   - RWMutex 的 RLock 保證 Publish 與 Close 互斥，不會 send on closed channel
//   - closed flag 作為額外防護，避免 Close 完成後仍有 Publish 呼叫靜默丟失訊息
func (b *Broker) Publish(topic string, payload any) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		slog.Warn("Broker 已關閉，訊息被丟棄", "topic", topic)
		return
	}

	msg := Message{
		Topic:     topic,
		Payload:   payload,
		CreatedAt: time.Now(),
	}

	// TS: await queue.add(topic, payload)（BullMQ 會存進 Redis，不會因為消費者慢就丟）。差別：這裡 select + default 是「非阻塞送出」，buffer 滿了就直接丟棄，而且 process 一掛訊息全沒——教學用，不保證送達。
	for _, ch := range b.subscribers[topic] {
		select {
		case ch <- msg:
		default:
			slog.Warn("訊息佇列已滿，丟棄訊息", "topic", topic)
		}
	}
}

// Close 關閉所有訂閱 channel（可安全重複呼叫）
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}
	b.closed = true

	// TS: emitter.removeAllListeners()。差別：close(ch) 會讓訂閱者的 `msg, ok := <-ch` 收到 ok=false，worker 因此知道「不會再有訊息」而結束迴圈。
	for topic, subs := range b.subscribers {
		for _, ch := range subs {
			close(ch)
		}
		delete(b.subscribers, topic)
	}
	slog.Info("Broker 已關閉")
}
