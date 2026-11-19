#!/usr/bin/env sh
#
# install-hooks.sh — install the local git hooks that guard against secrets.
#
# Usage:
#   sh scripts/install-hooks.sh
#
# The hooks are written into .git/hooks/ and are therefore local to this
# clone: they are never committed and never shared. Every developer, and
# every clone on every platform, installs them once after cloning:
#
#   git clone <repo> && cd <repo> && sh scripts/install-hooks.sh
#
# The hooks call scripts/secret-scan.sh, and additionally call gitleaks when
# it is available on PATH. gitleaks is not required; the scanner alone covers
# the credential shapes that matter here.

set -u

if ! git rev-parse --git-dir >/dev/null 2>&1; then
	echo "install-hooks: run this from inside a git repository." >&2
	exit 2
fi

root="$(git rev-parse --show-toplevel)"
hooks_dir="$(git rev-parse --git-dir)/hooks"

if [ ! -d "$hooks_dir" ]; then
	mkdir -p "$hooks_dir" || exit 2
fi

write_hook() {
	name="$1"
	body="$2"
	target="$hooks_dir/$name"

	if [ -f "$target" ] && ! grep -q "install-hooks.sh" "$target" 2>/dev/null; then
		echo "install-hooks: $name already exists and was not installed by this script."
		echo "install-hooks: leaving it alone. Merge the secret-scan call by hand if you want it."
		return 0
	fi

	printf '%s\n' "$body" >"$target"
	chmod +x "$target" 2>/dev/null || true
	echo "install-hooks: installed $name"
}

PRE_COMMIT='#!/bin/sh
# Installed by scripts/install-hooks.sh — do not edit by hand.
repo_root="$(git rev-parse --show-toplevel)"

if command -v gitleaks >/dev/null 2>&1; then
	if ! gitleaks protect --staged --redact --no-banner; then
		echo "pre-commit: gitleaks found secrets in the staged changes." >&2
		exit 1
	fi
fi

if ! sh "$repo_root/scripts/secret-scan.sh" --staged; then
	exit 1
fi

exit 0
'

PRE_PUSH='#!/bin/sh
# Installed by scripts/install-hooks.sh — do not edit by hand.
repo_root="$(git rev-parse --show-toplevel)"

if command -v gitleaks >/dev/null 2>&1; then
	if ! gitleaks detect --redact --no-banner --log-opts="--all"; then
		echo "pre-push: gitleaks found secrets in the history." >&2
		exit 1
	fi
fi

if ! sh "$repo_root/scripts/secret-scan.sh"; then
	exit 1
fi

exit 0
'

write_hook pre-commit "$PRE_COMMIT"
write_hook pre-push "$PRE_PUSH"

echo ""
echo "install-hooks: done."
echo "install-hooks: install gitleaks for a deeper historical scan:"
echo "                https://github.com/gitleaks/gitleaks#install"
