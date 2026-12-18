package gitops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	deliveryLimit = 4096
	deliveryTTL   = 24 * time.Hour
)

type deliveryKey struct {
	revision uint64
	digest   [sha256.Size]byte
}

type deliveryEntry struct {
	key     deliveryKey
	expires time.Time
}

// 投递头长度由发送方决定，只保留定长摘要。首次登记后不续期，队首总是最早到期。
type deliveryWindow struct {
	mu    sync.Mutex
	seen  map[deliveryKey]struct{}
	queue []deliveryEntry
}

func (w *deliveryWindow) first(revision uint64, delivery string) bool {
	key := deliveryKey{revision, sha256.Sum256([]byte(delivery))}
	// 锁序只有 mu。最坏淘汰 4096 个内存键，摘要计算、数据库读写和调度均在锁外。
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if w.seen == nil {
		w.seen = make(map[deliveryKey]struct{})
	}
	for len(w.queue) > 0 && !now.Before(w.queue[0].expires) {
		w.removeOldest()
	}
	if _, exists := w.seen[key]; exists {
		return false
	}
	if len(w.queue) == deliveryLimit {
		w.removeOldest()
	}
	w.seen[key] = struct{}{}
	w.queue = append(w.queue, deliveryEntry{key, now.Add(deliveryTTL)})
	return true
}

func (w *deliveryWindow) removeOldest() {
	delete(w.seen, w.queue[0].key)
	w.queue = w.queue[1:]
}

// Webhook 只以验签后的推送作为唤醒信号，观测结果始终来自主动查询。
func (s *Service) Webhook(ctx context.Context, event, signature, delivery string, body io.Reader) (bool, error) {
	src, err := s.Source(ctx)
	if err != nil {
		return false, err
	}
	if src == nil || !src.Enabled || src.WebhookEnv == "" {
		return false, ErrNotFound
	}
	secret, err := resolve(src.WebhookEnv, webhookPattern)
	if err != nil {
		return false, err
	}
	const maxPayload = 2 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxPayload+1))
	if err != nil {
		return false, ErrInvalidRequest
	}
	if len(data) > maxPayload {
		return false, ErrPayloadTooLarge
	}
	raw, ok := strings.CutPrefix(signature, "sha256=")
	if !ok || len(raw) != 2*sha256.Size {
		return false, ErrSignature
	}
	sig, err := hex.DecodeString(raw)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(data)
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return false, ErrSignature
	}
	if event != "push" {
		return false, nil
	}
	var push struct {
		Ref        string `json:"ref"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if delivery == "" || json.Unmarshal(data, &push) != nil || push.Ref == "" || push.Repository.FullName == "" {
		return false, ErrInvalidRequest
	}
	if !strings.EqualFold(push.Repository.FullName, src.Owner+"/"+src.Repo) || push.Ref != "refs/heads/"+src.Branch {
		return false, nil
	}
	if s.deliveries.first(src.Revision, delivery) {
		s.enqueue(src.Revision, "webhook")
	}
	return true, nil
}
