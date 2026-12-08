# evals

`eval` declarations and `mhl eval`: a workflow measured over a set of cases, with scores
from 0 to 1, thresholds and comparison against an earlier report, instead of pass/fail.

- [ticket_triage.mh](ticket_triage.mh) + [tickets.jsonl](tickets.jsonl) — `TriageQuality`
  runs the `Triage` workflow on four tickets, twice each, and scores every run with a lambda
  (`category`), a tool method (`Rubric.order`), an agent as judge (`judged`) and the run's
  time (`fast`). The agents are shell commands, so it runs without a model.

  ```sh
  mhl eval sample/features/evals -o report.json
  mhl eval sample/features/evals --baseline report.json --tolerance 0.05
  ```
