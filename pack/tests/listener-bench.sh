#!/bin/sh
# listener-bench: measure the per-city listener at production scale (ADR-0043,
# issue #360).
#
# This is a MEASUREMENT driver, not a test. It never runs in CI: every mode but
# `--summary` and `--print-condition` needs a live Rex server and a populated
# city. `pack/tests/check-listener-bench.sh` proves the deterministic half of
# this file; this file produces the numbers.
#
# Opt in with GC_REX_LISTENER_BENCH=1. Modes:
#
#   --latency         the `gc session list` distribution with the listener
#                     disabled then enabled, interleaved A/B/A/B. Writes one
#                     `condition<TAB>ms` row per run and prints the JSON summary.
#   --event-latency   event-to-file wall latency for a view change and a process
#                     change, sampled from a stamped `rex events --all --json`
#                     stream plus a ~15 ms poll of D/listener/state.json.
#   --rate            a >=600 s capture of `rex events --all --json` with
#                     per-minute counts for the four listener event kinds. Falls
#                     back to a scripted workload in a scratch session when the
#                     city is idle.
#   --populate        report the actual session/window/block population, and add
#                     scratch population only when it is below four sessions.
#   --summary         read a `condition<TAB>ms` TSV on stdin and print the JSON
#                     summary (offline; used by the check).
#   --summary-ns      like --summary but reads a `condition<TAB>ns` TSV, the
#                     `--event-latency` row shape (offline; used by the check).
#   --print-condition disabled|enabled
#                     print the environment a condition sets, for the runbook.
#   --check-document [state.json]
#                     assert the enabled precondition: a measurement session, a
#                     positive freshness bound, and a fresh document whose build
#                     id matches GC_REX_LISTENER_BUILD_ID.
#
# Environment:
#   GC_REX_LISTENER_BENCH=1            required opt-in
#   REX_SESSION                        the measurement session (enabled run,
#                                      event-latency, rate)
#   GC_REX_LISTENER_BENCH_DOC          the listener document; falls back to
#                                      GC_REX_LISTENER_STATE_DIR/listener/state.json
#   GC_REX_LISTENER_BUILD_ID           the identity the document must carry
#   GC_REX_LISTENER_MAX_AGE            freshness bound; default 3s, 0 disables
#   GC_REX_LISTENER_BENCH_RUNS         runs per condition per block; default 30
#   GC_REX_LISTENER_BENCH_RATE_SECONDS capture length; default 600
#   GC_REX_LISTENER_BENCH_MIN_SAMPLES  event-latency samples per kind; default 20
#   GC_REX_LISTENER_BENCH_OUT          output dir; default a fresh temp dir
#   GC_REX_LISTENER_BENCH_ALLOW_MUTATION=1
#                                      required for --event-latency/--populate
#   GC_REX_LISTENER_BENCH_POPULATION   population JSON for --summary
#
# POSIX sh. `date +%s%N` and fractional `sleep` are required for
# `--event-latency` (GNU coreutils).
set -eu

# --- opt-in gate: the first thing that runs --------------------------------

if [ "${GC_REX_LISTENER_BENCH:-0}" != "1" ]; then
	echo "listener-bench: refusing to run; set GC_REX_LISTENER_BENCH=1 to run the measurement" >&2
	exit 2
fi

usage() {
	cat <<'EOF'
listener-bench: measure gc session list latency with the per-city listener
disabled and enabled, and the listener's event latency and event rate.

  GC_REX_LISTENER_BENCH=1 sh pack/tests/listener-bench.sh --latency
  GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> sh pack/tests/listener-bench.sh --event-latency
  GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> sh pack/tests/listener-bench.sh --rate
  GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> sh pack/tests/listener-bench.sh --populate
  sh pack/tests/listener-bench.sh --summary < latency.tsv
  sh pack/tests/listener-bench.sh --summary-ns < event-latency.tsv
  sh pack/tests/listener-bench.sh --print-condition disabled|enabled
  sh pack/tests/listener-bench.sh --check-document [state.json]

See the header of this file for the environment and the method.
Requires GC_REX_LISTENER_BENCH=1 for every mode but --summary/--help.
EOF
}

fail() {
	echo "listener-bench: $1" >&2
	exit 1
}

