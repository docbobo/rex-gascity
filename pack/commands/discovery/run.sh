#!/bin/sh
# gc <binding> discovery: list the Gas City commands the UI can run, as JSON.
#
# One entry per command directory under <pack>/commands/ that has both a
# run.sh and a ui.toml. ui.toml opts a command into the control center and may
# override its title and icon. Nested directories are one command whose words
# are the path parts, matching gc's own command discovery.
#
# Output (stdout, exactly one JSON record):
#   {"ok":true,"commands":[{"id","title","description","icon","words":[...]}]}
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if [ -n "${GC_PACK_DIR:-}" ] && [ -d "$GC_PACK_DIR/commands" ]; then
	pack=$GC_PACK_DIR
else
	pack=$(CDPATH= cd -- "$here/../.." && pwd)
fi
commands=$pack/commands

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

# toml_string <file> <key>: the quoted value of a top-level key, or "".
toml_string() {
	sed -n "s/^[[:space:]]*$2[[:space:]]*=[[:space:]]*\"\(.*\)\"[[:space:]]*$/\1/p" "$1" | head -n 1
}

humanize() {
	printf '%s' "$1" | sed 's#[/_-]# #g' |
		awk '{ for (i = 1; i <= NF; i++) $i = toupper(substr($i, 1, 1)) substr($i, 2); print }'
}

words_json() {
	printf '['
	sep=
	for word in $(printf '%s' "$1" | tr '/' ' '); do
		printf '%s"%s"' "$sep" "$(json_escape "$word")"
		sep=,
	done
	printf ']'
}

if [ ! -d "$commands" ]; then
	printf '{"ok":true,"commands":[]}\n'
	exit 0
fi

entries=
# Command directory names are gc command words ([a-z0-9-]), so they never
# contain whitespace and the unquoted expansion below is safe.
runs=$(find "$commands" -name run.sh -type f | sort)
for run in $runs; do
	dir=$(dirname -- "$run")
	[ -f "$dir/ui.toml" ] || continue
	rel=${dir#"$commands"/}
	id=$(printf '%s' "$rel" | tr '/' '-')
	title=$(toml_string "$dir/ui.toml" title)
	[ -n "$title" ] || title=$(humanize "$rel")
	icon=$(toml_string "$dir/ui.toml" icon)
	[ -n "$icon" ] || icon=terminal
	description=
	[ -f "$dir/command.toml" ] && description=$(toml_string "$dir/command.toml" description)
	entry=$(printf '{"id":"%s","title":"%s","description":"%s","icon":"%s","words":%s}' \
		"$(json_escape "$id")" "$(json_escape "$title")" "$(json_escape "$description")" \
		"$(json_escape "$icon")" "$(words_json "$rel")")
	if [ -z "$entries" ]; then
		entries=$entry
	else
		entries=$entries,$entry
	fi
done

printf '{"ok":true,"commands":[%s]}\n' "$entries"
