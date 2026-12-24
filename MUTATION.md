# Mutation testing

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`, section 4. Tool: gremlins v0.6.0, settings in
> `.gremlins.yaml` (workers 1, timeout coefficient 30, thresholds efficacy 90 and mutant coverage 65, plain numbers).
> Run: `make mutation` (every `internal/domain/*` package, one run each; the CI `mutation-fast` job on every PR runs
> the same loop) and `make mutation-full` (all of `internal/domain` at once; the weekly `mutation` job).

## On every PR

`mutation-fast` loops over every `internal/domain/*` package (the wildcard picks up a new package by itself), so all
six class-A aggregates of PBT.md "Model-based coverage" (inspection, trailer, yardcheck, yardmove, yardpolicy,
yardvisit) and the three class-B packages (shared, standards, yardplan) are mutated on every PR. A package below a
threshold fails the job (`|| exit 1`); the job timeout is 30 minutes.

Before this change the thresholds in `.gremlins.yaml` were quoted (`"90"`, `"65"`). gremlins v0.6.0 reads a quoted
threshold as 0, so the gate passed whatever the score. They are plain numbers now, with the same values; every package
below passes them.

## Per package, before and after the model-based tests

Measured with `go clean -testcache` first, a private `GOCACHE`, `gremlins unleash ./internal/domain/<pkg>` with this
repo's `.gremlins.yaml`, on 2026-12-19. Before = `origin/develop` at e7d60a4, after = this branch.

| Package | Before: killed / lived / not covered | Before: efficacy, mutator coverage | After: killed / lived / not covered | After: efficacy, mutator coverage |
|---|---|---|---|---|
| inspection | 60 / 0 / 18 | 100.00%, 76.92% | 60 / 0 / 18 | 100.00%, 76.92% |
| shared | 71 / 0 / 6 | 100.00%, 92.21% | 75 / 0 / 2 | 100.00%, 97.40% |
| standards | 5 / 0 / 0 | 100.00%, 100.00% | 5 / 0 / 0 | 100.00%, 100.00% |
| trailer | 159 / 0 / 1 | 100.00%, 99.38% | 159 / 0 / 1 | 100.00%, 99.38% |
| yardcheck | 18 / 1 / 8 | 94.74%, 70.37% | 18 / 1 / 8 | 94.74%, 70.37% |
| yardmove | 55 / 0 / 0 | 100.00%, 100.00% | 55 / 0 / 0 | 100.00%, 100.00% |
| yardplan | 72 / 0 / 0 | 100.00%, 100.00% | 72 / 0 / 0 | 100.00%, 100.00% |
| yardpolicy | 29 / 2 / 1 | 93.55%, 96.88% | 31 / 0 / 1 | 100.00%, 96.88% |
| yardvisit | 47 / 2 / 0 | 95.92%, 100.00% | 49 / 0 / 0 | 100.00%, 100.00% |

Killed by the new tests:

- yardpolicy `yardpolicy.go:39` (`CarrierAction.Valid`, both `==` negations): `TestPolicyModelProp` declares FLAG and
  REJECT and expects them kept, and refuses an unknown action.
- yardvisit `visit.go:72` (`CarrierFlag.Valid`): `TestVisitModelProp` checks in with the SUSPENDED flag.
- yardvisit `events.go:118` (a REJECTED visit with a carrier flag): `TestRestoreRefusesEveryBrokenRuleProp`.
- shared `gate.go:18,22` (`Gate.Valid`, `Gated`; NOT COVERED before, the package's own tests never called them):
  `TestGateClassesProp`.

## Survivors that remain, and why

| Package | Where | Mutator | Why it stays |
|---|---|---|---|
| yardcheck | `yardcheck.go:180:81` | CONDITIONALS_BOUNDARY (`<` -> `<=` in the MISSING sort) | Equivalent: the MISSING list holds at most one entry per location code (a location is observed once and the model places one trailer per location), so the comparator never sees two equal keys. |
| yardcheck | `yardcheck.go:263-269` (8 mutants) | NOT COVERED | `validateSnapshot` is a tagless `switch { case ...: }`; Go's cover tool does not instrument `case` expressions, so gremlins sees them as uncovered although `go test -cover` covers every line (HARNESS.md, mutation section). |
| inspection | `snapshot.go:84-94` (13), `gate.go:33,35` (2) | NOT COVERED | The same tagless-switch artefact in `validateShape` and `Judge`. |
| inspection | `builtin.go:92` (3) | NOT COVERED (ARITHMETIC_BASE) | String concatenation in the panic message of an invalid built-in template: unreachable by construction (the built-ins are valid; a test enforces it). |
| shared | `shared.go:35:80` (2) | NOT COVERED | The `< 0` after the closure on the one line of `IsBlank`: the cover profile attributes the line to the closure's statement. `TestIsBlankProp` pins the behaviour against a `strings.TrimFunc` oracle. |
| trailer | `classification.go:127` | NOT COVERED | The `case` of a tagless switch in `SpotRule`. |
| yardpolicy | `yardpolicy.go:270` | NOT COVERED | The `func(string) bool { return true }` literal passed by `Restore`; the cover profile does not attribute it. |

Every package passes both thresholds, so none is left out of the PR loop.