# --- argument parsing ------------------------------------------------------

mode=
arg=
while [ $# -gt 0 ]; do
	case $1 in
	--latency | --event-latency | --rate | --populate | --summary | --summary-ns)
		mode=$1
		;;
	--print-condition | --check-document)
		mode=$1
		if [ $# -ge 2 ]; then
			shift
			arg=$1
		fi
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "listener-bench: unknown argument '$1'" >&2
		usage >&2
		exit 2
		;;
	esac
	shift
done
[ -n "$mode" ] || {
	usage >&2
	exit 2
}

# --- one temp dir, one trap ------------------------------------------------

work=$(mktemp -d "${TMPDIR:-/tmp}/listener-bench.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

# --- configuration ---------------------------------------------------------

doc=${GC_REX_LISTENER_BENCH_DOC:-}
if [ -z "$doc" ] && [ -n "${GC_REX_LISTENER_STATE_DIR:-}" ]; then
	doc=$GC_REX_LISTENER_STATE_DIR/listener/state.json
fi
session=${REX_SESSION:-}
build_id=${GC_REX_LISTENER_BUILD_ID:-}
runs=${GC_REX_LISTENER_BENCH_RUNS:-30}
rate_seconds=${GC_REX_LISTENER_BENCH_RATE_SECONDS:-600}
min_samples=${GC_REX_LISTENER_BENCH_MIN_SAMPLES:-20}
outdir=${GC_REX_LISTENER_BENCH_OUT:-$work}
mkdir -p "$outdir"

max_age_raw=${GC_REX_LISTENER_MAX_AGE:-3}
max_age=${max_age_raw%s}

# --- small helpers ---------------------------------------------------------

need() { # tool...
	for t in "$@"; do
		command -v "$t" >/dev/null 2>&1 || fail "$t is not on PATH"
	done
}

now_ns() { date +%s%N; }

to_epoch() { # iso -> unix seconds; tries GNU then BSD date
	date -u -d "$1" +%s 2>/dev/null && return 0
	# BSD date: the literal format needs the timezone suffix, so drop only the
	# fractional seconds and keep the rest (e.g. the trailing Z). A timestamp
	# without fractional digits is passed through unchanged.
	iso=$1
	case $1 in
	*.*)
		frac=${1#*.}
		digits=${frac%%[!0-9]*}
		iso=${1%%.*}${frac#"$digits"}
		;;
	esac
	date -u -j -f '%Y-%m-%dT%H:%M:%SZ' "$iso" +%s 2>/dev/null && return 0
	return 1
}

json_string_field() { # file key -> first string value on its own line
	sed -n "s/.*\"$2\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$1" | head -1
}

# --- the enabled precondition ----------------------------------------------

check_document_build() {
	got=$(json_string_field "$1" build_id)
	[ -n "$build_id" ] || fail "GC_REX_LISTENER_BUILD_ID is required to accept a document"
	[ "$got" = "$build_id" ] ||
		fail "the document build id is '$got', want '$build_id' ($1)"
}

check_document_fresh() {
	path=$1
	bound=$2
	published=$(json_string_field "$path" published_at)
	[ -n "$published" ] || fail "the document has no published_at ($path)"
	pub=$(to_epoch "$published") || fail "cannot parse published_at '$published' ($path)"
	now=$(date +%s)
	age=$((now - pub))
	# A document stamped beyond the bound in the future is not fresh either:
	# a future stamp would otherwise never expire.
	[ "$age" -ge "-$bound" ] ||
		fail "the document published_at is $((-age))s in the future, beyond the ${bound}s bound ($path)"
	[ "$age" -le "$bound" ] ||
		fail "the document is ${age}s old, beyond the ${bound}s freshness bound ($path)"
}

require_enabled() {
	[ -n "$session" ] || fail "REX_SESSION is required for the enabled condition"
	case $max_age in
	'' | *[!0-9]*) fail "GC_REX_LISTENER_MAX_AGE must be a bare second count, got '$max_age_raw'" ;;
	esac
	[ "$max_age" -gt 0 ] ||
		fail "GC_REX_LISTENER_MAX_AGE=0 disables the cache, so the enabled condition is impossible; set a positive bound, or measure only --print-condition disabled"
	[ -n "$doc" ] ||
		fail "GC_REX_LISTENER_BENCH_DOC (or GC_REX_LISTENER_STATE_DIR) is required: the enabled run must read the published document"
	[ -f "$doc" ] ||
		fail "no document at $doc; the listener has not published, so the enabled condition would measure the live path"
	check_document_build "$doc"
	check_document_fresh "$doc" "$max_age"
}

# --- population ------------------------------------------------------------

# document_fresh <path>: true when the document parses and its published_at is
# within an enabled freshness bound. A stale document is not the population the
# provider would serve: a stopped listener leaves an old count behind, so
# population_json falls back to the live population instead.
document_fresh() {
	case $max_age in
	'' | *[!0-9]* | 0) return 1 ;;
	esac
	published=$(json_string_field "$1" published_at)
	[ -n "$published" ] || return 1
	pub=$(to_epoch "$published") || return 1
	now=$(date +%s)
	age=$((now - pub))
	[ "$age" -ge "-$max_age" ] && [ "$age" -le "$max_age" ]
}

population_json() {
	# Prefer the listener document when it is fresh: it is the population the
	# provider served. A stale document would misreport the population the run
	# actually saw, so fall through to the live count instead.
	if [ -n "$doc" ] && [ -f "$doc" ] && command -v jq >/dev/null 2>&1 && document_fresh "$doc"; then
		if p=$(jq -c '{sessions:(.sessions|keys|length),windows:([.sessions[]?.windows[]?]|length),blocks:((.blocks // {})|keys|length)}' "$doc" 2>/dev/null) &&
			[ -n "$p" ]; then
			printf '%s' "$p"
			return 0
		fi
	fi
	# No document (the disabled condition, or --populate): count live, so a run
	# still records what it measured. One `rex session inspect` per session;
	# nothing is mutated and no city state is read.
	if command -v rex >/dev/null 2>&1 && command -v jq >/dev/null 2>&1; then
		ids=$(rex ls -q 2>/dev/null) || ids=
		if [ -n "$ids" ]; then
			p=$(
				printf '%s\n' "$ids" |
					while IFS= read -r sid; do
						[ -n "$sid" ] || continue
						rex session inspect --json "$sid" 2>/dev/null
					done |
					jq -s -c '{sessions:length,windows:([.[].windows[]?]|length),blocks:([.[].windows[]?.layers[]?.blocks[]?]|length)}' 2>/dev/null
			)
			case $p in
			'{"sessions":'*) printf '%s' "$p"; return 0 ;;
			esac
		fi
	fi
	printf 'null'
}

