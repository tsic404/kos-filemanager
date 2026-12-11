#!/usr/bin/env bash
# Coverage collection and gating for kos-filemanager.
#
# Both languages use one collection entry and one counting formula so a before
# and an after measurement are comparable:
#   - Go: statement counts from the coverprofile (raw, not the rounded
#     `go tool cover -func` percentage), over this repository's own production
#     packages (pkg/... and cmd/...).
#   - Node: line counts from the lcov report. The report only lists modules the
#     suite loaded, so the script compares that file set with
#     `git ls-files -- ':(glob)pkg/product/assets/**/*.js'` and refuses a report
#     that missed, duplicated or added a source. A record with LF:0 counts as
#     unmeasured, not as zero hits: Node has no
#     `--test-coverage-include-all`, so an unloaded file must fail the gate
#     rather than leave the denominator.
#
# Only unit tests count: the integration suite under tests/integration boots a
# real API server and is deliberately outside both denominators.
#
# Usage: hack/coverage.sh go|node|node-check <lcov>
#   node-check checks and counts an existing lcov report, which is how the
#   exact-source guard and the threshold can be exercised in both directions.
# Env:
#   COVERAGE_DIR              report directory (default dist/coverage)
#   COVERAGE_MIN              minimum percentage (default 80)
#   GO_RUN                    -run pattern for the Go unit tests (default .)
#   NODE_TEST_FILES           explicit test files (default: git ls-files tests/unit/**)
#   NODE_NAME_PATTERN         --test-name-pattern for a selected subset
#   (no option counts an unloaded production source; the gate refuses it)
set -u

root=$(git rev-parse --show-toplevel) || exit 1
cd "$root" || exit 1
out=${COVERAGE_DIR:-dist/coverage}
mkdir -p "$out"
min=${COVERAGE_MIN:-80}
go=${GO:-go}
node=${JS:-node}

# check_node_lcov validates one lcov report against the production source set,
# then counts its raw LH/LF lines. Only a closed record counts: an SF: line
# without a following end_of_record, a new SF: before the previous record is
# closed, and an end_of_record with no SF: are all refused, so a truncated
# report cannot hide a production source behind a complete prefix. Every
# production source must contribute exactly one closed record with a measurable
# LF: a missing record would shrink the denominator, and an LF:0 record would
# look measured while counting nothing.
check_node_lcov() {
  report=$1
  expected=$(mktemp)
  actual=$(mktemp)
  missing=$(mktemp)
  unexpected=$(mktemp)
  records=$(mktemp)
  trap 'rm -f "$expected" "$actual" "$missing" "$unexpected" "$records"' EXIT
  git ls-files --cached --others --exclude-standard -- ':(glob)pkg/product/assets/**/*.js' | sort >"$expected"

  # Extract one `source hit lines` tuple per closed record, refusing anything
  # that is not a well-formed, complete record. A malformed report stops here,
  # before any counting, so no partial prefix can pass as a full report.
  awk -F: -v out="$records" -v root="$root" '
    function fail(message) {
      printf "node coverage: %s\n", message > "/dev/stderr"; bad = 1
    }
    /^SF:/ {
      if (open) {
        fail("a new SF: line starts before " file " is closed by end_of_record")
      }
      file = substr($0, 4)
      sub("^" root "/", "", file)
      open = 1; seenH = 0; seenT = 0; hit = ""; total = ""; unrepresentable = 0
      # A path carrying a tab (or a carriage return) cannot be written into one
      # tab-separated record without splitting it, so its fields could be read
      # back as another path or as counts. Refuse it instead of guessing.
      if (file ~ /[\t\r]/) {
        fail("an SF: path carries a tab or carriage return and cannot be represented unambiguously")
        unrepresentable = 1
      }
      next
    }
    /^LH:/ {
      if (!open) { fail("LH: outside an SF: record"); next }
      if ($0 !~ /^LH:[0-9]+$/) { fail(file " carries an LH line that is not one decimal value"); next }
      if (seenH) { fail(file " carries more than one LH line"); next }
      seenH = 1; hit = substr($0, 4); next
    }
    /^LF:/ {
      if (!open) { fail("LF: outside an SF: record"); next }
      if ($0 !~ /^LF:[0-9]+$/) { fail(file " carries an LF line that is not one decimal value"); next }
      if (seenT) { fail(file " carries more than one LF line"); next }
      seenT = 1; total = substr($0, 4); next
    }
    /^end_of_record/ {
      # Any other line that starts with the marker, such as end_of_record_extra
      # or one with a trailing space, is a pseudo marker: refuse the report even
      # when a legal end_of_record follows.
      if ($0 != "end_of_record") {
        fail("a line starting with end_of_record is not the exact marker")
        next
      }
      if (!open) {
        fail("end_of_record with no SF: line before it"); next
      }
      if (!seenH || !seenT) {
        fail(file " carries no LH/LF pair")
      } else if (total + 0 <= 0) {
        fail(file " reports LF:" total ", so its lines cannot be counted")
      } else if (hit + 0 > total + 0) {
        fail(file " reports more hits than lines")
      } else if (unrepresentable) {
        # The path was already refused above; never let its numbers be counted.
      } else {
        printf "%s\t%s\t%s\n", file, hit, total >> out
      }
      open = 0; next
    }
    END {
      if (open) {
        fail(file " has no exact end_of_record line, so its record is incomplete")
      }
      exit bad ? 1 : 0
    }' "$report" || exit 1

  # The source set is compared on the complete SF: path. Records are tab
  # separated, so a path that carries a space or a trailing space stays one
  # field and mismatches the production set instead of being truncated.
  cut -f1 "$records" | sort >"$actual"
  comm -23 "$expected" "$actual" >"$missing"
  comm -13 "$expected" "$actual" >"$unexpected"
  duplicates=$(uniq -d "$actual")

  if [ -n "$duplicates" ]; then
    echo "node coverage: the report counts these sources more than once:" >&2
    printf '%s\n' "$duplicates" | sed 's/^/  /' >&2
    exit 1
  fi

  if [ -s "$unexpected" ]; then
    echo "node coverage: the report carries sources outside the production set:" >&2
    sed 's/^/  /' "$unexpected" >&2
    exit 1
  fi

  if [ -s "$missing" ]; then
    echo "node coverage: the report has no closed record for these production sources:" >&2
    sed 's/^/  /' "$missing" >&2
    echo "node coverage: an unloaded or unclosed source has no measurable lines; refusing it instead of shrinking the denominator" >&2
    exit 1
  fi

  awk -F '\t' -v min="$min" '
    { lf += $3; lh += $2; printf "  %-40s %5d/%-5d\n", $1, $2, $3 }
    END {
      printf "node lines: %d/%d (%.2f%%), gate %d%%\n", lh, lf, (lf ? 100 * lh / lf : 0), min
      exit !(lf > 0 && lh * 100 >= min * lf)
    }' "$records"
}

