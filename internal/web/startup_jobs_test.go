package web

import (
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

// The startup reconcile run of a sidecar job starts its listeners; if stop does not wait for it,
// a run still in flight brings them back after shutdown stopped them.
func TestStopWaitsForAStartupReconcileRunStillInFlight(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	s := NewServer(nil)
	entered, release := make(chan struct{}), make(chan struct{})
	finished := make(chan time.Time, 1)
	s.runAtStartup(cron.FuncJob(func() {
		close(entered)
		<-release
		finished <- time.Now()
	}))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the startup run never started")
	}

	stopped := make(chan time.Time, 1)
	go func() {
		_ = s.Stop()
		stopped <- time.Now()
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned while a startup reconcile run was still going")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case stoppedAt := <-stopped:
		if finishedAt := <-finished; stoppedAt.Before(finishedAt) {
			t.Fatal("Stop returned before the startup run finished")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return after the startup run finished")
	}
}

func TestStartupRunIsSkippedOnceTheServerIsStopping(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	s := NewServer(nil)
	s.cancel()
	ran := make(chan struct{}, 1)
	s.runAtStartup(cron.FuncJob(func() { ran <- struct{}{} }))
	s.startupJobs.Wait()
	select {
	case <-ran:
		t.Fatal("a startup run began after the server started stopping")
	default:
	}
}
