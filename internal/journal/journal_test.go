package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestJournalAtomicScopeIsolationAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key, err := GenerateKey("ex")
			if err != nil {
				t.Errorf("GenerateKey: %v", err)
				return
			}
			rec := Record{
				BaseURL:    "https://ap-a.example.internal/",
				CallerID:   "caller-1",
				OpType:     "exec",
				Key:        key,
				SandboxID:  fmt.Sprintf("sbx-%d", idx),
				Target:     "cwd=/work/workspace",
				LastStatus: "pending_send",
			}
			if err := store.Put(rec); err != nil {
				t.Errorf("Put %d: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	// Write one record in a different baseURL scope to confirm isolation.
	if err := store.Put(Record{
		BaseURL:    "https://ap-b.example.internal",
		CallerID:   "caller-1",
		OpType:     "create",
		Key:        "cr_other_01",
		Target:     "template=go-dev",
		LastStatus: "queued",
	}); err != nil {
		t.Fatalf("Put other scope: %v", err)
	}

	listA, err := store.List("https://ap-a.example.internal", "caller-1")
	if err != nil {
		t.Fatalf("List A: %v", err)
	}
	if len(listA) != 16 {
		t.Fatalf("expected 16 records in scope A, got %d", len(listA))
	}

	listB, err := store.List("https://ap-b.example.internal", "caller-1")
	if err != nil {
		t.Fatalf("List B: %v", err)
	}
	if len(listB) != 1 || listB[0].Key != "cr_other_01" {
		t.Fatalf("unexpected records in scope B: %+v", listB)
	}

	// Ensure no stray .tmp files were left behind.
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(d.Name(), ".tmp") {
			t.Errorf("stray temp file left in journal: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
}

func TestValidateKey(t *testing.T) {
	valid := []string{"cr_2026_abc", "run-01:case.a", "A"}
	for _, k := range valid {
		if err := ValidateKey(k); err != nil {
			t.Errorf("expected valid key %q, got %v", k, err)
		}
	}
	invalid := []string{"", ".", "..", "a/b", "a b", strings.Repeat("x", 129)}
	for _, k := range invalid {
		if err := ValidateKey(k); err == nil {
			t.Errorf("expected invalid key %q to fail", k)
		}
	}
}
