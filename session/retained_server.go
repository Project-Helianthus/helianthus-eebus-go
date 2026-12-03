package session

import (
	spineapi "github.com/Project-Helianthus/helianthus-spine-go/api"
	"github.com/Project-Helianthus/helianthus-spine-go/model"
)

// restoreServerPairsLocked attaches durable pairs to the current native
// subscription manager so ordinary attached-driver feature updates can notify peers.
func (s *Instance) restoreServerPairsLocked(peer string) {
	if s.device == nil || s.hub != nil {
		return
	}
	remote := s.device.RemoteDeviceForSki(peer)
	if remote == nil || remote.Address() == nil {
		return
	}
	for _, item := range s.entriesOf(peer, RoleLocalServer) {
		pair := item.pair
		if !item.established || item.releaseQueued || pair.ServerFeatureType == "" ||
			pair.Client.Device == nil || *pair.Client.Device != *remote.Address() {
			continue
		}
		server := s.device.FeatureByAddress(&pair.Server)
		client := remote.FeatureByAddress(&pair.Client)
		if server == nil || client == nil || server.Address() == nil || client.Address() == nil ||
			!sameAddress(*server.Address(), pair.Server) || !sameAddress(*client.Address(), pair.Client) {
			continue
		}
		manager := s.device.SubscriptionManager()
		if hasNativeServerPair(manager, remote, pair) {
			continue
		}
		err := manager.AddSubscription(remote, model.SubscriptionManagementRequestCallType{
			ClientAddress: &pair.Client, ServerAddress: &pair.Server, ServerFeatureType: &pair.ServerFeatureType,
		})
		reportAsyncError("restore SPINE server subscription", err)
	}
}

func (s *Instance) removeNativeServerPairLocked(item *entry) {
	if s.device == nil || s.hub != nil || item.role != RoleLocalServer {
		return
	}
	remote := s.device.RemoteDeviceForSki(item.peer)
	if remote == nil {
		return
	}
	manager := s.device.SubscriptionManager()
	if !hasNativeServerPair(manager, remote, item.pair) {
		return
	}
	err := manager.RemoveSubscription(model.SubscriptionManagementDeleteCallType{
		ClientAddress: &item.pair.Client, ServerAddress: &item.pair.Server,
	}, remote)
	reportAsyncError("remove SPINE server subscription", err)
}

func hasNativeServerPair(manager spineapi.SubscriptionManagerInterface, remote spineapi.DeviceRemoteInterface, pair Pair) bool {
	for _, subscription := range manager.Subscriptions(remote) {
		client := subscription.ClientFeature
		server := subscription.ServerFeature
		if client.Device() == remote && sameAddress(*client.Address(), pair.Client) && sameAddress(*server.Address(), pair.Server) {
			return true
		}
	}
	return false
}
