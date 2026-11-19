#!/usr/bin/env sh
#
# secret-scan.sh — fail when a high-signal credential appears in tracked content.
#
# Usage:
#   scripts/secret-scan.sh                # scan the working tree
#   scripts/secret-scan.sh --staged       # scan the git index (pre-commit)
#   scripts/secret-scan.sh path/to/dir    # scan specific paths
#
# Exit codes: 0 = clean, 1 = credentials found, 2 = usage error.
#
# This is a backstop, not a substitute for judgement. The patterns are
# deliberately high-signal: they match the credential shapes that actually
# occur in this project and nothing else, so the check does not cry wolf on
# ordinary code, documentation or test fixtures.
#
# gitleaks, when installed, provides the deeper historical scan. See
# scripts/install-hooks.sh and .github/workflows/ci.yml.

set -u

# Credential shapes: Anthropic, MiniMax, OpenAI, OpenRouter, GitHub, Slack,
# AWS, Google, any PEM private key, and bearer tokens.
PATTERN='sk-ant-api[0-9]{2}-[A-Za-z0-9_-]{16,}|sk-cp-[A-Za-z0-9_-]{20,}|sk-or-v1-[A-Za-z0-9]{16,}|sk-proj-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|Bearer [A-Za-z0-9._~+/=-]{24,}'

usage() {
	cat >&2 <<'EOF'
usage: secret-scan.sh [--staged] [path ...]

  --staged   scan the git index instead of the working tree
EOF
}

report() {
	echo "" >&2
	echo "secret-scan: credential-shaped strings found." >&2
	echo "$1" >&2
	echo "" >&2
	echo "Do not commit these. Remove them from the working tree, rotate the" >&2
	echo "credential if it was ever published, and stage the clean version." >&2
}

scan_staged() {
	git grep --cached -n -I -E -e "$PATTERN" -- . ':!dist' ':!vendor' 2>/dev/null
}

scan_tree() {
	grep -r -n -I -E -e "$PATTERN" \
		--exclude-dir=dist \
		--exclude-dir=vendor \
		--exclude-dir=node_modules \
		--exclude-dir=.git \
		"$@" 2>/dev/null
}

staged=false
paths=""

for arg in "$@"; do
	case "$arg" in
	--staged) staged=true ;;
	-h | --help)
		usage
		exit 0
		;;
	-*)
		usage
		exit 2
		;;
	*) paths="$paths $arg" ;;
	esac
done

if [ "$staged" = true ]; then
	if ! git rev-parse --git-dir >/dev/null 2>&1; then
		echo "secret-scan: --staged requires a git repository." >&2
		exit 2
	fi
	out="$(scan_staged)"
else
	if [ -z "$paths" ]; then
		paths="."
	fi
	# shellcheck disable=SC2086
	out="$(scan_tree $paths)"
fi

if [ -n "$out" ]; then
	report "$out"
	exit 1
fi

echo "secret-scan: clean."
exit 0
