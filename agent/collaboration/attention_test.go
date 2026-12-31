package collaboration

import (
	"context"
	"errors"
	"testing"
)

func TestAttentionReservationSkipsOnlyRuntimeInvestigations(t *testing.T) {
	store, _ := openTestStore(t)
	peer, errand := registerTestAgents(t, store)
	ctx := t.Context()
	req := PublishRequest{SenderID: errand.ID, SenderName: "Crude", RecipientIDs: []string{errand.ID}, IdempotencyKey: "attention:fixture", Body: "investigate", Origin: OriginRuntime, Kind: EventPeerNote}
	store.SetAttention(1, true)
	store.SetAttention(2, false)
	if _, err := store.PublishAttention(ctx, 1, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	store.SetAttention(3, true)
	first, err := store.PublishAttention(ctx, 3, req)
	if err != nil || first.Duplicate {
		t.Fatal(first, err)
	}
	reserve := ReserveRequest{RecipientID: errand.ID, RuntimeEpoch: errand.RuntimeEpoch, Limit: 1}
	jobs, err := store.ReservePending(ctx, reserve)
	if err != nil || len(jobs) != 1 || !jobs[0].DispatchAllowed() {
		t.Fatal(jobs, err)
	}
	store.SetAttention(4, false)
	if jobs[0].DispatchAllowed() {
		t.Fatal("reserved wake escaped quiet")
	}
	held := jobs[0].Delivery
	if _, err = store.ReleaseReservation(ctx, ReleaseRequest{DeliveryID: held.ID, RecipientID: errand.ID, RuntimeEpoch: errand.RuntimeEpoch, ExpectedVersion: held.Version, Reason: "paused"}); err != nil {
		t.Fatal(err)
	}
	if jobs, err = store.ReservePending(ctx, reserve); err != nil || len(jobs) != 0 {
		t.Fatal(jobs, err)
	}
	req.SenderID = peer.ID
	req.Origin = OriginPeer
	message, err := store.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err = store.ReservePending(ctx, reserve)
	if err != nil || len(jobs) != 1 || jobs[0].Event.ID != message.Event.ID || !jobs[0].DispatchAllowed() {
		t.Fatal(jobs, err)
	}
	store.SetAttention(5, true)
	jobs, err = store.ReservePending(ctx, reserve)
	if err != nil || len(jobs) != 1 || jobs[0].Event.ID != first.Event.ID || !jobs[0].DispatchAllowed() {
		t.Fatal(jobs, err)
	}
}
