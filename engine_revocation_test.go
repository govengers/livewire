package livewire_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/govengers/auth"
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
func holdRevalidation(bed *testbed, revalidate func()) (release func()) {
	hold := make(chan struct{})
	bed.identities.hold.Store(&hold)
	revalidate()
	<-bed.identities.held
	return func() { close(hold) }
}

func TestARerunAfterRevalidateAllNeverUsesTheKeptIdentity(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.set(person("ada", roleReader))
	release := holdRevalidation(bed, bed.engine.RevalidateAll)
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
	release := holdRevalidation(bed, bed.engine.RevalidateAll)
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
	release := holdRevalidation(bed, bed.engine.RevalidateAll)
	defer release()
	bed.world.block.Store(nil)
	close(block)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

// The tick asks again but keeps what it has: a source that fails for a moment costs no push.
func TestTheTickKeepsTheIdentityWhenTheSourceFails(t *testing.T) {
	const interval = 2 * time.Second // the tick comes a quarter of it after the last lookup
	started := time.Now()
	bed := newTestbed(t, func(options *livewire.EngineOptions) { options.RevalidateInterval = interval })
	socket := bed.dial("ada")
	subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets", nil, nil))
	socket.push()
	time.Sleep(time.Until(started.Add(interval * 3 / 4)))
	require.True(t, socket.do(livewire.OperationQuery, "gadgets", nil, nil).OK)
	calls := bed.identities.calls.Load()
	bed.identities.fail(errors.New("down"))
	require.Eventually(t, func() bool { return bed.identities.calls.Load() == calls+1 }, frameWait, time.Millisecond)
	bed.world.put(gadget{ID: "a", Name: "Anchor"})
	bed.world.change("a", "")
	require.Contains(t, string(socket.push().Payload), "Anchor")
}

func TestRevalidateOwnerDropsTheIdentityOfTheEffectiveAndTheRealOwner(t *testing.T) {
	for _, owner := range []string{"ada", "root"} {
		t.Run(owner, func(t *testing.T) {
			bed := newTestbed(t, nil)
			before, after := admin("ada"), person("ada", roleReader)
			before.Impersonator, after.Impersonator = person("root"), person("root")
			bed.identities.set(before)
			bed.world.put(gadget{ID: "a", Name: "Anchor", Secret: "s3cret"})
			socket := bed.dial("ada")
			subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets", nil, nil))
			require.Contains(t, string(socket.push().Payload), "s3cret")
			bed.identities.set(after)
			release := holdRevalidation(bed, func() { bed.engine.RevalidateOwner(livewire.OwnerKey(person(owner))) })
			defer release()
			bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
			bed.world.change("a", "")
			require.NotContains(t, string(socket.push().Payload), "s3cret")
		})
	}
}

// The loader may decide by more than the identity, a membership for instance: a read from
// before the call counts for nothing, also when the fresh lookup answers an equal identity.
func TestARerunUnderWayIsReadAgainUnderAnEqualIdentity(t *testing.T) {
	bed, socket := demotable(t)
	block := make(chan struct{})
	bed.world.block.Store(&block)
	loads := bed.world.loads.Load()
	bed.world.change("a", "")
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+1 }, frameWait, time.Millisecond)
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1)
	bed.world.block.Store(nil)
	close(block)
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+2 }, frameWait, time.Millisecond, "read again")
	socket.noPush(50 * time.Millisecond)
}

func TestALookupThatFailsWithAClientErrorIsTriedAgain(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.set(person("ada", roleReader))
	bed.identities.fail(auth.ErrConflict)
	bed.engine.RevalidateAll()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	socket.noPush(100 * time.Millisecond)
	bed.identities.fail(nil)
	next := socket.push()
	require.Equal(t, livewire.PushListChange, next.Kind)
	require.NotContains(t, string(next.Payload), "s3cret")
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
	release := holdRevalidation(bed, bed.engine.RevalidateAll) // the old session's answer: gone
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

// pausable is a testbed whose tenant resolver, which runs before a subscription is registered
// and before every read, waits once when armed; tenant is that of the identity.
func pausable(t *testing.T) (bed *testbed, arm func() (reached <-chan struct{}, release func())) {
	t.Helper()
	type pause struct{ reached, release chan struct{} }
	var armed atomic.Pointer[pause]
	bed = newTestbedWith(t, livewire.RegistryOptions{Tenant: func(ctx context.Context, _ any) (string, error) {
		if held := armed.Swap(nil); held != nil {
			close(held.reached)
			<-held.release
		}
		if tenant, moved := auth.IdentityFrom(ctx).Data["tenant"].(string); moved {
			return tenant, nil
		}
		return "home", nil
	}}, nil)
	return bed, func() (<-chan struct{}, func()) {
		held := &pause{reached: make(chan struct{}), release: make(chan struct{})}
		armed.Store(held)
		return held.reached, func() { close(held.release) }
	}
}

func (b *testbed) waitRevalidated(count int) {
	b.t.Helper()
	require.Eventually(b.t, func() bool { return len(b.outcomes.of(livewire.OutcomeRevalidate)) >= count }, frameWait, time.Millisecond)
}

func TestASubscribeUnderWayIsReadAgain(t *testing.T) {
	bed, arm := pausable(t)
	bed.identities.set(admin("ada"))
	bed.world.put(gadget{ID: "a", Name: "Anchor", Secret: "s3cret"})
	socket := bed.dial("ada")
	reached, release := arm()
	id := socket.send(livewire.OperationSubscribe, "gadgets", nil, nil)
	<-reached // identified as the admin, not registered yet
	bed.identities.set(person("ada", roleReader))
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1)
	release()
	subscribed(t, socket.response(id))
	socket.push() // the first read is the admin's
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

func TestARefusalFromBeforeTheDropCountsForNothing(t *testing.T) {
	bed, arm := pausable(t)
	socket := bed.dial("ada")
	subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets", nil, nil))
	socket.push()
	moved := person("ada", roleReader)
	moved.Data = map[string]any{"tenant": "elsewhere"}
	bed.identities.set(moved)
	reached, release := arm()
	bed.engine.RevalidateAll()
	<-reached // a re-run that ends in a refusal
	bed.identities.set(person("ada", roleReader))
	bed.engine.RevalidateAll()
	bed.waitRevalidated(2)
	release()
	bed.world.put(gadget{ID: "a", Name: "Anchor"})
	bed.world.change("a", "")
	require.Equal(t, livewire.PushListChange, socket.push().Kind)
}

func TestAReadUnderAReplacedIdentityCountsForNothing(t *testing.T) {
	bed, socket := demotable(t)
	block := make(chan struct{})
	bed.world.block.Store(&block)
	loads := bed.world.loads.Load()
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+1 }, frameWait, time.Millisecond)
	bed.identities.set(person("ada", roleReader))
	require.True(t, socket.do(livewire.OperationQuery, "gadgets.distinct", map[string]string{"field": "group"}, nil).OK, "a request adopts the reader")
	second := make(chan struct{})
	bed.world.block.Store(&second) // holds the next read, so the first one's result would go out alone
	close(block)
	socket.noPush(50 * time.Millisecond)
	bed.world.block.Store(nil)
	close(second)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

