package buffer

import "testing"

func TestSeqMap_RecordAndOriginalSeqNum(t *testing.T) {
	m := NewSeqMap(512)
	m.Record(1000, 42)

	orig, ok := m.OriginalSeqNum(42)
	if !ok {
		t.Fatal("expected entry to be found")
	}
	if orig != 1000 {
		t.Fatalf("expected original=1000, got %d", orig)
	}
}

func TestSeqMap_MissReturnsNotFound(t *testing.T) {
	m := NewSeqMap(512)
	_, ok := m.OriginalSeqNum(99)
	if ok {
		t.Fatal("expected not found for empty slot")
	}
}

func TestSeqMap_WrapAround(t *testing.T) {
	m := NewSeqMap(512)

	// Record at rewritten=65535.
	m.Record(5000, 65535)
	orig, ok := m.OriginalSeqNum(65535)
	if !ok {
		t.Fatal("expected entry for rewritten=65535")
	}
	if orig != 5000 {
		t.Fatalf("expected 5000, got %d", orig)
	}

	// Record at rewritten=0 (wrap).
	m.Record(5001, 0)
	orig, ok = m.OriginalSeqNum(0)
	if !ok {
		t.Fatal("expected entry for rewritten=0 after wrap")
	}
	if orig != 5001 {
		t.Fatalf("expected 5001, got %d", orig)
	}
}

func TestSeqMap_OverwrittenSlotReturnsFalse(t *testing.T) {
	// Use a small table so collision happens quickly.
	m := NewSeqMap(4)

	// rewritten=0 -> slot 0
	m.Record(100, 0)
	// rewritten=4 -> slot 0, overwrites previous entry
	m.Record(200, 4)

	_, ok := m.OriginalSeqNum(0)
	if ok {
		t.Fatal("expected rewritten=0 to be gone after overwrite by rewritten=4")
	}

	orig, ok := m.OriginalSeqNum(4)
	if !ok {
		t.Fatal("expected rewritten=4 to be found")
	}
	if orig != 200 {
		t.Fatalf("expected original=200, got %d", orig)
	}
}
