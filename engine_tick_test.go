package livewire

// Tick is the periodic re-validation, for the tests that must not wait for RevalidateInterval.
func (e *Engine) Tick() { e.revalidateOnTick() }
