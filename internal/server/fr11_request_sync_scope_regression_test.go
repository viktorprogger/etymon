package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFR11ScopedSyncDoesNotWaitUnrelatedQueueWork(t *testing.T) {
	fx := ws11StartDependencyFixture(t, ws11UseWithTargetContent)

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	fx.ts.reindexQueue.Submit("/unrelated/slow.php", func() {
		close(started)
		<-release
	})
	<-started

	done := make(chan struct{})
	go func() {
		fx.ts.syncPendingChanges(fx.defPath)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("syncPendingChanges waited for unrelated queued work")
	}
	require.True(t, fx.ts.reindexQueue.AnyInflight([]string{"/unrelated/slow.php"}))
}
