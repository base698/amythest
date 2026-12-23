package work

import (
	"strings"
	"testing"
)

func TestSlotOverviewPlan(t *testing.T) {
	s := testStore(t)
	rows, err := s.readDB().Query("EXPLAIN QUERY PLAN "+slotOverviewSQL, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var a, b, c int
		var p string
		if err := rows.Scan(&a, &b, &c, &p); err != nil {
			t.Fatal(err)
		}
		plan += p + "\n"
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "SEARCH events USING INDEX idx_seen_session") {
		t.Fatal(plan)
	}
}
