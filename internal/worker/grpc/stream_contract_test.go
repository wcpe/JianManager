package grpc

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/proto/workerpb"
)

type recordingEventStream[T any] struct {
	grpc.ServerStream
	ctx    context.Context
	events chan *T
}

func (s *recordingEventStream[T]) Context() context.Context { return s.ctx }
func (s *recordingEventStream[T]) Send(e *T) error          { s.events <- e; return nil }

func TestWorkerConcurrentEventStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := new(Server)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 3)
		all := &recordingEventStream[workerpb.PluginEvent]{ctx: ctx, events: make(chan *workerpb.PluginEvent, 4)}
		one := &recordingEventStream[workerpb.PluginEvent]{ctx: ctx, events: make(chan *workerpb.PluginEvent, 4)}
		log := &recordingEventStream[workerpb.InstanceEvent]{ctx: ctx, events: make(chan *workerpb.InstanceEvent, 4)}
		go func() { done <- srv.StreamPluginEvents(&workerpb.StreamPluginEventsRequest{}, all) }()
		go func() { done <- srv.StreamPluginEvents(&workerpb.StreamPluginEventsRequest{InstanceUuid: "a"}, one) }()
		go func() {
			done <- srv.StreamInstanceEvents(&workerpb.StreamInstanceEventsRequest{InstanceUuid: "a"}, log)
		}()
		synctest.Wait()
		require.Len(t, srv.pluginEventSubs, 2)
		require.Len(t, srv.eventSubs, 1)
		srv.EmitPluginEvent(&workerpb.PluginEvent{InstanceUuid: "b", Type: "heartbeat"})
		input := &workerpb.PluginEvent{InstanceUuid: "a", Type: "chat", Message: "a\xffb"}
		srv.EmitPluginEvent(input)
		srv.EmitOutput("b", "stdout", "other")
		srv.EmitOutput("a", "stdout", "first")
		synctest.Wait()
		require.Len(t, all.events, 2)
		require.Len(t, one.events, 1)
		require.Len(t, log.events, 1)
		require.Equal(t, "b", (<-all.events).InstanceUuid)
		got, second := <-all.events, <-one.events
		require.Equal(t, "a\uFFFDb", got.Message)
		require.True(t, proto.Equal(got, second))
		_, err := proto.Marshal(got)
		require.NoError(t, err)
		require.Equal(t, "a\xffb", input.Message)
		line := <-log.events
		require.Equal(t, "a", line.InstanceUuid)
		require.Equal(t, "stdout", line.Type)
		require.Equal(t, "first", line.Data)
		cancel()
		synctest.Wait()
		require.Len(t, done, 3)
		for range 3 {
			require.ErrorIs(t, <-done, context.Canceled)
		}
		require.Empty(t, srv.pluginEventSubs)
		require.Empty(t, srv.eventSubs)
	})
}
