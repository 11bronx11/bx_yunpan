package config

import (
	"testing"
	"time"
)

func TestAsyncRecoverySettings(t *testing.T) {
	t.Setenv("ASYNC_RECOVERY_INTERVAL", "250ms")
	t.Setenv("ASYNC_RECOVERY_BATCH", "25")
	a := loadAsync()
	if a.RecoveryInterval != 250*time.Millisecond || a.RecoveryBatch != 25 {
		t.Fatal("recovery settings were not loaded independently")
	}
	if err := a.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Async){
		func(a *Async) { a.RecoveryInterval = 0 },
		func(a *Async) { a.RecoveryInterval = -time.Second },
		func(a *Async) { a.RecoveryBatch = 0 },
		func(a *Async) { a.RecoveryBatch = 2001 },
	} {
		invalid := a
		change(&invalid)
		if err := invalid.validateRuntime(); err == nil {
			t.Fatal("invalid recovery settings accepted")
		}
	}
}
