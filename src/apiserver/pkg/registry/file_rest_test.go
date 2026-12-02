package registry

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
)

func newLifecycleTestFileREST(t *testing.T) *fileREST {
	t.Helper()

	dirWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatalf("create fsnotify watcher: %v", err)
	}

	f := &fileREST{
		dirWatcher:   dirWatcher,
		fileWatchers: make(map[string]*fileWatch),
		shutdownCh:   make(chan struct{}),
	}
	t.Cleanup(f.Destroy)
	return f
}

func waitForSignal(t *testing.T, ch <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func TestFileRESTDestroyStopsTickerWorker(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	ticker := time.NewTicker(time.Millisecond)
	f.fileChangeProcessTicker = ticker

	var calls atomic.Int32
	firstTick := make(chan struct{})
	if !f.startTickerWorker(ticker, func() {
		if calls.Add(1) == 1 {
			close(firstTick)
		}
	}) {
		t.Fatal("startTickerWorker unexpectedly rejected the worker")
	}

	waitForSignal(t, firstTick, "first ticker callback")
	f.Destroy()

	callsAfterDestroy := calls.Load()
	time.Sleep(20 * time.Millisecond)
	if got := calls.Load(); got != callsAfterDestroy {
		t.Fatalf("ticker callback ran after Destroy returned: before=%d after=%d", callsAfterDestroy, got)
	}
}

func TestFileRESTDestroyWaitsForInFlightTickerCallback(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	ticker := time.NewTicker(time.Millisecond)
	f.fileChangeProcessTicker = ticker

	started := make(chan struct{})
	release := make(chan struct{})
	if !f.startTickerWorker(ticker, func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}) {
		t.Fatal("startTickerWorker unexpectedly rejected the worker")
	}
	waitForSignal(t, started, "ticker callback start")

	destroyDone := make(chan struct{})
	go func() {
		f.Destroy()
		close(destroyDone)
	}()

	select {
	case <-destroyDone:
		t.Fatal("Destroy returned before the in-flight ticker callback completed")
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	waitForSignal(t, destroyDone, "Destroy after ticker callback completion")
}

func TestFileRESTDestroyUnblocksFullWatcherSend(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	ev := watch.Event{
		Type:   watch.Added,
		Object: &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "blocked"}},
	}
	ch := make(chan watch.Event, 1)
	ch <- ev
	f.fileWatchers["blocked"] = &fileWatch{id: "blocked", f: f, ch: ch}

	started := make(chan struct{})
	workerDone := make(chan struct{})
	if !f.startBackgroundWorker(func() {
		close(started)
		f.notifyWatchers(ev)
		close(workerDone)
	}) {
		t.Fatal("startBackgroundWorker unexpectedly rejected the worker")
	}
	waitForSignal(t, started, "watcher notification worker start")

	select {
	case <-workerDone:
		t.Fatal("watcher notification did not block on the full channel")
	case <-time.After(20 * time.Millisecond):
	}

	destroyDone := make(chan struct{})
	go func() {
		f.Destroy()
		close(destroyDone)
	}()
	waitForSignal(t, destroyDone, "Destroy while watcher channel is full")
	waitForSignal(t, workerDone, "blocked watcher notification worker exit")
}

func TestFileRESTDestroyStopsDirWatcherWorker(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	if !f.startDirWatcherWorker() {
		t.Fatal("startDirWatcherWorker unexpectedly rejected the worker")
	}

	f.Destroy()

	if got := len(f.fileWatchers); got != 0 {
		t.Fatalf("unexpected watcher count after Destroy: %d", got)
	}
}

func TestFileRESTDestroyIsSafeForConcurrentAndRepeatedCalls(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	ticker := time.NewTicker(time.Hour)
	f.fileChangeProcessTicker = ticker
	if !f.startTickerWorker(ticker, func() {}) {
		t.Fatal("startTickerWorker unexpectedly rejected the worker")
	}

	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			f.Destroy()
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	waitForSignal(t, done, "concurrent Destroy calls")
	f.Destroy()
}

func TestFileRESTDoesNotStartWorkersAfterDestroy(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	f.Destroy()

	if f.startBackgroundWorker(func() {
		t.Error("worker ran after Destroy")
	}) {
		t.Fatal("startBackgroundWorker accepted a worker after Destroy")
	}
}

func TestFileRESTDestroySerializesWorkerRegistration(t *testing.T) {
	f := newLifecycleTestFileREST(t)

	const workers = 32
	start := make(chan struct{})
	var starters sync.WaitGroup
	starters.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer starters.Done()
			<-start
			f.startBackgroundWorker(func() {
				<-f.shutdownCh
			})
		}()
	}

	close(start)
	f.Destroy()

	done := make(chan struct{})
	go func() {
		starters.Wait()
		close(done)
	}()
	waitForSignal(t, done, "concurrent worker registration")
}

func TestFileRESTWatcherRegistrationDoesNotDeadlockDestroy(t *testing.T) {
	f := newLifecycleTestFileREST(t)
	ev := watch.Event{
		Type:   watch.Added,
		Object: &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "blocked"}},
	}
	fullChannel := make(chan watch.Event, 1)
	fullChannel <- ev
	f.fileWatchers["blocked"] = &fileWatch{id: "blocked", f: f, ch: fullChannel}

	notifyStarted := make(chan struct{})
	if !f.startBackgroundWorker(func() {
		close(notifyStarted)
		f.notifyWatchers(ev)
	}) {
		t.Fatal("startBackgroundWorker unexpectedly rejected the notifier")
	}
	waitForSignal(t, notifyStarted, "blocked notifier start")

	// Give notifyWatchers time to hold the read lock while blocked on the full
	// watcher channel. Registration must not hold workerMu while waiting for
	// fileWatchersMutex, or Destroy cannot close shutdownCh to release the send.
	time.Sleep(20 * time.Millisecond)

	registrationStarted := make(chan struct{})
	registrationDone := make(chan bool, 1)
	go func() {
		close(registrationStarted)
		registrationDone <- f.registerFileWatcher(&fileWatch{
			id: "new",
			f:  f,
			ch: make(chan watch.Event, 1),
		})
	}()
	waitForSignal(t, registrationStarted, "watcher registration start")

	select {
	case registered := <-registrationDone:
		t.Fatalf("watcher registration unexpectedly completed before shutdown: %v", registered)
	case <-time.After(20 * time.Millisecond):
	}

	destroyDone := make(chan struct{})
	go func() {
		f.Destroy()
		close(destroyDone)
	}()
	waitForSignal(t, destroyDone, "Destroy with blocked notification and pending registration")

	select {
	case registered := <-registrationDone:
		if registered {
			t.Fatal("watcher was registered after shutdown began")
		}
	case <-time.After(time.Second):
		t.Fatal("watcher registration did not reject after shutdown")
	}
}
