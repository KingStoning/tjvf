package source

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/KingStoning/tjvf/adapter/internal/zabbix"
)

type hangingAPI struct{ release chan struct{} }

func (h hangingAPI) Batch(ctx context.Context, _ string, _ ...zabbix.Call) error {
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return zabbix.ErrUnavailable
}

func TestCurrentServesOldSnapshotWhileUpstreamHangs(t *testing.T) {
	api := hangingAPI{make(chan struct{})}
	defer close(api.release)
	s := New(api, func() (string, error) { return "t", nil }, []string{"VPS"}, time.Second)
	old := time.Now().Add(-time.Minute)
	s.snap = &Snapshot{FetchedAt: old}
	started := time.Now()
	snap, status, err := s.Current(context.Background())
	if err != nil || !snap.FetchedAt.Equal(old) || !status.APIDown || !status.LastSuccessAt.Equal(old) {
		t.Fatalf("%v %+v %v", snap, status, err)
	}
	if took := time.Since(started); took > staleGrace+time.Second {
		t.Errorf("waited %s", took)
	}
}

func TestCurrentWithoutSnapshotWaitsForCaller(t *testing.T) {
	api := hangingAPI{make(chan struct{})}
	defer close(api.release)
	s := New(api, func() (string, error) { return "t", nil }, []string{"VPS"}, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := s.Current(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
