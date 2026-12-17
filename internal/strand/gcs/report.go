package gcs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
)

// Policy says how long unneeded data stays. Nothing here acts on it.
type Policy struct {
	// History is how long a superseded revision is retained. Zero is forever.
	History time.Duration `json:"history"`
	// Grace is the minimum age of any candidate. It covers uploads whose
	// revision isn't recorded yet, and must be at least a day.
	Grace time.Duration `json:"grace"`
}

func (p Policy) retains(r Revision, asOf time.Time) bool {
	return r.Superseded.IsZero() || p.History == 0 || asOf.Sub(r.Superseded) < p.History
}

// Class is the strongest claim on an object.
type Class string

const (
	Published  Class = "published"  // in a current revision
	Historical Class = "historical" // in a superseded revision that is retained
	Expired    Class = "expired"    // only in revisions past Policy.History
	Orphaned   Class = "orphaned"   // in no revision
)

var classes = []Class{Published, Historical, Expired, Orphaned}

// Object is one object as listed. A future collector must use both generations
// as preconditions, so that it can only delete what was reported.
type Object struct {
	OID            string    `json:"oid"`
	Size           int64     `json:"size"`
	Created        time.Time `json:"created"`
	Generation     int64     `json:"generation"`
	Metageneration int64     `json:"metageneration"`
	Class          Class     `json:"class"`
	// Candidate is always false in a report with losses.
	Candidate bool `json:"candidate"`
}

// Report is a dry run over one bucket prefix.
type Report struct {
	AsOf    time.Time `json:"as_of"`
	Policy  Policy    `json:"policy"`
	Objects []Object  `json:"objects"`
	// Lost lists what retained revisions need but the bucket doesn't hold at
	// the right size. Contents are not hashed. Resolve does that.
	Lost []artifact.Pointer `json:"lost"`
	// Unknown lists names under the prefix that this package didn't write.
	Unknown []string `json:"unknown"`
}

// Report compares the bucket with the complete list of revisions that the
// caller read at asOf. A revision left out makes its objects look orphaned.
func (s *Store) Report(ctx context.Context, revisions []Revision, policy Policy, asOf time.Time) (Report, error) {
	out := Report{AsOf: asOf, Policy: policy}
	switch {
	case len(revisions) == 0:
		return out, errors.New("no revisions given: every object would look orphaned")
	case policy.Grace < 24*time.Hour || policy.History < 0:
		return out, errors.New("grace must be at least a day and history can't be negative")
	case asOf.IsZero() || asOf.After(time.Now()):
		return out, errors.New("the revisions need a past read time")
	}

	claims := map[string]Class{}
	needed := map[string][]artifact.Pointer{}
	lost := map[string]artifact.Pointer{}
	for _, r := range revisions {
		class := Published
		if !policy.retains(r, asOf) {
			class = Expired
		} else if !r.Superseded.IsZero() {
			class = Historical
		}
		pins := []artifact.Pointer{r.Manifest}
		m, err := load(ctx, s, r.Manifest)
		switch {
		case err == nil:
			pins = append(pins, m.Artifacts...)
		case !gone(err):
			return out, err
		case class != Expired:
			// What it reached is unknown, so nothing can be called unneeded.
			lost[r.Manifest.OID] = r.Manifest
		}
		for _, p := range pins {
			if old, ok := claims[p.OID]; !ok || slices.Index(classes, class) < slices.Index(classes, old) {
				claims[p.OID] = class
			}
			if class != Expired {
				needed[p.OID] = append(needed[p.OID], p)
			}
		}
	}

	if err := s.list(ctx, &out); err != nil {
		return out, err
	}
	sizes := map[string]int64{}
	for _, o := range out.Objects {
		sizes[o.OID] = o.Size
	}
	for oid, pins := range needed {
		for _, p := range pins {
			if size, ok := sizes[oid]; !ok || size != p.Size {
				lost[oid] = p
			}
		}
	}
	out.Lost = slices.SortedFunc(maps.Values(lost), func(a, b artifact.Pointer) int { return cmp.Compare(a.OID, b.OID) })
	for i := range out.Objects {
		o := &out.Objects[i]
		o.Class = cmp.Or(claims[o.OID], Orphaned)
		o.Candidate = len(lost) == 0 && (o.Class == Expired || o.Class == Orphaned) && asOf.Sub(o.Created) >= policy.Grace
	}
	return out, nil
}

func (s *Store) list(ctx context.Context, out *Report) error {
	for token, seen := "", map[string]bool{}; ; {
		p, err := s.page(ctx, s.prefix, token)
		if err != nil {
			return err
		}
		for _, i := range p.Items {
			oid := "sha256:" + strings.TrimPrefix(i.Name, s.prefix)
			if (artifact.Pointer{Path: "object", OID: oid, Author: "gcs"}).Validate() != nil {
				out.Unknown = append(out.Unknown, i.Name)
				continue
			}
			// A missing creation time would read as ancient.
			if i.Created.IsZero() || i.Generation == 0 || i.Metageneration == 0 {
				return fmt.Errorf("incomplete listing for %s", oid)
			}
			out.Objects = append(out.Objects, Object{OID: oid, Size: i.Size, Created: i.Created,
				Generation: i.Generation, Metageneration: i.Metageneration})
		}
		if p.Next == "" {
			return nil
		}
		if seen[p.Next] {
			return errors.New("GCS list repeated a page")
		}
		token, seen[p.Next] = p.Next, true
	}
}

// String totals the report. It contains no names, so it is safe to log.
func (r Report) String() string {
	type total struct {
		objects, candidates int
		bytes, freed        int64
	}
	totals := map[Class]total{}
	for _, o := range r.Objects {
		t := totals[o.Class]
		t.objects++
		t.bytes += o.Size
		if o.Candidate {
			t.candidates++
			t.freed += o.Size
		}
		totals[o.Class] = t
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Dry run as of %s. Nothing was deleted.\n", r.AsOf.UTC().Format(time.RFC3339))
	for _, c := range classes {
		t := totals[c]
		fmt.Fprintf(&b, "%-10s  %d objects, %d bytes; candidates %d, %d bytes\n", c, t.objects, t.bytes, t.candidates, t.freed)
	}
	fmt.Fprintf(&b, "lost %d, unknown names %d\n", len(r.Lost), len(r.Unknown))
	if len(r.Lost) > 0 {
		b.WriteString("No candidates: a retained revision is incomplete.\n")
	}
	return b.String()
}
