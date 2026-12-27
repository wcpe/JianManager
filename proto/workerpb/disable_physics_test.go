package workerpb_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/protobuf/proto"
)

func TestBotAssignmentDisablePhysicsPresenceRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		flag *bool
	}{
		{name: "absent"},
		{name: "explicit false", flag: boolValue(false)},
		{name: "explicit true", flag: boolValue(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload, err := proto.Marshal(&workerpb.BotAssignment{
				BotUuid: "bot-physics", InstanceUuid: "instance-1", SessionUuid: "session-1",
				Generation: 1, DesiredState: "running", DisablePhysics: tt.flag,
			})
			require.NoError(t, err)
			var got workerpb.BotAssignment
			require.NoError(t, proto.Unmarshal(payload, &got))
			if tt.flag == nil {
				require.Nil(t, got.DisablePhysics)
				require.False(t, got.GetDisablePhysics())
				return
			}
			require.NotNil(t, got.DisablePhysics, "optional bool 必须保留显式 false 的 presence")
			require.Equal(t, *tt.flag, *got.DisablePhysics)
		})
	}
}

func boolValue(value bool) *bool {
	return &value
}
