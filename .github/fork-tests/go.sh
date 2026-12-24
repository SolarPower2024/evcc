#!/usr/bin/env bash
# The Go checks of "Fork tests" (fork-tests.yml), one step per call. The workflow
# and the local check before a push (ci-check.sh in the workspace) both call this
# script, so both run exactly the same checks.
# usage: go.sh build|format|tidy|vet|report|test|race|order
# SHUFFLE_RUNS=n: order runs n shuffled passes (default 1); the seeds are printed
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1

# error lines, shown as annotations on GitHub
err() { if [ -n "${GITHUB_ACTIONS:-}" ]; then sed "s/^/::error::/"; else cat; fi; }

# fork packages of the race and order steps
FORK_PKGS="./core/lm/... ./core/peak/ ./core/logfile/ ./server/ ./util/logstash/ ./core/metrics/ ./core/circuit/"

case "${1:-}" in
build)
  # main.go embeds the ui, an empty dist is enough for build and tests
  [ -d dist ] || { mkdir -p dist && touch dist/empty; }
  go build ./...
  ;;

format)
  # -z: git ls-files quotes names with umlauts (charger/weidmüller.go) otherwise;
  # the local check runs on an exported tree without git, there every file counts
  if git rev-parse --git-dir >/dev/null 2>&1; then
    unformatted=$(git ls-files -z '*.go' | xargs -0 gofmt -l)
  else
    unformatted=$(find . -name '*.go' -not -path './dist/*' -print0 | xargs -0 gofmt -l)
  fi
  if [ -n "$unformatted" ]; then
    echo "$unformatted" | sed "s/$/: not formatted (gofmt)/" | err
    exit 1
  fi
  ;;

tidy)
  go mod tidy -diff
  ;;

vet)
  go vet ./core/... ./charger/ ./server/ ./tariff/ ./util/logstash/ ./cmd/ ./api/globalconfig/
  ;;

report)
  bash .github/upstream-check/clean-report-test.sh
  ;;

test)
  log=$(mktemp)
  CGO_ENABLED=0 go test -tags=release ./... 2>&1 | tee "$log" || {
    grep -E "^(--- FAIL|FAIL|panic:)|_test.go:[0-9]+:" "$log" | head -30 | err
    exit 1
  }
  ;;

race)
  # charger: only the fork's tests, evcc's TestTemplates has an intermittent race of its own.
  # tariff: the same for evcc's tariff tests, only the fork's TestHAForecast*.
  # core: evcc's enableAutomatic (optimizer_automatic_test.go) writes sponsor.Subject while an
  # optimizer run started by an earlier evcc test still reads it; evcc runs no race detector.
  # The skip list is built from the sources (every test calling enableAutomatic, directly or
  # through a helper that calls it, e.g. the fork's gateScenario), so new tests of this kind
  # need no change here.
  # server: evcc's TestSessionHandlerFilter sets time.Local while a connection of evcc's ext proxy
  # test still reads it (intermittent since evcc 0.321).
  autos="enableAutomatic|$(awk '/^func /{n=$2; sub(/\(.*/,"",n)} /enableAutomatic\(t\)/{if(n!~/^Test/)print n}' core/*_test.go | sort -u | paste -sd'|')"
  evccRace="^($(awk -v re="($autos)[(]t[,)]" '/^func Test/{n=$2; sub(/\(.*/,"",n)} $0 ~ re {print n}' core/*_test.go | sort -u | paste -sd'|'))\$"
  echo "skipped for race (evcc enableAutomatic): $evccRace"
  log=$(mktemp)
  {
    # shellcheck disable=SC2086
    CGO_ENABLED=1 go test -race -count=1 -skip "^TestSessionHandlerFilter\$" $FORK_PKGS ./core/loadpoint/ &&
      CGO_ENABLED=1 go test -race -count=1 -skip "$evccRace" ./core/ &&
      CGO_ENABLED=1 go test -race -count=1 -run 'TestStagedHeater|TestSwitchSocketRatedPower' ./charger/ &&
      CGO_ENABLED=1 go test -race -count=1 -run 'TestHAForecast' ./tariff/
  } 2>&1 | tee "$log" || {
    grep -E "^(--- FAIL|FAIL|panic:)" "$log" | head -20 | err
    if [ -n "${GITHUB_ACTIONS:-}" ]; then
      # each race report as one annotation, newlines encoded
      awk '/^WARNING: DATA RACE/{r=""; on=1} on{r=r $0 "%0A"} /^={10,}/{if(on){print "::error title=Data race::" r; on=0}}' "$log" | head -5
    fi
    exit 1
  }
  ;;

order)
  # evcc's own newDeleteTestSite leaves its database open, which breaks evcc's
  # settings tests TestProfilePercentile and TestOptimizerRiskProfile in some orders
  rc=0
  for _ in $(seq 1 "${SHUFFLE_RUNS:-1}"); do
    log=$(mktemp)
    # shellcheck disable=SC2086
    CGO_ENABLED=0 go test -count=1 -shuffle=on -skip 'TestProfilePercentile|TestOptimizerRiskProfile' ./core/ $FORK_PKGS >"$log" 2>&1 || rc=1
    # the seed of each package and every failure, the full log only on GitHub
    if [ -n "${GITHUB_ACTIONS:-}" ]; then cat "$log"; else grep -E "^(-test.shuffle|--- FAIL|FAIL|ok|panic:)|_test.go:[0-9]+:" "$log"; fi
  done
  exit $rc
  ;;

*)
  echo "usage: $0 build|format|tidy|vet|report|test|race|order" >&2
  exit 2
  ;;
esac
