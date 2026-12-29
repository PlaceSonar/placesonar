package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// TestZeroTTLDisables: a TTL of 0 must neither store anything (Redis would keep
// it forever) nor serve what was stored before.
func TestZeroTTLDisables(t *testing.T) {
	r := miniredis.RunT(t)
	ctx := context.Background()
	on := New(r.Addr(), 0, time.Hour, time.Minute)
	on.Set(ctx, "old", []byte("v"))
	on.SetEmpty(ctx, "oldEmpty")

	noResults, noEmpty := New(r.Addr(), 0, 0, time.Minute), New(r.Addr(), 0, time.Hour, 0)
	noResults.Set(ctx, "new", []byte("v"))
	noEmpty.SetEmpty(ctx, "newEmpty")
	if r.Exists("new") || r.Exists("newEmpty") {
		t.Error("stored despite the TTL of 0")
	}
	if got := noResults.Get(ctx, "old"); got.Hit {
		t.Errorf("old result served: %+v", got)
	}
	if got := noEmpty.Get(ctx, "oldEmpty"); got.Hit || got.Empty {
		t.Errorf("old empty result served: %+v", got)
	}
	if !noResults.Get(ctx, "oldEmpty").Empty || !noEmpty.Get(ctx, "old").Hit {
		t.Error("the other kind of result must stay cached")
	}
}
