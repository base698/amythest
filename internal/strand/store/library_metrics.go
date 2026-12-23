package store

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// Process-local totals only. Neither project nor session IDs are labels.
type timing struct{ count, nanos atomic.Uint64 }

func (m *timing) observe(start time.Time) { m.nanos.Add(uint64(time.Since(start))); m.count.Add(1) }
func (m *timing) write(w io.Writer, phase string) {
	name := "amythest_strand_" + phase + "_seconds"
	fmt.Fprintf(w, "# TYPE %s_sum counter\n%s_sum %.9f\n# TYPE %s_count counter\n%s_count %d\n", name, name, float64(m.nanos.Load())/1e9, name, name, m.count.Load())
}

var lockWait, snapshotRead, readerWait timing
var cacheHits, cacheMisses atomic.Uint64

func WriteLibraryMetrics(w io.Writer) {
	lockWait.write(w, "lock_wait")
	snapshotRead.write(w, "snapshot_read")
	readerWait.write(w, "reader_wait")
	fmt.Fprintf(w, "# TYPE amythest_strand_cache_hits_total counter\namythest_strand_cache_hits_total %d\n# TYPE amythest_strand_cache_misses_total counter\namythest_strand_cache_misses_total %d\n", cacheHits.Load(), cacheMisses.Load())
}
