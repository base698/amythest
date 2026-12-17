# Strand review policy

`internal/strand/review` models when an agent needs a human decision.
By default a known task can proceed autonomously. Each checkpoint is
independent. A review before starting work (`Start`) leaves spawning
(`Spawn`), handing off artifacts (`Handoff`) and completing the task
(`Complete`) unchanged.

This is an in-memory model. It does not enforce decisions at runtime,
persist approvals or change [Strand readiness](strand-readiness.md).

## How rules combine

Create one policy per project with `review.New(parents)`. Supply full bead
IDs mapped to their immediate parents, including roots mapped to `""`.
The policy copies this map. Only parent-child links carry inherited rules.

| Rule scope | Where review is required at the chosen checkpoint |
| --- | --- |
| `Bead` | On `Target` alone |
| `Subtree` | On `Target` and every descendant, through any number of levels |
| `Edge` | On the dependent `Target` for the prerequisite `From` |

`Check(task, at, approvals...)` collects **all** applicable rules. A closer
rule cannot cancel an ancestor's requirement. Each match creates a gate
identified by the task and the full rule. Two incoming edges create two
separate gates. The source's subtree rules stay on its own branch.
The caller supplies the actual prerequisite links and checks their completion
separately.

`Pending` lists unsatisfied gates in rule declaration order. `AgentAllowed`
is true only when the list is empty and no human has taken over the task.
Unknown checkpoints, unknown tasks, missing parents and containment cycles
on the task's path return an error with `AgentAllowed` false. A broken path
in another branch does not affect this check.

## Human decisions

The trusted caller supplies `Actor.ID` and `Actor.VerifiedHuman` after
verifying identity. Never take that flag from an agent's payload. The caller
also verifies that approvals cover the current project, task revision and
artifacts. The package cannot detect stale approvals on its own.

- **Requirements.** Anyone can add a requirement with `SetRule(by, rule, true)`.
  Only a verified human with a nonblank ID can remove one. Repeating an
  addition preserves any exceptions. Removal discards them.
- **Approval.** A human approval satisfies exactly one gate for the current
  call to `Check`. Agent approvals and mismatched gates have no effect.
- **Exception.** `SetException(human, gate, true)` waives that rule for one
  task until a human restores it with `false` or removes the rule. Siblings,
  descendants, other checkpoints and other rules keep their requirements.
- **Takeover.** `SetTakeover(human, task, true)` reserves that task for a
  human at every checkpoint, even with all approvals present. `TakenOverBy`
  identifies the human. A verified human can return control with `false`.
  Taking or returning control leaves every gate intact.

## Example

Suppose a release requires review before starting any task. Publishing
also needs a review of the incoming build. A human waives the release rule
for publishing alone.

| Check before start | Pending reviews |
| --- | --- |
| Publish | Build → publish |
| Publish with human approval for build → publish | None |
| Publish again without that approval | Build → publish |
| Test, a sibling of publish | Release subtree |

Run `go test ./internal/strand/review` to exercise the policy in isolation.
