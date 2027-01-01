#!/usr/bin/env bash
# Runs scripts/check.sh on a build host over SSH, in a scratch directory there
# (CHECK_REMOTE_DIR, relative to the remote home). How the code gets there
# depends on CHECK_SOURCE:
#
#   rsync (default)  the working tree as it is now, committed or not, is
#                    rsynced over. Ignored files (node_modules, bin, .env,
#                    test output) are not sent.
#   git              the host fetches the current branch from GitHub (origin,
#                    over https) and checks out this commit. Nothing is copied
#                    from this machine, so the commit must be pushed first;
#                    uncommitted changes are not tested.
#
# Either way the host keeps its own node_modules between runs, and on failure
# the e2e results are copied back to ui/e2e/test-results.
#
#   make check-remote                                  # default host, rsync
#   CHECK_HOST=other make check-remote
#   CHECK_HOST=other CHECK_SOURCE=git make check-remote
set -euo pipefail
cd "$(dirname "$0")/.."
host=${CHECK_HOST:-casp-build-01}
dir=${CHECK_REMOTE_DIR:-claude-harness-check}
source=${CHECK_SOURCE:-rsync}
skip_e2e=${CHECK_SKIP_E2E:-}

case "$source" in
rsync)
  echo "==> syncing the working tree to $host:~/$dir"
  rsync -az --delete --filter=':- .gitignore' --exclude=/.env \
    ./ "$host:$dir/"
  # One run at a time per host directory.
  remote="cd $(printf %q "$dir") && flock -n .check.lock env CHECK_SKIP_E2E=$(printf %q "$skip_e2e") scripts/check.sh"
  ;;
git)
  branch=$(git symbolic-ref --short -q HEAD) || {
    echo "CHECK_SOURCE=git needs a branch checked out (HEAD is detached)" >&2
    exit 1
  }
  sha=$(git rev-parse HEAD)
  git fetch -q origin "$branch" 2>/dev/null || true
  if ! git merge-base --is-ancestor "$sha" "refs/remotes/origin/$branch" 2>/dev/null; then
    echo "$branch at ${sha:0:7} is not on GitHub yet: push it first (git push -u origin $branch)" >&2
    exit 1
  fi
  if [ -n "$(git status --porcelain)" ]; then
    echo "!! uncommitted changes are not tested: the host checks out ${sha:0:7}" >&2
  fi
  url=$(git remote get-url origin)
  case "$url" in
  git@github.com:*) url="https://github.com/${url#git@github.com:}" ;;
  ssh://git@github.com/*) url="https://github.com/${url#ssh://git@github.com/}" ;;
  esac
  echo "==> $host fetches $branch (${sha:0:7}) from $url"
  # Runs on the host under flock (one run at a time per directory). The clone
  # keeps ui/node_modules; everything else not in the commit is removed.
  script='set -e
url=$1 branch=$2 sha=$3 dir=$4 skip=$5
cd
[ -d "$dir/.git" ] || git clone -q "$url" "$dir"
cd "$dir"
git remote set-url origin "$url"
git fetch -q origin "+refs/heads/$branch:refs/remotes/origin/$branch"
git checkout -q --detach "$sha"
git clean -fdxq -e /ui/node_modules
exec env CHECK_SKIP_E2E="$skip" scripts/check.sh'
  q() { printf '%q ' "$@"; }
  remote="cd && flock -n $(q ".$dir.lock") bash -c $(q "$script") _ $(q "$url" "$branch" "$sha" "$dir" "$skip_e2e")"
  ;;
*)
  echo "unknown CHECK_SOURCE: $source (rsync or git)" >&2
  exit 2
  ;;
esac

# With a terminal, -t lets Ctrl-C reach the remote run.
tty=()
if [ -t 0 ]; then tty=(-t); fi
status=0
ssh "${tty[@]}" "$host" "$remote" || status=$?
if [ "$status" != 0 ]; then
  rsync -az "$host:$dir/ui/e2e/test-results/" ui/e2e/test-results/ 2>/dev/null &&
    echo "e2e results copied to ui/e2e/test-results/" || true
fi
exit "$status"
