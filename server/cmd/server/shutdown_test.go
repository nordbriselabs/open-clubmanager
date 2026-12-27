package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/handlers"
)

// A shutdown tells the background sync to end and waits for it. Until then the
// database stays open and the port taken, so the next start cannot touch files
// the sync still works on (#600).
func TestShutdownWaitsForTheBackgroundSync(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, filepath.Dir(dbPath), map[string]string{"club.db": databaseBytes(t)})
	port := freePort(t)
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	asked := make(chan struct{})
	release := make(chan struct{})
	database := make(chan error, 1)
	// Stands for a sync that is asked to end in the middle of its work.
	background := func(ctx context.Context, api *handlers.API) {
		<-ctx.Done()
		close(asked)
		<-release
		conn := api.Collab().DB()
		if conn == nil {
			database <- fmt.Errorf("no database is open")
			return
		}
		database <- conn.PingContext(context.Background())
	}

	stop := make(chan os.Signal, 1)
	result := make(chan error, 1)
	go func() { result <- serve(testConfig(t, port, dbPath), 0, stop, background) }()
	waitUntilTaken(t, port)

	stop <- syscall.SIGTERM
	select {
	case <-asked:
	case <-time.After(testTimeout):
		t.Fatal("the shutdown did not ask the background sync to end")
	}
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-result:
			t.Fatalf("the server ended while the background sync was still running (error: %v)", err)
		default:
		}
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			t.Fatal("the port was free while the background sync was still running")
		}
	}

	close(release)
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
	if err := <-database; err != nil {
		t.Errorf("the database was not usable until the background sync ended: %v", err)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port is not free after the shutdown: %v", err)
	}
	l.Close()
}

func TestWaitForBackground(t *testing.T) {
	t.Run("ended", func(t *testing.T) {
		done := make(chan struct{})
		close(done)
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := waitForBackground(ctx, done); err != nil {
			t.Errorf("error = %v, want none", err)
		}
	})

	t.Run("ends while waiting", func(t *testing.T) {
		done := make(chan struct{})
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		go func() {
			time.Sleep(50 * time.Millisecond)
			close(done)
		}()
		if err := waitForBackground(ctx, done); err != nil {
			t.Errorf("error = %v, want none", err)
		}
	})

	// A sync that does not end must not hold up the shutdown for ever.
	t.Run("time limit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		begin := time.Now()
		err := waitForBackground(ctx, make(chan struct{}))
		if err == nil || !strings.Contains(err.Error(), "background sync") {
			t.Errorf("error = %v, want one that names the background sync", err)
		}
		if took := time.Since(begin); took > testTimeout/2 {
			t.Errorf("waited %s, want about the time limit", took)
		}
	})

	// The time is already used up by slow requests, but the sync has ended.
	t.Run("ended at the time limit", func(t *testing.T) {
		done := make(chan struct{})
		close(done)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := waitForBackground(ctx, done); err != nil {
			t.Errorf("error = %v, want none", err)
		}
	})
}
