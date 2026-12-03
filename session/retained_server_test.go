package session

import (
	"encoding/json"
	"testing"

	"github.com/Project-Helianthus/helianthus-spine-go/model"
	"github.com/Project-Helianthus/helianthus-spine-go/spine"
	"github.com/Project-Helianthus/helianthus-spine-go/util"
)

func TestAttachedServerNotifiesAfterReopenWithoutAnotherSubscribe(t *testing.T) {
	root := t.TempDir()
	first := newAttachedMeasurementPeer(t, root)
	first.subscriptionCommand(t, model.CmdType{NodeManagementSubscriptionRequestCall: &model.NodeManagementSubscriptionRequestCallType{
		SubscriptionRequest: subscriptionRequestFor(first.pair),
	}})
	first.requireUpdateNotifications(t, 1)
	attachCheck(t, first.session.Close())

	reopened := newAttachedMeasurementPeer(t, root)
	if !pairEstablished(reopened.session, skiRemoteA, reopened.pair) {
		t.Fatal("the accepted server pair was not reloaded")
	}
	reopened.requireUpdateNotifications(t, 1)
	attachCheck(t, reopened.session.Reconcile(skiRemoteA))
	reopened.requireUpdateNotifications(t, 1)

	reopened.subscriptionCommand(t, model.CmdType{NodeManagementSubscriptionDeleteCall: &model.NodeManagementSubscriptionDeleteCallType{
		SubscriptionDelete: &model.SubscriptionManagementDeleteCallType{ClientAddress: &reopened.pair.Client, ServerAddress: &reopened.pair.Server},
	}})
	reopened.requireUpdateNotifications(t, 0)
	attachCheck(t, reopened.session.Close())

	deleted := newAttachedMeasurementPeer(t, root)
	deleted.requireUpdateNotifications(t, 0)
	deleted.subscriptionCommand(t, model.CmdType{NodeManagementSubscriptionRequestCall: &model.NodeManagementSubscriptionRequestCallType{
		SubscriptionRequest: subscriptionRequestFor(deleted.pair),
	}})
	deleted.requireUpdateNotifications(t, 1)
	attachCheck(t, deleted.session.Trust(skiRemoteA, false))
	deleted.requireUpdateNotifications(t, 0)
	attachCheck(t, deleted.session.Close())

	revoked := newAttachedMeasurementPeer(t, root)
	revoked.requireUpdateNotifications(t, 0)
}

func TestAttachedServerRetirementSurvivesFailedDeleteSend(t *testing.T) {
	for _, outcome := range []string{"reconcile", "reopen"} {
		t.Run(outcome, func(t *testing.T) {
			root := t.TempDir()
			peer := newAttachedMeasurementPeer(t, root)
			peer.subscriptionCommand(t, model.CmdType{NodeManagementSubscriptionRequestCall: &model.NodeManagementSubscriptionRequestCallType{
				SubscriptionRequest: subscriptionRequestFor(peer.pair),
			}})
			peer.requireUpdateNotifications(t, 1)
			peer.transport.failDelete = 1
			attachCheck(t, peer.session.ReleaseServer(skiRemoteA, peer.pair))
			if len(peer.transport.deletes) != 0 {
				t.Fatal("the first delete did not fail as scheduled")
			}
			peer.requireUpdateNotifications(t, 0)
			switch outcome {
			case "reconcile":
				attachCheck(t, peer.session.Reconcile(skiRemoteA))
				if sent := peer.transport.deletes; len(sent) != 1 || !sameAddress(sent[0].del.Server, peer.pair.Server) ||
					!sameAddress(sent[0].del.Client, peer.pair.Client) {
					t.Fatalf("delete retry sent %+v", sent)
				}
				peer.requireUpdateNotifications(t, 0)
			case "reopen":
				attachCheck(t, peer.session.Close())
				reopened := newAttachedMeasurementPeer(t, root)
				reopened.requireUpdateNotifications(t, 0)
				if pairEstablished(reopened.session, skiRemoteA, reopened.pair) {
					t.Fatal("reopen restored an explicitly released pair")
				}
			}
		})
	}
}

