package inbox

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRestartRecoveryAndKeysetPaginationPreservesDuplicateMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "inbox.db")
	store, err := Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := store.Append(ctx, Message{Event: "SMS", CallerID: "+15550001", CallerDID: "+15559999", Text: "same body", ReceivedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Append(ctx, Message{Event: "SMS", CallerID: "+15550001", CallerDID: "+15559999", Text: "same body", ReceivedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("duplicate arrivals were deduplicated")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	page, err := store.List(ctx, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 || page.Messages[0].ID != first.ID || page.NextAfterID != first.ID {
		t.Fatalf("first page=%+v", page)
	}
	page, err = store.List(ctx, page.NextAfterID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 || page.Messages[0].ID != second.ID || page.NextAfterID != 0 {
		t.Fatalf("second page=%+v", page)
	}
	got, err := store.Show(ctx, second.ID)
	if err != nil || got.Text != "same body" {
		t.Fatalf("show=%+v err=%v", got, err)
	}
}

func TestConcurrentAppendAndPrivateFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "inbox.db")
	store, err := Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Append(context.Background(), Message{Event: "SMS", Text: "duplicate"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	page, err := store.List(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 32 {
		t.Fatalf("got %d arrivals", len(page.Messages))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("database mode=%o", info.Mode().Perm())
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm() != 0700 {
		t.Fatalf("parent mode=%o", dir.Mode().Perm())
	}
}

func TestRetentionPrunesOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "inbox.db")
	store, err := Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(context.Background(), Message{Event: "SMS", Text: "old", ReceivedAt: time.Now().Add(-48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	page, err := store.List(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 0 {
		t.Fatalf("retention kept expired message: %+v", page.Messages)
	}
}

func TestReadOnlyOpenDoesNotCreateOrChangeDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "read only inbox.db")
	store, err := Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(context.Background(), Message{Event: "SMS", Text: "read without writes"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	read, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	page, err := read.List(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 {
		t.Fatalf("messages=%d", len(page.Messages))
	}
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("read changed database metadata: before=%v after=%v", before, after)
	}
	if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("read created WAL sidecar: %v", err)
	}
}

func TestRejectsTraversalAndInsecureExistingDirectory(t *testing.T) {
	if err := ValidatePath("../inbox.db"); err == nil {
		t.Fatal("path traversal accepted")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "inbox.db"), 0); err == nil {
		t.Fatal("insecure parent permissions accepted")
	}
}
