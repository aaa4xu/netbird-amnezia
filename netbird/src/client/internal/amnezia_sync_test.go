package internal

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/netbirdio/netbird/shared/management/proto"
)

func TestAmneziaSyncPeerConfig(t *testing.T) {
	same := &pb.PeerConfig{Amnezia: &pb.AmneziaProfile{Padding: 16}}
	changed := &pb.PeerConfig{Amnezia: &pb.AmneziaProfile{Padding: 20}}
	for _, tc := range []struct {
		name        string
		top, legacy *pb.PeerConfig
		reset       bool
	}{
		{"no config", nil, nil, false},
		{"top unchanged", same, nil, false},
		{"legacy unchanged", nil, same, false},
		{"top changed", changed, nil, true},
		{"legacy changed", nil, changed, true},
		{"legacy profile removed", nil, &pb.PeerConfig{}, true},
		{"prefer top", same, changed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(CtxInitState(t.Context()))
			defer cancel()
			e := &Engine{ctx: ctx, clientCancel: cancel, config: &EngineConfig{Amnezia: &pb.AmneziaProfile{Padding: 16}}}
			response := &pb.SyncResponse{PeerConfig: tc.top}
			if tc.legacy != nil {
				response.NetworkMap = &pb.NetworkMap{PeerConfig: tc.legacy}
			}
			err := e.handleSyncPeerConfig(response)
			_, stateErr := CtxGetState(ctx).Status()
			if tc.reset {
				require.ErrorIs(t, err, ErrResetConnection)
				require.ErrorIs(t, stateErr, ErrResetConnection)
				require.ErrorIs(t, ctx.Err(), context.Canceled)
			} else {
				require.NoError(t, err)
				require.NoError(t, stateErr)
				require.NoError(t, ctx.Err())
			}
		})
	}
}
