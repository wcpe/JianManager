package grpc

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/platform/mcbotartifact"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type testArtifactStream struct {
	workerpb.WorkerService_InstallMcbotServer
	frames []*workerpb.InstallMcbotRequest
	reply  *workerpb.InstallMcbotResponse
}

func (t *testArtifactStream) Context() context.Context { return context.Background() }
func (t *testArtifactStream) Recv() (*workerpb.InstallMcbotRequest, error) {
	if len(t.frames) == 0 {
		return nil, io.EOF
	}
	frame := t.frames[0]
	t.frames = t.frames[1:]
	return frame, nil
}
func (t *testArtifactStream) SendAndClose(r *workerpb.InstallMcbotResponse) error {
	t.reply = r
	return nil
}

type testArtifactManager struct {
	botManager
	got  []byte
	fail error
}

func (m *testArtifactManager) InstallApprovedRuntime(ctx context.Context, version, digest string, size int64, src io.Reader) (bool, error) {
	if m.fail != nil {
		return false, m.fail
	}
	var err error
	m.got, err = io.ReadAll(src)
	return true, err
}
func TestInstallMcbotStream(t *testing.T) {
	h := &workerpb.McbotArtifact{Version: "v1.0.0", Sha256: strings.Repeat("b", 64), Size: 4}
	first := &workerpb.InstallMcbotRequest{Payload: &workerpb.InstallMcbotRequest_Artifact{Artifact: h}}
	data := func(b []byte) *workerpb.InstallMcbotRequest {
		return &workerpb.InstallMcbotRequest{Payload: &workerpb.InstallMcbotRequest_Data{Data: b}}
	}
	m := &testArtifactManager{}
	s := &Server{botMgr: m}
	for _, frames := range [][]*workerpb.InstallMcbotRequest{nil, {nil}, {data([]byte("a"))}, {first, first}, {first, nil}, {first, data(nil)}, {first, data(make([]byte, mcbotartifact.ChunkBytes+1))}} {
		stream := &testArtifactStream{frames: frames}
		require.Equal(t, codes.InvalidArgument, status.Code(s.InstallMcbot(stream)))
		require.Nil(t, stream.reply)
	}
	stream := &testArtifactStream{frames: []*workerpb.InstallMcbotRequest{first, data([]byte("ab")), data([]byte("cd"))}}
	require.NoError(t, s.InstallMcbot(stream))
	require.Equal(t, "abcd", string(m.got))
	require.Same(t, h, stream.reply.Installed)
	require.True(t, stream.reply.Changed)
	for err, code := range map[error]codes.Code{bot.ErrRuntimeBusy: codes.FailedPrecondition, bot.ErrRuntimeUnapproved: codes.PermissionDenied, bot.ErrRuntimeInvalid: codes.InvalidArgument, io.ErrClosedPipe: codes.Aborted} {
		m.fail = err
		require.Equal(t, code, status.Code(s.InstallMcbot(&testArtifactStream{frames: []*workerpb.InstallMcbotRequest{first}})))
	}
}