# --- the latency distribution ----------------------------------------------

# measure <disabled|enabled>: run `gc session list` once and print ms.
#
# GC_NO_API=1 makes gc answer locally, so the provider it spawns inherits this
# process's environment. Without it a long-lived `gc supervisor` answers the
# read and the two GC_REX_LISTENER_* switches never reach the provider, which
# would measure the supervisor's provider in both conditions.
measure() {
	start=$(now_ns)
	case $1 in
	disabled)
		GC_NO_API=1 GC_REX_LISTENER_SPAWN=0 GC_REX_LISTENER_MAX_AGE=0 gc session list >/dev/null 2>&1 || return 1
		;;
	enabled)
		GC_NO_API=1 GC_REX_LISTENER_SPAWN=1 GC_REX_LISTENER_MAX_AGE="${max_age}s" gc session list >/dev/null 2>&1 || return 1
		;;
	*) return 1 ;;
	esac
	end=$(now_ns)
	awk -v a="$start" -v b="$end" 'BEGIN { printf "%.3f", (b-a)/1000000 }'
}

# --- summary arithmetic ----------------------------------------------------

summary_from_tsv() {
	need awk sort
	index=$work/summary
	rm -rf "$index"
	mkdir -p "$index"
	while IFS= read -r line; do
		case $line in
		*"	"*) ;;
		*) continue ;;
		esac
		cond=${line%%	*}
		ms=${line#*	}
		case $cond in
		'' | *[!A-Za-z0-9_.-]*) fail "invalid condition name '$cond' in the latency TSV" ;;
		esac
		case $ms in
		'' | *[!0-9.]*) fail "invalid latency '$ms' for condition '$cond'" ;;
		esac
		printf '%s\n' "$cond" >>"$index/conditions"
		printf '%s\n' "$ms" >>"$index/vals.$cond"
	done
	[ -s "$index/conditions" ] || fail "the latency TSV is empty"
	pop=${GC_REX_LISTENER_BENCH_POPULATION:-null}
	for cond in $(sort -u "$index/conditions"); do
		stats=$(
			sort -n "$index/vals.$cond" | awk '
				{ a[NR] = $1 }
				END {
					n = NR
					if (n == 0) { print "0\t0\t0\t0"; exit }
					if (n % 2) { med = a[(n+1)/2] } else { med = (a[n/2] + a[n/2+1]) / 2 }
					idx = int((95*n + 99) / 100)
					if (idx < 1) idx = 1
					if (idx > n) idx = n
					printf "%d\t%s\t%s\t%s\n", n, fmt(med), fmt(a[idx]), fmt(a[n])
				}
				function fmt(x) {
					s = sprintf("%.3f", x)
					sub(/0+$/, "", s); sub(/\.$/, "", s)
					return s
				}
			'
		)
		printf '{"schema":"rex.listener.bench.v1","condition":"%s","n":%s,"median_ms":%s,"p95_ms":%s,"max_ms":%s,"population":%s}\n' \
			"$cond" "$(printf '%s' "$stats" | cut -f1)" "$(printf '%s' "$stats" | cut -f2)" \
			"$(printf '%s' "$stats" | cut -f3)" "$(printf '%s' "$stats" | cut -f4)" "$pop"
	done
}

