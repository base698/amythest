package area

// A column is a projection. Resolve a user's drop to a single ordinary
// workflow action, then apply its usual guards under the same revision.
func columnAction(b *Bead, actor, column string) (Change, error) {
	var change Change
	if !manualUser(actor) {
		return change, invalid("column moves require a signed-in user")
	}
	if b.Column == column {
		return change, invalid("already in that column")
	}
	if req := b.LatestRequest(); req != nil && req.State == "pending" {
		return change, invalid("resolve the pending decision first")
	}
	if b.Status == "discarded" || b.Status == "deferred" {
		return change, invalid("restore or resume this bead first")
	}
	if b.Column == "blocked" && b.Status != "blocked" && !(column == "review" && b.ReviewOnly) {
		return change, invalid("resolve the prerequisite or parent hold first")
	}
	if b.Column == "working" && b.Status != "in_progress" || b.Column == "done" && b.Status != "closed" {
		return change, invalid("this column reflects child work. Move the children first")
	}
	if (b.Status == "closed" || b.Status == "blocked") && column != "open" {
		return change, invalid("move this bead back to Open first")
	}
	change.Bead = b.ID
	switch column {
	case "open":
		switch b.Status {
		case "closed":
			change.Action = "reopen"
		case "in_progress":
			change.Action = "release"
		default:
			change.Action, change.Status = "status", "ready"
		}
	case "working":
		if !b.Claimable || b.Status != "open" {
			return Change{}, invalid("set the bead to Ready and resolve its holds before starting work")
		}
		if b.Assignee != "" && b.Assignee != actor {
			return Change{}, invalid("this bead is assigned to someone else")
		}
		change.Action, change.Session = "claim", actor
		if b.Waiting {
			change.Action = "restart"
		}
	case "blocked":
		change.Action, change.Status = "status", "blocked"
		if b.Status == "in_progress" {
			change.Action = "release"
		}
	case "review":
		if b.Status == "triage" || b.Status == "backlog" {
			return Change{}, invalid("set the bead to Ready before sending it to Review")
		}
		change.Action, change.Status = "status", "done"
	case "done":
		change.Action = "close"
	default:
		return Change{}, invalid("unknown board column")
	}
	return change, nil
}
