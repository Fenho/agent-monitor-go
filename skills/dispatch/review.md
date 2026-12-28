# Review on done

Choose a base isolating unmerged worker commits. If mixed with user or
merged commits, ask for an isolated range first. Run `agent-monitor usage`.
Order choices and fallbacks by room in both windows. Prefer mid-size models
(Sonnet, Neon, Astra medium). Use providers other than the worker's CLI
for both seats when any has room, otherwise for at least one. Vary models.

For cleanup risks, ask the worker to include targeted read-only checks
in the proof. Run two read-only seats concurrently from the worktree. Use
`skills/council/ask <comma-separated-choices> <brief-file> <report-file>`
from the skills checkout with separate absolute paths in a private temp
directory outside the repo. Fill in this brief for each seat, with PROGRESS.md as the
plan if there is none, and paste the full text of decisions.md under it.

- Correctness checks bugs, plan drift and tests that miss their claims. It
  checks each item under `## Decided without you` in the plan (or PROGRESS.md)
  against [decisions.md](decisions.md), and the diff for departures from the
  plan missing from that list. It also asks: "Does the change make one fact,
  rule or setting live in several places? Keep one definition, or have a test
  that fails when a copy is missed. Leave harmless repetition alone."
- Safety checks secrets, private names, paths or IDs committed to public
  repos, leftover processes, servers or temp copies and changes outside
  the worktree.

> Review as <seat> in <worktree>. Check <angle>. Make no changes.
> Run only these three plain commands separately, without wrappers or pipes.
> `cat <plan>`, `git diff <base>..HEAD`, `cat <proof>`.
> Flag any cleanup you cannot verify from the evidence.
> In under 300 words give `Verdict: pass | fix` (fix for blockers), then
> at most five findings formatted `[blocker|should] what, evidence file:line`.
> First, and outside that limit, list every choice in the diff or under
> `## Decided without you` that was the user's to make and that neither the
> approved plan nor a recorded answer from the user settles, as
> `[decision] what, evidence file:line`, never as a blocker. A technical
> departure missing from the list is a `[should]`, not a question.

Read only the two answers, never the diff. Check each `[decision]` against
decisions.md and take the user's to the user, one plain question each with
your recommendation, before any fix round. Drop any `[blocker]` that repeats
a `[decision]`: only what the user rejects becomes a blocker. Never ask them
about technical items. Send only blockers to the worker using the blocked
report instructions. Wait for the next done (counts as a round). Review
again only if a fix went beyond its blocker, at most once.
Report blockers still open after it to the user as they are, with your
recommendation. Never send a second round.

After proof add `Review:` in at most five lines with both actual models,
verdicts, what the fix round changed and open shoulds. Flag missing answers.
If skipped, give the reason in one line.