type attachedMeasurementPeer struct {
	session   *Instance
	transport *offlinePeer
	device    *spine.DeviceLocal
	server    *spine.FeatureLocal
	remote    *spine.DeviceRemote
	writer    *captureWriter
	pair      Pair
	counter   model.MsgCounterType
}

func newAttachedMeasurementPeer(t *testing.T, root string) *attachedMeasurementPeer {
	t.Helper()
	device := newAttachDevice("measurement-server")
	entity := spine.NewEntityLocal(device, model.EntityTypeTypeCEM, []model.AddressEntityType{1}, 0)
	server := spine.NewFeatureLocal(3, entity, model.FeatureTypeTypeMeasurement, model.RoleTypeServer)
	server.AddFunctionType(model.FunctionTypeMeasurementListData, true, false)
	entity.AddFeature(server)
	device.AddEntity(entity)

	writer := &captureWriter{}
	remote := spine.NewDeviceRemote(device, skiRemoteA, spine.NewSender(writer))
	remote.UpdateDevice(&model.NetworkManagementDeviceDescriptionDataType{
		DeviceAddress: &model.DeviceAddressType{Device: util.Ptr(model.AddressDeviceType("measurement-client"))},
	})
	remoteEntity := spine.NewEntityRemote(remote, model.EntityTypeTypeCEM, []model.AddressEntityType{2})
	client := spine.NewFeatureRemote(4, remoteEntity, model.FeatureTypeTypeMeasurement, model.RoleTypeClient)
	remoteEntity.AddFeature(client)
	remote.AddEntity(remoteEntity)
	device.AddRemoteDeviceForSki(skiRemoteA, remote)

	transport := &offlinePeer{}
	session := mustAttach(t, AttachConfig{Device: device, StateRoot: root, Transport: transport})
	attachCheck(t, session.Trust(skiRemoteA, true))
	attachCheck(t, session.Connect(skiRemoteA, true))
	return &attachedMeasurementPeer{
		session: session, transport: transport, device: device, server: server, remote: remote, writer: writer,
		pair: Pair{Client: *client.Address(), Server: *server.Address(), ServerFeatureType: model.FeatureTypeTypeMeasurement},
	}
}

func (p *attachedMeasurementPeer) subscriptionCommand(t *testing.T, cmd model.CmdType) {
	t.Helper()
	p.counter++
	destination := p.session.PrimaryNodeManagement()
	attachCheck(t, p.device.ProcessCmd(model.DatagramType{
		Header: model.HeaderType{
			AddressSource: spine.NodeManagementAddress(p.remote.Address()), AddressDestination: &destination,
			MsgCounter: &p.counter, CmdClassifier: util.Ptr(model.CmdClassifierTypeCall),
		},
		Payload: model.PayloadType{Cmd: []model.CmdType{cmd}},
	}, p.remote))
}

func (p *attachedMeasurementPeer) requireUpdateNotifications(t *testing.T, want int) {
	t.Helper()
	before := len(p.writer.snapshot())
	p.server.SetData(model.FunctionTypeMeasurementListData, &model.MeasurementListDataType{})
	got := 0
	for _, wire := range p.writer.snapshot()[before:] {
		var datagram model.Datagram
		attachCheck(t, json.Unmarshal(wire, &datagram))
		header := datagram.Datagram.Header
		if header.CmdClassifier == nil || *header.CmdClassifier != model.CmdClassifierTypeNotify {
			continue
		}
		if !sameAddress(p.pair.Server, *header.AddressSource) || !sameAddress(p.pair.Client, *header.AddressDestination) {
			t.Fatalf("notification sent on the wrong pair: %s", wire)
		}
		for _, cmd := range datagram.Datagram.Payload.Cmd {
			if cmd.MeasurementListData != nil {
				got++
			}
		}
	}
	if got != want {
		t.Fatalf("ordinary SetData emitted %d measurement notifications, want %d", got, want)
	}
}