# ns_tsv_to_ms: read `name<TAB>nanoseconds` rows, print `name<TAB>ms`. The raw
# event-latency record stays in nanoseconds; only the summary input is
# converted, so median_ms/p95_ms/max_ms carry milliseconds.
ns_tsv_to_ms() {
	awk -F'\t' 'NF >= 2 && $2 != "" { printf "%s\t%.6f\n", $1, $2 / 1000000 }'
}

# --- event-kind classification ---------------------------------------------
#
# `rex events --all --json` is line-delimited. A session view change is a
# session_event whose event.type is session_view_changed; the three terminal
# kinds are block_event lines carrying event.payload.name.

event_kind() { # line
	line=$1
	case $line in
	*'"name":"process_changed"'*) printf 'terminal.process_changed' ;;
	*'"name":"child_exited"'*) printf 'terminal.child_exited' ;;
	*'"name":"progress_report"'*) printf 'progress_report' ;;
	*'"type":"session_view_changed"'*) printf 'session_view_changed' ;;
	*) printf '' ;;
	esac
}

# --- mode: --print-condition -----------------------------------------------

mode_print_condition() {
	case $arg in
	disabled) printf 'GC_REX_LISTENER_SPAWN=0\nGC_REX_LISTENER_MAX_AGE=0\n' ;;
	enabled) printf 'GC_REX_LISTENER_SPAWN=1\nGC_REX_LISTENER_MAX_AGE=%ss\n' "$max_age" ;;
	*) fail "--print-condition wants 'disabled' or 'enabled', got '$arg'" ;;
	esac
}

# --- mode: --check-document ------------------------------------------------

mode_check_document() {
	if [ -n "$arg" ]; then
		doc=$arg
	fi
	require_enabled
	echo "listener-bench: enabled precondition ok; document $doc (build $build_id, bound ${max_age}s)"
}

# --- mode: --summary -------------------------------------------------------

mode_summary() {
	summary_from_tsv
}

# --- mode: --summary-ns ----------------------------------------------------

mode_summary_ns() {
	ns_tsv_to_ms >"$work/summary-ns.tsv"
	summary_from_tsv <"$work/summary-ns.tsv"
}

# --- mode: --latency -------------------------------------------------------

