package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestApprovalWithdrawChecksExpiryBeforeSweep(t *testing.T) {
	db := newApprovalTestDB(t)
	svc := NewApprovalService(db)
	tk := submitOne(t, svc, 1, "instance_stop", map[string]any{"id": 7})
	svc.now = func() time.Time { return tk.ExpiresAt.Add(time.Minute) }
	_, err := svc.Withdraw(tk.ID, 2)
	require.ErrorIs(t, err, ErrApprovalNotFound)
	_, err = svc.Withdraw(tk.ID, 1)
	require.ErrorIs(t, err, ErrApprovalExpired)
	var stored model.ApprovalTicket
	require.NoError(t, db.First(&stored, tk.ID).Error)
	require.Equal(t, model.ApprovalStatusExpired, stored.Status)
}

func TestApprovalExpiredRetryDoesNotOfferWithdrawal(t *testing.T) {
	db := newApprovalTestDB(t)
	svc := NewApprovalService(db)
	args := SubmitApprovalParams{ApplicantUserID: 1, ApplicantKind: model.ApprovalApplicantAgent, TokenID: "9", Action: "instance_stop", TargetType: "instance", TargetID: "7", Payload: map[string]any{"id": 7}, Reason: "维护"}
	first, created, err := svc.SubmitApproval(args)
	require.NoError(t, err)
	require.True(t, created)
	retry, created, err := svc.SubmitApproval(args)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, first.ID, retry.ID)
	require.True(t, first.ExpiresAt.Equal(retry.ExpiresAt))
	svc.now = func() time.Time { return first.ExpiresAt.Add(time.Second) }
	expired, created, err := svc.SubmitApproval(args)
	require.ErrorIs(t, err, ErrApprovalExpired)
	require.False(t, created)
	require.Nil(t, expired)
	var stored model.ApprovalTicket
	require.NoError(t, db.First(&stored, first.ID).Error)
	require.Equal(t, model.ApprovalStatusExpired, stored.Status)
}
