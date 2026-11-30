#!/bin/sh
# gc <binding> discovery: list the Gas City commands the UI can run, as JSON.
#
# One entry per command directory under <pack>/commands/ that has both a
# run.sh and a ui.toml. ui.toml opts a command into the control center and may
# override its title, description and icon. Nested directories are one command
# whose words are the path parts, matching gc's own command discovery.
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

# json_escape wraps a value as the inside of a JSON string: backslash, quote,
# tab, carriage return and newline, which a TOML escape can put in a value.
json_escape() {
	printf '%s' "$1" | awk '
		BEGIN { ORS = "" }
		{
			if (NR > 1) {
				printf "%s", "\\n"
			}
			s = $0
			out = ""
			for (i = 1; i <= length(s); i++) {
				c = substr(s, i, 1)
				if (c == "\\") out = out "\\\\"
				else if (c == "\"") out = out "\\\""
				else if (c == "\t") out = out "\\t"
				else if (c == "\r") out = out "\\r"
				else out = out c
			}
			printf "%s", out
		}
	'
}

# toml_string <file> <key>: a top-level `key = "..."` value with its escapes
# resolved. Exits 0 and prints the value when the key is a complete TOML
# string, 1 when the file has no such key, and 2 when the key is there but its
# value is not a plain string this reads (a multi-line `"""` string, an
# unquoted value, or one that does not close). A trailing inline comment is
# not part of the value, and `\"` is a quote inside it, not its end.
toml_string() {
	awk -v key="$2" '
		{
			if (done) next
			line = $0
			sub(/^[ \t]+/, "", line)
			if (index(line, key) != 1) next
			rest = substr(line, length(key) + 1)
			if (rest !~ /^[ \t]*=/) next
			rest = substr(rest, index(rest, "=") + 1)
			sub(/^[ \t]+/, "", rest)
			if (substr(rest, 1, 3) == "\"\"\"") {
				done = 2
				exit
			}
			if (substr(rest, 1, 1) != "\"") {
				done = 2
				exit
			}
			out = ""
			esc = 0
			for (i = 2; i <= length(rest); i++) {
				c = substr(rest, i, 1)
				if (esc) {
					if (c == "n") out = out "\n"
					else if (c == "t") out = out "\t"
					else out = out c
					esc = 0
					continue
				}
				if (c == "\\") {
					esc = 1
					continue
				}
				if (c == "\"") {
					printf "%s", out
					done = 1
					exit
				}
				out = out c
			}
			done = 2
			exit
		}
		END {
			if (done == 1) exit 0
			if (done == 2) exit 2
			exit 1
		}
	' "$1"
}

# toml_setting <file> <key> <fallback>: the key's value, or the fallback when
# the key is absent. A key that is there but unreadable prints nothing: the
# file stated a value, so substituting another one would misreport the file.
toml_setting() {
	_toml_status=0
	_toml_value=$(toml_string "$1" "$2") || _toml_status=$?
	if [ "$_toml_status" -eq 0 ]; then
		printf '%s' "$_toml_value"
	elif [ "$_toml_status" -ne 2 ]; then
		printf '%s' "$3"
	fi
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

# entries prints one JSON object per discovered command, each on its own line.
# find writes one full path per line, read with IFS= so a pack directory with
# spaces reaches dirname whole; the paths never reach an unquoted expansion.
entries() {
	find "$commands" -name run.sh -type f | sort | while IFS= read -r run; do
		dir=$(dirname -- "$run")
		[ -f "$dir/ui.toml" ] || continue
		rel=${dir#"$commands"/}
		id=$(printf '%s' "$rel" | tr '/' '-')
		title=$(toml_setting "$dir/ui.toml" title "$(humanize "$rel")")
		icon=$(toml_setting "$dir/ui.toml" icon terminal)
		# ui.toml's description wins; command.toml's is the fallback when ui.toml
		# does not state one at all. A value ui.toml does state is kept, even when
		# this cannot read it, as with title above.
		description=
		desc_status=0
		description=$(toml_string "$dir/ui.toml" description) || desc_status=$?
		if [ "$desc_status" -eq 1 ] && [ -f "$dir/command.toml" ]; then
			description=$(toml_setting "$dir/command.toml" description "")
		fi
		printf '{"id":"%s","title":"%s","description":"%s","icon":"%s","words":%s}\n' \
			"$(json_escape "$id")" "$(json_escape "$title")" \
			"$(json_escape "$description")" "$(json_escape "$icon")" \
			"$(words_json "$rel")"
	done
}

if [ ! -d "$commands" ]; then
	printf '{"ok":true,"commands":[]}\n'
	exit 0
fi

records=$(entries)
printf '{"ok":true,"commands":[%s]}\n' \
	"$(printf '%s' "$records" | awk 'NR > 1 { printf "," } { printf "%s", $0 }')"
