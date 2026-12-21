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
directory outside the repo. Fill in this brief for each seat.

- Correctness checks bugs, plan drift and tests that miss their claims.
- Safety checks secrets, private names, paths or IDs committed to public
  repos, leftover processes, servers or temp copies and changes outside
  the worktree.

> Review as <seat> in <worktree>. Check <angle>. Make no changes.
> Run only these three plain commands separately, without wrappers or pipes.
> `cat <plan>`, `git diff <base>..HEAD`, `cat <proof>`.
> Flag any cleanup you cannot verify from the evidence.
> In under 300 words give `Verdict: pass | fix` (fix for blockers), then
> at most five findings formatted `[blocker|should] what, evidence file:line`.

Read only the two answers, never the diff. Send only blockers to the worker
using the blocked report instructions. Wait for the next done (counts as
a round). Review again only if a fix went beyond its blocker, at most once.
Take decisions and remaining blockers to the user. Never send a second round.

After proof add `Review:` in at most five lines with both actual models,
verdicts, what the fix round changed and open shoulds. Flag missing answers.
If skipped, give the reason in one line.
