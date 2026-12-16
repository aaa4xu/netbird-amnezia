package internal

import (
	"google.golang.org/protobuf/proto"

	pb "github.com/netbirdio/netbird/shared/management/proto"
)

// The top-level config is authoritative. Older syncs only populate NetworkMap.
// A sync without either config (e.g. a credentials refresh) changes neither setting.
func (e *Engine) handleSyncPeerConfig(update *pb.SyncResponse) error {
	pc := update.GetPeerConfig()
	if pc == nil {
		pc = update.GetNetworkMap().GetPeerConfig()
	}
	if pc == nil {
		return nil
	}
	if !proto.Equal(pc.GetAmnezia(), e.config.Amnezia) {
		_ = CtxGetState(e.ctx).Wrap(ErrResetConnection)
		e.clientCancel()
		return ErrResetConnection
	}
	e.handleAutoUpdateVersion(pc.GetAutoUpdate())
	return nil
}
