package daemon

import (
	"fmt"
	"testing"
)

func TestPruneEndedThumbnailsKeepsNewestEndedAndAllLive(t *testing.T) {
	s := &SessionManager{records: map[string]*sessionRecord{}, thumbnailCache: map[string]thumbnailCacheEntry{}}
	for i := 0; i < maxEndedThumbnails+5; i++ {
		id := fmt.Sprintf("ended-%02d", i)
		s.records[id] = &sessionRecord{state: sessionState{status: "stopped"}}
		s.thumbnailCache[id] = thumbnailCacheEntry{buffer: []byte{1}, capturedAtMs: int64(i)}
	}
	s.records["live"] = &sessionRecord{state: sessionState{status: "running"}}
	s.thumbnailCache["live"] = thumbnailCacheEntry{buffer: []byte{1}, capturedAtMs: -1}

	s.pruneEndedThumbnailsLocked("")

	if _, ok := s.thumbnailCache["live"]; !ok {
		t.Fatal("live session thumbnail was evicted")
	}
	if len(s.thumbnailCache) != maxEndedThumbnails+1 {
		t.Fatalf("cache size = %d, want %d", len(s.thumbnailCache), maxEndedThumbnails+1)
	}
	for i := 0; i < 5; i++ {
		if _, ok := s.thumbnailCache[fmt.Sprintf("ended-%02d", i)]; ok {
			t.Fatalf("oldest ended-%02d should be evicted", i)
		}
	}
}
