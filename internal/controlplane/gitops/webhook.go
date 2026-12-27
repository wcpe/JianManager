package gitops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
)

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
	s.enqueue(src.Revision, "webhook")
	return true, nil
}
