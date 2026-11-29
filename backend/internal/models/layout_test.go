package models

import (
	"testing"

	"github.com/google/uuid"
)

func TestDefaultElements(t *testing.T) {
	wid := uuid.New()
	els := DefaultElements(wid)
	if len(els) != 2 {
		t.Fatalf("want 2 default elements, got %d", len(els))
	}
	counts := map[string]int{}
	for _, e := range els {
		if e.WeddingID != wid {
			t.Errorf("wrong wedding id")
		}
		// The column default is gone, so the defaults must carry it or a fresh
		// hall renders invisible.
		if e.Opacity != 1 {
			t.Errorf("%s opacity = %v, want 1", e.Type, e.Opacity)
		}
		counts[e.Type]++
	}
	if counts["stage"] != 1 || counts["entrance"] != 1 {
		t.Errorf("bad defaults: %v", counts)
	}
}

func TestReconcileElements(t *testing.T) {
	wid := uuid.New()
	keep := HallElement{ID: uuid.New(), WeddingID: wid, Type: "stage"}
	drop := HallElement{ID: uuid.New(), WeddingID: wid, Type: "tv"}
	existing := []HallElement{keep, drop}

	updated := keep
	updated.X = 42
	fresh := HallElement{WeddingID: wid, Type: "box", X: 10, Y: 10, Width: 20, Height: 20}
	incoming := []HallElement{updated, fresh}

	toCreate, toUpdate, toDelete := ReconcileElements(existing, incoming, nil)
	if len(toCreate) != 1 || toCreate[0].Type != "box" {
		t.Errorf("create: %+v", toCreate)
	}
	if len(toUpdate) != 1 || toUpdate[0].ID != keep.ID || toUpdate[0].X != 42 {
		t.Errorf("update: %+v", toUpdate)
	}
	if len(toDelete) != 1 || toDelete[0] != drop.ID {
		t.Errorf("delete: %+v", toDelete)
	}
}

// With a baseline, a stored element the editor never had is another device's
// addition and must survive the full replace.
func TestReconcileElements_KeepsUnknownStoredElement(t *testing.T) {
	wid := uuid.New()
	keep := HallElement{ID: uuid.New(), WeddingID: wid, Type: "stage"}
	known := HallElement{ID: uuid.New(), WeddingID: wid, Type: "tv"}
	remote := HallElement{ID: uuid.New(), WeddingID: wid, Type: "box"}
	existing := []HallElement{keep, known, remote}
	incoming := []HallElement{keep}

	_, _, toDelete := ReconcileElements(existing, incoming, map[uuid.UUID]bool{keep.ID: true, known.ID: true})
	if len(toDelete) != 1 || toDelete[0] != known.ID {
		t.Errorf("delete: %+v, want only the known tv %s", toDelete, known.ID)
	}

	// An empty (non-nil) baseline deletes nothing.
	if _, _, none := ReconcileElements(existing, incoming, map[uuid.UUID]bool{}); len(none) != 0 {
		t.Errorf("delete: %+v, want nothing", none)
	}
}
