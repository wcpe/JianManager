package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestSecretRevealService_MetadataAndOneTimeConsume(t *testing.T) {
	svc, _ := newClientChannelSvcWithEnc(t)
	require.NoError(t, svc.db.AutoMigrate(&model.AgentSecretRevealGrant{}))
	_, err := svc.CreateChannel("skyblock-s1", "空岛一服", "", 7)
	require.NoError(t, err)
	key, plaintext, err := svc.CreateKey("skyblock-s1", "正式包", "", nil)
	require.NoError(t, err)

	reveal := NewSecretRevealService(svc.db, svc)
	items, err := reveal.MetadataList(7, "skyblock-s1")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "pull-key/skyblock-s1/"+uintString(key.ID), items[0].Ref)
	require.NotContains(t, items[0].KeyPrefix, plaintext)
	require.NotContains(t, items[0].KeyPrefix, key.KeyHash)

	owner := &AgentPrincipal{TokenID: 11}
	grant, err := reveal.RequestReveal(owner, 7, items[0].Ref, "排障核验", "test-reveal-1")
	require.NoError(t, err)
	require.NotEmpty(t, grant.RevealID)
	require.NotContains(t, grant.RevealID, plaintext)

	other := &AgentPrincipal{TokenID: 12}
	_, err = reveal.Consume(other, 7, grant.RevealID)
	require.ErrorIs(t, err, ErrSecretRevealInvalid, "非原 Token 不得消费")

	consumed, err := reveal.Consume(owner, 7, grant.RevealID)
	require.NoError(t, err)
	require.Equal(t, plaintext, consumed.Value)
	require.Equal(t, items[0].Ref, consumed.SecretRef)

	_, err = reveal.Consume(owner, 7, grant.RevealID)
	require.ErrorIs(t, err, ErrSecretRevealInvalid, "一次性凭据不得重复消费")
}

func TestSecretRevealService_RejectsInvalidRef(t *testing.T) {
	svc, _ := newClientChannelSvcWithEnc(t)
	reveal := NewSecretRevealService(svc.db, svc)
	for _, ref := range []string{"../etc/passwd", "pull-key/skyblock-s1/0", "pull-key/skyblock-s1/x", "pull-key/bad channel/1"} {
		if _, _, ok := ParseSecretRef(ref); ok {
			t.Fatalf("非法引用不应通过: %q", ref)
		}
	}
	_, err := reveal.RequestReveal(&AgentPrincipal{TokenID: 1}, 1, "../etc/passwd", "x", "test-invalid")
	require.ErrorIs(t, err, ErrSecretRefInvalid)
}

func uintString(v uint) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
