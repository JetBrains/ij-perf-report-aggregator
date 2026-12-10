---
status: proposed
sources:
  - claude:3285d6cc-6a42-4d09-85f4-2182d23d2825
  - dashboard/new-dashboard/src/components/air/PerformanceDashboard.vue@branch:mano/air-light-history-start
added: 2026-12-10
procedure: true
---

# How to review a PR on ij-perf-report-aggregator in the Air automation

## Situation

Triggered as an Air Automations run in a cloud environment with the repo cloned at /workspaces/ij-perf-report-aggregator (branch checked out at the PR head). The task is to review an open GitHub PR (e.g. PR <N>) using the repo skill .claude/skills/review-ij-perf (its references/review-protocol.md and ij-perf-context.md). gh CLI is available and authenticated. pnpm is NOT installed and the global npm prefix is not writable (EACCES). Node is v26.12.1 while the project's devEngines requires ^26.13.1. No human reads the output; the review is posted to GitHub.

## Tried

- `pnpm install --frozen-lockfile` / `pnpm vue-tsc ...`: /bin/bash: line 1: pnpm: command not found.
- `sudo npm i -g pnpm`: sudo: npm: command not found.
- `npm i -g pnpm` from /tmp: npm error code EACCES, mkdir '/usr/local/nvm/versions/node/v26.12.1/lib/node_modules/pnpm'.
- `npx -y pnpm@latest install --frozen-lockfile`: npm error EBADDEVENGINES (node 26.12.1 vs required ^26.13.1).
- `pnpm --config.engine-strict=false install`: still failed with the runtime version check; the fix that worked was the flag `--runtime-on-fail=ignore`.

## What worked

1. Load the skill (Skill review-ij-perf) and read references/review-protocol.md. Check PR state: `gh pr view <N> --json state,isDraft,headRefOid,baseRefOid,reviews,comments,title`.
2. Read the PR diff: `gh pr diff <N>`. If the git history is shallow, rely on the diff and `git show <head sha> --stat`.
3. Decide baseline: if this workflow already reviewed the current head SHA, stop without posting. Otherwise review the full effective diff.
4. Read the changed files in full (e.g. `cat -n <file>`) and the helpers they call (grep for the config/props names across dashboard/new-dashboard/src). Check git log on the file via `gh api "repos/JetBrains/ij-perf-report-aggregator/commits?path=<file>&per_page=40"` to understand why the change was made.
5. Install tooling without global install: `cd /tmp && npm i --prefix /tmp/pn pnpm`, then from the repo run `P="/tmp/pn/node_modules/.bin/pnpm --runtime-on-fail=ignore"; $P install --frozen-lockfile; $P vue-tsc --noEmit -p dashboard/new-dashboard; $P lint; $P test`. Expected: tsc exit 0, oxlint clean, 390 tests passing in 45 files.
6. Check existing inline comments with `gh api repos/JetBrains/ij-perf-report-aggregator/pulls/<N>/comments --jq '.[] | {path,line,html_url}'`.
7. Submit the review: write a JSON body with commit_id = head SHA, event (APPROVE or COMMENT), body, and inline comments, then post it through the GitHub API. The review skill requires the body to be exactly the sentence it specifies, with no Air signature.
8. Write the summary to $AIR_ARTIFACTS_DIR/Summary.md.
9. Confirm with `gh pr view <N> --json reviews` that the review state is APPROVED/COMMENTED on the head SHA.

## Cost

About 20 tool calls, of which 8 were failed attempts to install pnpm and run it (command not found, EACCES, EBADDEVENGINES) before the --runtime-on-fail=ignore route worked.