mode_latency() {
	need gc awk sort date
	tsv=$outdir/latency.tsv
	: >"$tsv"
	pop=$(population_json)
	export GC_REX_LISTENER_BENCH_POPULATION=$pop
	echo "listener-bench: latency runs=$runs per condition per block, two interleaved blocks, one discarded warm-up run per block" >&2
	block=1
	while [ "$block" -le 2 ]; do
		measure disabled >/dev/null 2>&1 ||
			fail "the disabled measurement failed (is gc on PATH and a server reachable?)"
		i=0
		while [ "$i" -lt "$runs" ]; do
			ms=$(measure disabled) || fail "the disabled measurement failed at block $block run $((i + 1))"
			printf 'disabled\t%s\n' "$ms" >>"$tsv"
			i=$((i + 1))
		done
		require_enabled
		measure enabled >/dev/null 2>&1 ||
			fail "the enabled measurement failed (is the document fresh and build-matching?)"
		i=0
		while [ "$i" -lt "$runs" ]; do
			# The document can stop being refreshed mid-block (a persistent
			# write failure, or a stalled provider heartbeat). Re-check before
			# every sample so an enabled run is never the live path mislabeled
			# as enabled.
			check_document_fresh "$doc" "$max_age"
			ms=$(measure enabled) || fail "the enabled measurement failed at block $block run $((i + 1))"
			printf 'enabled\t%s\n' "$ms" >>"$tsv"
			i=$((i + 1))
		done
		block=$((block + 1))
	done
	cat "$tsv"
	echo "listener-bench: wrote raw latency rows to $tsv" >&2
}

# --- mode: --populate ------------------------------------------------------

mode_populate() {
	need rex jq
	[ -n "$session" ] || fail "REX_SESSION is required for --populate"
	population=$(population_json)
	echo "listener-bench: population $population" >&2
	count=$(printf '%s' "$population" | jq -r '.sessions // 0' 2>/dev/null || echo 0)
	if [ "${count:-0}" -ge 4 ]; then
		printf '%s\n' "$population"
		return 0
	fi
	[ "${GC_REX_LISTENER_BENCH_ALLOW_MUTATION:-0}" = "1" ] ||
		fail "the population has fewer than four sessions; set GC_REX_LISTENER_BENCH_ALLOW_MUTATION=1 to add scratch population in $session"
	fail "the population has fewer than four sessions and this driver will not invent city sessions; add scratch windows/blocks in the measurement session by hand"
}

# --- mode: --event-latency -------------------------------------------------

# start_events <file>: append stamped `recv_ns<TAB>line` rows until killed.
start_events() {
	rex events --all --json 2>/dev/null |
		while IFS= read -r l; do
			printf '%s\t%s\n' "$(now_ns)" "$l"
		done >"$1" &
	echo $!
}

line_count() { wc -l <"$1" | tr -d ' '; }

# wait_event <file> <after_line> <kind> <needle>: print "recv_ns<TAB>line".
wait_event() {
	file=$1
	after=$2
	kind=$3
	needle=$4
	i=0
	while [ "$i" -lt 800 ]; do
		row=$(
			awk -v s="$after" -v k="$kind" -v n="$needle" '
				NR > s {
					line = $0
					if (index(line, "\"name\":\"process_changed\"")) c = "terminal.process_changed"
					else if (index(line, "\"name\":\"child_exited\"")) c = "terminal.child_exited"
					else if (index(line, "\"name\":\"progress_report\"")) c = "progress_report"
					else if (index(line, "\"type\":\"session_view_changed\"")) c = "session_view_changed"
					else c = ""
					if (c == k && index(line, n)) { print; exit }
				}
			' "$file"
		)
		if [ -n "$row" ]; then
			printf '%s' "$row"
			return 0
		fi
		sleep 0.005
		i=$((i + 1))
	done
	return 1
}

# poll_until_revision <doc> <sid> <revision>: print recv ns at first reflection.
poll_until_revision() {
	i=0
	while [ "$i" -lt 2000 ]; do
		got=$(jq -r --arg s "$2" '.sessions[$s].revision // 0' "$1" 2>/dev/null || echo 0)
		if [ "$got" -ge "$3" ] 2>/dev/null; then
			now_ns
			return 0
		fi
		sleep 0.015
		i=$((i + 1))
	done
	return 1
}

# poll_until_foreground <doc> <block> <pid>: print recv ns at first reflection.
poll_until_foreground() {
	i=0
	while [ "$i" -lt 2000 ]; do
		got=$(jq -r --arg b "$2" '.blocks[$b].process.foreground.pid // 0' "$1" 2>/dev/null || echo 0)
		if [ "$got" = "$3" ]; then
			now_ns
			return 0
		fi
		sleep 0.015
		i=$((i + 1))
	done
	return 1
}

