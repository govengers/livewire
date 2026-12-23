package livewire_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/govengers/livewire"
)

// demotable is a socket of an admin with a subscription that shows a secret.
func demotable(t *testing.T) (*testbed, *client) {
	t.Helper()
	bed := newTestbed(t, nil)
	bed.identities.set(admin("ada"))
	bed.world.put(gadget{ID: "a", Name: "Anchor", Secret: "s3cret"})
	socket := bed.dial("ada")
	subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets", nil, nil))
	require.Contains(t, string(socket.push().Payload), "s3cret")
	return bed, socket
}

// holdRevalidation makes the revalidation's own Identify wait with its answer.
func holdRevalidation(bed *testbed) (release func()) {
	hold := make(chan struct{})
	bed.identities.hold.Store(&hold)
	bed.engine.RevalidateAll()
	<-bed.identities.held
	return func() { close(hold) }
}

func TestARerunAfterRevalidateAllNeverUsesTheKeptIdentity(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.set(person("ada", roleReader))
	release := holdRevalidation(bed)
	defer release()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

func TestAnIdentityReadBeforeTheDropDoesNotCount(t *testing.T) {
	bed, socket := demotable(t)
	hold := make(chan struct{})
	bed.identities.hold.Store(&hold)
	query := socket.send(livewire.OperationQuery, "gadgets", nil, nil)
	<-bed.identities.held // read the admin
	bed.identities.set(person("ada", roleReader))
	bed.identities.fail(errors.New("down"))
	bed.engine.RevalidateAll()
	close(hold)
	require.True(t, socket.response(query).OK)
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	socket.noPush(100 * time.Millisecond)
	bed.identities.fail(nil)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

func TestAFailedLookupAfterADropDeliversNothing(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.set(person("ada", roleReader))
	bed.identities.fail(errors.New("down"))
	bed.engine.RevalidateAll()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	socket.noPush(100 * time.Millisecond)
	bed.identities.fail(nil)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

func TestARemovedPersonGetsNoPushBeforeTheClose(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.revoke("ada")
	release := holdRevalidation(bed)
	defer release()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.Equal(t, livewire.CloseIdentityGone, socket.closeCode())
	require.Empty(t, socket.pushes)
}

func TestARerunUnderWayWhenTheIdentityIsDroppedIsReadAgain(t *testing.T) {
	bed, socket := demotable(t)
	block := make(chan struct{})
	bed.world.block.Store(&block)
	loads := bed.world.loads.Load()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+1 }, frameWait, time.Millisecond)
	bed.identities.set(person("ada", roleReader))
	release := holdRevalidation(bed)
	defer release()
	bed.world.block.Store(nil)
	close(block)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

// The tick asks again but keeps what it has: a source that fails for a moment costs no push.
func TestTheTickKeepsTheIdentityWhenTheSourceFails(t *testing.T) {
	bed, socket := demotable(t)
	calls := bed.identities.calls.Load()
	bed.identities.fail(errors.New("down"))
	bed.engine.Tick()
	require.Eventually(t, func() bool { return bed.identities.calls.Load() == calls+1 }, frameWait, time.Millisecond)
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.Contains(t, string(socket.push().Payload), "Anchor 2")
}

func TestADropOfAnotherOwnerKeepsTheIdentity(t *testing.T) {
	bed, socket := demotable(t)
	calls := bed.identities.calls.Load()
	bed.engine.RevalidateOwner("test:nobody")
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	socket.push()
	require.Equal(t, calls, bed.identities.calls.Load())
}

func TestADropLeavesTheSocketOfANewSignIn(t *testing.T) {
	bed, old := demotable(t)
	bed.identities.revoke("ada")
	release := holdRevalidation(bed) // the old session's answer: gone
	bed.identities.set(person("ada", roleReader))
	fresh := bed.dial("ada")
	subscribed(t, fresh.do(livewire.OperationSubscribe, "gadgets", nil, nil))
	require.NotContains(t, string(fresh.push().Payload), "s3cret")
	release()
	require.Equal(t, livewire.CloseIdentityGone, old.closeCode())
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.NotContains(t, string(fresh.push().Payload), "s3cret")
}
