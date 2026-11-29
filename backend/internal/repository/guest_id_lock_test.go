package repository

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

// TestGuestIDLockBucketsFor pins the pure part of LockGuestIDs: the same id
// always maps to the same bucket, and the result is deduplicated and sorted, so
// two transactions locking the same ids cannot deadlock on lock order.
func TestGuestIDLockBucketsFor(t *testing.T) {
	id := uuid.New()
	one := guestIDLockBucketsFor([]uuid.UUID{id})
	if len(one) != 1 {
		t.Fatalf("buckets for one id = %v, want exactly one", one)
	}
	if !slices.Equal(one, guestIDLockBucketsFor([]uuid.UUID{id})) {
		t.Fatalf("the same id mapped to different buckets on two calls")
	}
	if repeated := guestIDLockBucketsFor([]uuid.UUID{id, id, id}); !slices.Equal(repeated, one) {
		t.Fatalf("buckets = %v, want the single deduplicated bucket %v", repeated, one)
	}

	// More ids than buckets, so a batch always shares buckets: never one lock
	// per id, never a duplicate lock, always in ascending order.
	ids := make([]uuid.UUID, guestIDLockBuckets+44)
	for i := range ids {
		ids[i] = uuid.New()
	}
	buckets := guestIDLockBucketsFor(ids)
	if len(buckets) > guestIDLockBuckets {
		t.Fatalf("buckets = %d, want at most %d", len(buckets), guestIDLockBuckets)
	}
	if len(buckets) >= len(ids) {
		t.Fatalf("buckets = %d for %d ids, want fewer: ids are not sharing buckets", len(buckets), len(ids))
	}
	if !slices.IsSorted(buckets) {
		t.Fatalf("buckets = %v, want ascending order", buckets)
	}
	for i := 1; i < len(buckets); i++ {
		if buckets[i] == buckets[i-1] {
			t.Fatalf("buckets = %v, want no duplicates", buckets)
		}
	}
	for _, b := range buckets {
		if b < 0 || b >= guestIDLockBuckets {
			t.Fatalf("bucket %d out of range [0,%d)", b, guestIDLockBuckets)
		}
	}
}