close_window() { rex window close -s "$session" "$1" >/dev/null 2>&1 || true; }

mode_event_latency() {
	need rex jq awk date sort
	[ -n "$session" ] || fail "REX_SESSION is required for --event-latency"
	[ "${GC_REX_LISTENER_BENCH_ALLOW_MUTATION:-0}" = "1" ] ||
		fail "--event-latency mutates a window in the measurement session; set GC_REX_LISTENER_BENCH_ALLOW_MUTATION=1"
	require_enabled
	evfile=$work/events-$mode.tsv
	: >"$evfile"
	epipe=$(start_events "$evfile")
	trap 'kill "$epipe" 2>/dev/null || true; rm -rf "$work"' EXIT HUP INT TERM
	sleep 1
	viewed=0
	proced=0
	sample=0
	while [ "$sample" -lt "$min_samples" ]; do
		# view change: create a window, close it, and time the doc's revision.
		before=$(line_count "$evfile")
		wjson=$(rex window new -s "$session" "listener-bench-view-$$-$sample" --focus=false --json 2>/dev/null || true)
		if [ -n "$wjson" ]; then
			wid=$(printf '%s' "$wjson" | jq -r '.window_id // empty' 2>/dev/null || true)
			if row=$(wait_event "$evfile" "$before" session_view_changed "$session"); then
				recv=${row%%	*}
				line=${row#*	}
				rev=$(printf '%s' "$line" | sed -n 's/.*"revision":\([0-9]\{1,\}\).*/\1/p' | head -1)
				if [ -n "$rev" ] && t=$(poll_until_revision "$doc" "$session" "$rev"); then
					printf 'session_view_changed\t%s\n' "$((t - recv))" >>"$work/event-latency.tsv"
					viewed=$((viewed + 1))
				fi
			fi
			[ -n "$wid" ] && close_window "$wid"
		fi

		# process change: a window runs `sleep`, its foreground changes.
		before=$(line_count "$evfile")
		pjson=$(rex window new -s "$session" "listener-bench-proc-$$-$sample" --json -- sleep 60 2>/dev/null || true)
		if [ -n "$pjson" ]; then
			pid=$(printf '%s' "$pjson" | jq -r '.block_ids[0] // empty' 2>/dev/null || true)
			bid=$pid
			if row=$(wait_event "$evfile" "$before" terminal.process_changed "$bid"); then
				recv=${row%%	*}
				line=${row#*	}
				fpid=$(printf '%s' "$line" | sed -n 's/.*"foreground":{[^}]*"pid":\([0-9]\{1,\}\).*/\1/p' | head -1)
				if [ -n "$fpid" ] && t=$(poll_until_foreground "$doc" "$bid" "$fpid"); then
					printf 'terminal.process_changed\t%s\n' "$((t - recv))" >>"$work/event-latency.tsv"
					proced=$((proced + 1))
				fi
			fi
			[ -n "$bid" ] && close_window "$(printf '%s' "$pjson" | jq -r '.window_id // empty' 2>/dev/null || true)"
		fi
		sample=$((sample + 1))
	done
	kill "$epipe" 2>/dev/null || true
	echo "listener-bench: view samples=$viewed process samples=$proced (timestamp source: date +%s%N at event receipt; poll interval ~15 ms; delta is an upper bound)" >&2
	if [ ! -s "$work/event-latency.tsv" ]; then
		fail "no event-latency samples were collected"
	fi
	if [ "$viewed" -lt "$min_samples" ] || [ "$proced" -lt "$min_samples" ]; then
		fail "incomplete collection: view samples=$viewed, process samples=$proced, need >= $min_samples of each"
	fi
	# The raw file is the nanosecond record; the summary input is milliseconds.
	[ "$work/event-latency.tsv" = "$outdir/event-latency.tsv" ] || cp "$work/event-latency.tsv" "$outdir/event-latency.tsv"
	ns_tsv_to_ms <"$work/event-latency.tsv" >"$work/event-latency-ms.tsv"
	GC_REX_LISTENER_BENCH_POPULATION=$(population_json) summary_from_tsv <"$work/event-latency-ms.tsv"
}

# --- mode: --rate ----------------------------------------------------------

mode_rate() {
	need rex awk date sort
	[ -n "$session" ] || fail "REX_SESSION is required for --rate"
	cap=$work/events-rate.tsv
	: >"$cap"
	start=$(date +%s)
	startns=$(now_ns)
	# Install cleanup for the capture, the watcher and the scratch session
	# before any of them starts: a signal after the watcher creates the
	# scratch session but before the normal path runs would otherwise delete
	# scratch.session without stopping the watcher or killing the session.
	rate_cleanup() {
		[ -n "${epipe:-}" ] && kill "$epipe" 2>/dev/null || true
		[ -n "${watcher:-}" ] && kill "$watcher" 2>/dev/null || true
		if [ -s "$work/scratch.session" ]; then
			rex kill "$(cat "$work/scratch.session")" >/dev/null 2>&1 || true
		fi
		rm -rf "$work"
	}
	trap 'rate_cleanup; exit 1' HUP INT TERM
	trap 'rate_cleanup' EXIT
	echo "listener-bench: capturing rex events for ${rate_seconds}s" >&2
	epipe=$(start_events "$cap")
	# Idle fallback: after the first minute, if the stream is quiet, drive a
	# scripted workload in a scratch session so the rates are not measured on
	# an idle city. The workload is only ever a dedicated scratch session.
	scratch=
	(
		sleep 60
		n=$(wc -l <"$cap" | tr -d ' ')
		if [ "${n:-0}" -lt "${GC_REX_LISTENER_BENCH_IDLE_MIN:-10}" ] &&
			[ "${GC_REX_LISTENER_BENCH_ALLOW_MUTATION:-0}" = "1" ]; then
			scratch=$(rex new "listener-bench-rate-$$" --json 2>/dev/null | jq -r '.session_id // empty')
			[ -n "$scratch" ] || exit 0
			printf '%s\n' "$scratch" >"$work/scratch.session"
			deadline=$((start + rate_seconds))
			while [ "$(date +%s)" -lt "$deadline" ]; do
				rex window new -s "$scratch" bench --focus=false -- sleep 2 >/dev/null 2>&1 || true
				sleep 2
			done
		fi
	) &
	watcher=$!
	left=$rate_seconds
	while [ "$left" -gt 0 ]; do
		step=$left
		[ "$step" -gt 30 ] && step=30
		sleep "$step"
		left=$((left - step))
	done
	kill "$epipe" 2>/dev/null || true
	kill "$watcher" 2>/dev/null || true
	wait "$epipe" 2>/dev/null || true
	if [ -s "$work/scratch.session" ]; then
		rex kill "$(cat "$work/scratch.session")" >/dev/null 2>&1 || true
	fi
	[ "$cap" = "$outdir/events-rate.tsv" ] || cp "$cap" "$outdir/events-rate.tsv"
	echo "listener-bench: per-minute event counts (minute<TAB>kind<TAB>count), window ${rate_seconds}s, fallback $( [ -s "$work/scratch.session" ] && echo yes || echo no )" >&2
	awk -F'\t' -v start="$startns" '
		{
			ts = $1
			line = $2
			if (index(line, "\"name\":\"process_changed\"")) k = "terminal.process_changed"
			else if (index(line, "\"name\":\"child_exited\"")) k = "terminal.child_exited"
			else if (index(line, "\"name\":\"progress_report\"")) k = "progress_report"
			else if (index(line, "\"type\":\"session_view_changed\"")) k = "session_view_changed"
			else next
			b = int((ts - start) / 60000000000)
			c[b"\t"k]++
			tot[b]++
		}
		END {
			for (key in c) print key"\t"c[key]
		}
	' "$cap" | sort -n | awk -F'\t' '
		{
			printf "minute=%s %s=%s\n", $1, $2, $3
		}
	'
}

# --- dispatch --------------------------------------------------------------

case $mode in
--print-condition) mode_print_condition ;;
--check-document) mode_check_document ;;
--summary) mode_summary ;;
--summary-ns) mode_summary_ns ;;
--latency) mode_latency ;;
--populate) mode_populate ;;
--event-latency) mode_event_latency ;;
--rate) mode_rate ;;
esac
