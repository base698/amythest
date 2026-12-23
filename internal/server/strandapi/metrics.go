package strandapi

import (
	"fmt"
	"github.com/base698/amythest/internal/strand/store"
	"io"
	"sync/atomic"
	"time"
)

var projectionNanos, projectionCount atomic.Uint64
var reads = map[string]*atomic.Uint64{"library": {}, "board": {}, "snapshot": {}, "metadata": {}}

func observeProjection(start time.Time) {
	projectionNanos.Add(uint64(time.Since(start)))
	projectionCount.Add(1)
}
func WriteMetrics(w io.Writer) {
	store.WriteLibraryMetrics(w)
	fmt.Fprintf(w, "# TYPE amythest_strand_projection_seconds_sum counter\namythest_strand_projection_seconds_sum %.9f\n# TYPE amythest_strand_projection_seconds_count counter\namythest_strand_projection_seconds_count %d\n", float64(projectionNanos.Load())/1e9, projectionCount.Load())
	fmt.Fprintln(w, "# TYPE amythest_strand_requests_total counter")
	for _, op := range []string{"library", "board", "snapshot", "metadata"} {
		fmt.Fprintf(w, "amythest_strand_requests_total{operation=%q} %d\n", op, reads[op].Load())
	}
}
