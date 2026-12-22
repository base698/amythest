package apiclient

import (
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
)

func TestArchivedAreaHiddenInPickerButAccessibleByName(t *testing.T) {
	root := func(id, status string) *area.Bead {
		return &area.Bead{Node: strand.Node{ID: id, Title: id, Status: status},
			AreaFields: strand.AreaFields{Level: "area"}, Area: id}
	}
	catalog := area.View{Nodes: []*area.Bead{root("Proof", "deferred"), root("Active", "open")}}
	picker, err := projectAreas(StrandView{}, catalog, "", "")
	if err != nil || len(picker.Projects) != 1 || picker.Projects[0] != areaPrefix+"Active" ||
		len(picker.Areas) != 1 || picker.Areas[0].Name != "Active" {
		t.Fatalf("unexpected area picker: %v, %v", picker.Projects, err)
	}
	direct, err := projectAreas(StrandView{}, catalog, areaPrefix+"Proof", "")
	if err != nil || direct.AreaRoot != "Proof" || len(direct.Nodes) != 1 || direct.Nodes[0].Status != "deferred" {
		t.Fatalf("archived area inaccessible: %v, %v", direct.Nodes, err)
	}
}