func TestAReadThatCountsForNothingLeavesWhatItOwed(t *testing.T) {
	bed := newTestbed(t, nil)
	bed.world.put(gadget{ID: "a", Name: "Anchor"})
	socket := bed.dial("ada")
	subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets.presence", map[string]string{"key": "a"}, nil))
	socket.push()
	block := make(chan struct{})
	bed.world.block.Store(&block)
	loads := bed.world.loads.Load()
	bed.world.change("a", "") // the presence subscription owes a record read
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+1 }, frameWait, time.Millisecond)
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1)
	bed.world.block.Store(nil)
	close(block)
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+2 }, frameWait, time.Millisecond, "the record is read again")
}

func TestASubscribeUnderWayIsReadAgainUnderAnEqualIdentity(t *testing.T) {
	bed, arm := pausable(t)
	socket := bed.dial("ada")
	loads := bed.world.loads.Load()
	reached, release := arm()
	id := socket.send(livewire.OperationSubscribe, "gadgets", nil, nil)
	<-reached
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1)
	release()
	subscribed(t, socket.response(id))
	socket.push()
	require.Eventually(t, func() bool { return bed.world.loads.Load() == loads+2 }, frameWait, time.Millisecond, "read again")
}

func TestARerunWhoseOwnLookupIsOvertakenCountsForNothing(t *testing.T) {
	bed, socket := demotable(t)
	bed.identities.fail(errors.New("down"))
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1) // dropped, and nothing fresh yet
	bed.identities.fail(nil)
	hold := make(chan struct{})
	bed.identities.hold.Store(&hold)
	bed.world.put(gadget{ID: "a", Name: "Anchor 2", Secret: "s3cret"})
	bed.world.change("a", "")
	<-bed.identities.held // the re-run's own lookup read the admin
	bed.identities.set(person("ada", roleReader))
	bed.identities.fail(errors.New("down"))
	bed.engine.RevalidateAll()
	close(hold)
	socket.noPush(100 * time.Millisecond)
	bed.identities.fail(nil)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

// The lookup of the subscribe itself is overtaken: it read the admin before the call, and the
// lookup the call asks for fails, so nobody else notices.
func TestASubscribeWhoseOwnLookupIsOvertakenIsReadAgain(t *testing.T) {
	bed := newTestbed(t, nil)
	bed.identities.set(admin("ada"))
	bed.world.put(gadget{ID: "a", Name: "Anchor", Secret: "s3cret"})
	socket := bed.dial("ada")
	hold := make(chan struct{})
	bed.identities.hold.Store(&hold)
	id := socket.send(livewire.OperationSubscribe, "gadgets", nil, nil)
	<-bed.identities.held // read the admin
	bed.identities.set(person("ada", roleReader))
	bed.identities.fail(errors.New("down"))
	bed.engine.RevalidateAll()
	bed.waitRevalidated(1)
	close(hold)
	subscribed(t, socket.response(id))
	socket.push() // the first read is the admin's
	bed.identities.fail(nil)
	require.NotContains(t, string(socket.push().Payload), "s3cret")
}

// callingError runs a function of the application when it is classified.
type callingError struct{ call func() }

func (e *callingError) Error() string { return "refused" }

func (e *callingError) Is(target error) bool {
	e.call()
	return target == auth.ErrForbidden
}

func TestAnErrorThatCallsTheEngineIsClassifiedOutsideTheLock(t *testing.T) {
	var refusing atomic.Bool
	var once sync.Once
	var bed *testbed
	refusal := &callingError{call: func() { once.Do(func() { bed.engine.RevalidateAll() }) }}
	bed = newTestbedWith(t, livewire.RegistryOptions{Tenant: func(context.Context, any) (string, error) {
		if refusing.Load() {
			return "", refusal
		}
		return "home", nil
	}}, nil)
	socket := bed.dial("ada")
	subscribed(t, socket.do(livewire.OperationSubscribe, "gadgets", nil, nil))
	socket.push()
	refusing.Store(true)
	bed.world.change("a", "")
	require.Equal(t, livewire.PushError, socket.push().Kind)
}
