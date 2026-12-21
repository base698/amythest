package area

import (
	"fmt"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
)

// Work that already happened can be submitted alongside its prerequisites.
// This is a display and submission exception only. Claims, launch and both
// paths to Done must still observe the original holds.
func (v View) reviewOnly(b *Bead, ready map[string]strand.Readiness) bool {
	if b.Level != "task" || (b.Status != "open" && b.Status != "in_progress" && b.Status != "review") {
		return false
	}
	var waiting, nativeHold, nativeDependency bool
	for _, h := range b.Holds {
		switch h.Kind {
		case strand.HoldPrerequisite:
			p := v.Find(h.Source)
			r, ok := ready[h.Source]
			if !ok || p == nil || p.Status != "review" || r.Blocked {
				return false
			}
			if q := p.LatestRequest(); q != nil && q.State == "pending" {
				return false
			}
			waiting = true
			if p.Area == b.Area && !slices.ContainsFunc(b.External, func(ref strand.BeadRef) bool {
				return v.Find(ref.Bead) == p
			}) {
				nativeDependency = true
			}
		case strand.HoldNative:
			// Only an unfinished native edge explains absence from bd
			// ready. A cross-area link cannot explain a local hold.
			nativeHold = true
		case strand.HoldStage:
			// Working and Review both carry their own stage hold.
			if h.Detail != b.Status || b.Status == "open" {
				return false
			}
		default:
			return false
		}
	}
	return waiting && (!nativeHold || nativeDependency)
}

func (b *Bead) hasBlockers() bool {
	return b.Column == "blocked" || b.ReviewOnly
}

func (v View) blockerReason(b *Bead) string {
	var pending []string
	for _, h := range b.Holds {
		if h.Kind != strand.HoldPrerequisite {
			continue
		}
		title := h.Source
		if p := v.Find(h.Source); p != nil {
			title = p.Title
		}
		pending = append(pending, fmt.Sprintf("“%s” (%s)", title, h.Detail))
	}
	if len(pending) > 0 {
		return "Waiting for prerequisites to close · " + strings.Join(pending, ", ")
	}
	return "Resolve the blocker or parent hold first."
}
