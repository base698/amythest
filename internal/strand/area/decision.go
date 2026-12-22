package area

import (
	"crypto/rand"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/base698/amythest/internal/strand"
)

func updateRequest(f *strand.AreaFields, b *Bead, actor string, in Change) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	valid := func(s string, n int) bool {
		return strings.TrimSpace(s) != "" && len(s) <= n && strings.IndexFunc(s, unicode.IsControl) < 0
	}
	f.Requests = slices.Clone(f.Requests)
	if in.Action == "ask" {
		if b.Level != "task" || !slices.Contains([]string{"open", "in_progress", "review"}, b.Status) {
			return invalid("choose a ready, working or review task")
		}
		if !valid(in.Session, 256) || (b.Session != "" && in.Session != b.Session) {
			return invalid("use the requesting session")
		}
		if !valid(in.Text, 1000) || len(in.Options) < 1 || len(in.Options) > 9 {
			return invalid("provide a question and one to nine choices")
		}
		opts := make([]string, 0, len(in.Options))
		for _, s := range in.Options {
			s = strings.TrimSpace(s)
			if !valid(s, 300) || slices.Contains(opts, s) {
				return invalid("options must be distinct and nonempty")
			}
			opts = append(opts, s)
		}
		if in.Report != "" && (len(in.Report) != 64 || strings.Trim(in.Report, "0123456789abcdef") != "") {
			return invalid("invalid report ID")
		}
		if len(f.Requests) >= 100 {
			return invalid("start a follow-up task for further requests")
		}
		f.Requests = append(f.Requests, strand.AreaRequest{ID: rand.Text(), State: "pending", Question: strings.TrimSpace(in.Text), Session: in.Session, Author: actor, AskedAt: now, Options: opts, Report: in.Report})
		return nil
	}
	i := slices.IndexFunc(f.Requests, func(q strand.AreaRequest) bool { return q.ID == in.Request })
	if i < 0 || in.Request == "" {
		return invalid("request not found on this bead")
	}
	q := &f.Requests[i]
	if in.Action == "receive" {
		if actor != q.Author || in.Session != q.Session || (q.State != "approved" && q.State != "changes") || q.ReceivedAt != "" {
			return invalid("no response awaiting this session")
		}
		if in.Receipt != "" && !valid(in.Receipt, 64) {
			return invalid("invalid delivery ID")
		}
		q.Receipt = in.Receipt
		q.ReceivedAt = now
		return nil
	}
	if q.State != "pending" {
		return invalid("request already resolved")
	}
	if (in.Action == "decide" || in.Action == "ack") && (strings.HasPrefix(actor, "agent:") || actor == "runner") {
		return invalid("this response requires the signed-in reviewer")
	}
	switch in.Action {
	case "ack":
		if q.SeenAt != "" {
			return invalid("request already acknowledged")
		}
		q.SeenBy, q.SeenAt = actor, now
		return nil
	case "withdraw":
		if actor != q.Author || in.Session != q.Session {
			return invalid("only the requesting session can withdraw")
		}
		q.State = "withdrawn"
	case "decide":
		switch in.Kind {
		case "approve":
			if in.Choice < 1 || in.Choice > len(q.Options) {
				return invalid("select a listed option")
			}
			q.Choice, q.State = in.Choice, "approved"
		case "changes":
			if in.Choice != 0 || strings.TrimSpace(in.Text) == "" {
				return invalid("describe the changes needed")
			}
			q.State = "changes"
		default:
			return invalid("choose approve or changes")
		}
	default:
		return invalid("unknown decision action")
	}
	if len(in.Text) > 2000 {
		return invalid("response too long")
	}
	q.By, q.At, q.Note = actor, now, strings.TrimSpace(in.Text)
	return nil
}
