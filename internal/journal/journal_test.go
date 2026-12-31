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

func TestCreateRecordOverwritesPendingSendInPlaceAndCallerScopeIsolates(t *testing.T) {
	dir := t.TempDir()
	baseStore, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	const baseURL = "https://ap.example.internal"
	scopeA := CallerScopeFromToken("secret-token-alpha")
	scopeB := CallerScopeFromToken("secret-token-beta")
	if scopeA == "" || scopeB == "" || scopeA == scopeB {
		t.Fatalf("expected distinct non-empty scopes, got %q and %q", scopeA, scopeB)
	}
	if strings.Contains(scopeA, "alpha") || strings.Contains(scopeB, "beta") {
		t.Fatalf("caller scope must not contain token plaintext: %q / %q", scopeA, scopeB)
	}

	storeA := baseStore.WithCallerScope(scopeA)
	storeB := baseStore.WithCallerScope(scopeB)

	// 1. Create pending_send (empty sandboxId) then update with assigned sandboxId -> single record on disk.
	if err := storeA.Put(Record{
		BaseURL:    baseURL,
		OpType:     "create",
		Key:        "cr_single_01",
		Target:     "template=linux-dev network=none",
		LastStatus: "pending_send",
	}); err != nil {
		t.Fatalf("Put pending_send: %v", err)
	}
	if err := storeA.Put(Record{
		BaseURL:    baseURL,
		OpType:     "create",
		Key:        "cr_single_01",
		SandboxID:  "sbx-assigned-1",
		Target:     "template=linux-dev network=none",
		LastStatus: "ready",
	}); err != nil {
		t.Fatalf("Put ready: %v", err)
	}

	// 2. Caller B writes its own create record to the same baseURL.
	if err := storeB.Put(Record{
		BaseURL:    baseURL,
		OpType:     "create",
		Key:        "cr_beta_01",
		SandboxID:  "sbx-beta-1",
		Target:     "template=linux-dev network=none",
		LastStatus: "ready",
	}); err != nil {
		t.Fatalf("Put beta: %v", err)
	}

	recsA, err := baseStore.List(baseURL, scopeA)
	if err != nil {
		t.Fatalf("List scopeA: %v", err)
	}
	if len(recsA) != 1 || recsA[0].SandboxID != "sbx-assigned-1" || recsA[0].LastStatus != "ready" {
		t.Fatalf("expected 1 updated create record for scopeA, got %+v", recsA)
	}

	recsB, err := baseStore.List(baseURL, scopeB)
	if err != nil {
		t.Fatalf("List scopeB: %v", err)
	}
	if len(recsB) != 1 || recsB[0].SandboxID != "sbx-beta-1" {
		t.Fatalf("expected 1 record for scopeB, got %+v", recsB)
	}

	// Empty callerScope scans all local scopes for baseURL (offline inspection).
	allRecs, err := baseStore.List(baseURL, "")
	if err != nil {
		t.Fatalf("List all scopes: %v", err)
	}
	if len(allRecs) != 2 {
		t.Fatalf("expected 2 total records across both scopes, got %d (%+v)", len(allRecs), allRecs)
	}

	// Verify only 2 JSON files exist on disk (no leftover pending_send duplicate file).
	jsonCount := 0
	if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			jsonCount++
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if jsonCount != 2 {
		t.Fatalf("expected exactly 2 json files on disk, got %d", jsonCount)
	}
}
