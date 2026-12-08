#!/usr/bin/env bash
set -euo pipefail

agent=${1:-codex}
case "$agent" in
    codex|claude) ;;
    *) printf 'Usage: %s [codex|claude] [new-directory]\n' "$0" >&2; exit 2 ;;
esac
if [[ $# -gt 2 ]]; then
    printf 'Usage: %s [codex|claude] [new-directory]\n' "$0" >&2
    exit 2
fi
mode=${SKILL_CHANGER_DEMO_MODE:-link}
case "$mode" in
    link|copy) ;;
    *) printf 'Set SKILL_CHANGER_DEMO_MODE to link or copy.\n' >&2; exit 2 ;;
esac

quickstart=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
release_root=$(cd -- "$quickstart/../.." && pwd)
if [[ -x "$release_root/skill-changer" ]]; then
    cli="$release_root/skill-changer"
elif [[ -x "$release_root/skill-changer.exe" ]]; then
    cli="$release_root/skill-changer.exe"
else
    cli=skill-changer
fi
if ! command -v "$cli" >/dev/null || ! command -v git >/dev/null; then
    printf 'The demo needs skill-changer and Git. See the README for installation.\n' >&2
    exit 1
fi

if [[ $# -eq 2 ]]; then
    mkdir -- "$2"
    demo_root=$(cd -- "$2" && pwd)
else
    demo_root=$(mktemp -d "${TMPDIR:-/tmp}/skill-changer-demo.XXXXXX")
fi
printf 'Demo directory: %s\n' "$demo_root"

review="$demo_root/review"
cp -R "$quickstart/project" "$review"
target=".agents/skills"
if [[ "$agent" == claude ]]; then
    target=".claude/skills"
fi
{
    if [[ "$mode" == copy ]]; then
        printf 'skill_mode = "copy"\n'
    fi
    sed "s@^target = \".agents/skills\"@target = \"$target\"@" \
        "$quickstart/project/skill-changer.toml"
} > "$review/skill-changer.toml"

"$cli" sync --source "$quickstart/library" --target "$review/library"
cd -- "$review"
git init -q -b main
git add .
git -c user.name='skill-changer demo' -c user.email=demo@example.com \
    -c commit.gpgsign=false commit -qm 'Set up the demo project'
"$cli" load review
"$cli" worktree add --role implement -b implement ../implement
"$cli" status --all