case ${1:-} in
go)
  # Only the unit-test packages: `./tests/...` would also run the integration
  # suite and report it as unit coverage.
  "$go" test ./pkg/... ./cmd/... -count=1 -covermode=count -run "${GO_RUN:-.}" \
    -coverprofile="$out/go.out" || exit $?
  awk -v min="$min" 'NR > 1 {total += $2; if ($3 > 0) hit += $2}
    END {
      printf "go statements: %d/%d (%.2f%%), gate %d%%\n", hit, total, (total ? 100 * hit / total : 0), min
      exit !(total > 0 && hit * 100 >= min * total)
    }' "$out/go.out"
  ;;
node)
  if [ -n "${NODE_TEST_FILES:-}" ]; then
    # shellcheck disable=SC2206
    files=(${NODE_TEST_FILES})
  else
    mapfile -t files < <(git ls-files --cached --others --exclude-standard -- ':(glob)tests/unit/**/*.test.js')
  fi
  if [ ${#files[@]} -eq 0 ]; then
    echo "node coverage: no test files selected" >&2
    exit 1
  fi
  args=(--test --experimental-test-coverage --test-coverage-include='pkg/product/assets/**'
    --test-reporter=spec --test-reporter-destination=stdout
    --test-reporter=lcov --test-reporter-destination="$out/node.lcov")
  if [ -n "${NODE_NAME_PATTERN:-}" ]; then
    args+=("--test-name-pattern=$NODE_NAME_PATTERN")
  fi
  "$node" "${args[@]}" "${files[@]}" || exit $?
  check_node_lcov "$out/node.lcov"
  ;;
node-check)
  [ -n "${2:-}" ] || { echo "usage: hack/coverage.sh node-check <lcov>" >&2; exit 2; }
  check_node_lcov "$2"
  ;;
*)
  echo "usage: hack/coverage.sh go|node|node-check <lcov>" >&2
  exit 2
  ;;
esac
