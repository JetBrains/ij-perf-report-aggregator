---
status: accepted
sources:
  - claude:3285d6cc-6a42-4d09-85f4-2182d23d2825
  - dashboard/new-dashboard/src/components/air/PerformanceDashboard.vue@branch:mano/air-light-history-start
  - claude:db36d02e-0f0b-4141-80cb-aae3ee0c919b
  - dashboard/new-dashboard/src/routes.ts@branch:idecli-dashboard
added: 2026-12-10
procedure: true
helpful: 1
---

# How to review a PR on ij-perf-report-aggregator in the Air automation

## Situation

Triggered as an Air Automations run in a cloud environment with the repo cloned at /workspaces/ij-perf-report-aggregator, on the PR head branch (idecli-dashboard here; the branch is not master and origin/master has no merge base with it in this clone, so `git diff origin/master...HEAD` fails with "no merge base"; use `gh pr diff <N>` instead). The task is to review an open GitHub PR <N> using the repo skill .claude/skills/review-ij-perf (references/review-protocol.md, ij-perf-context.md). gh CLI is available and authenticated. pnpm is NOT installed and the global npm prefix is not writable (EACCES). Node is v26.12.1 while the project's devEngines requires ^26.13.1. No human reads the output; the review is posted to GitHub and a summary is written to $AIR_ARTIFACTS_DIR.

## Tried

- `pnpm install --frozen-lockfile` / `pnpm vue-tsc ...`: /bin/bash: line 1: pnpm: command not found.
- `sudo npm i -g pnpm`: sudo: npm: command not found.
- `npm i -g pnpm` from /tmp: npm error code EACCES, mkdir '/usr/local/nvm/versions/node/v26.12.1/lib/node_modules/pnpm'.
- `npx -y pnpm@latest install --frozen-lockfile`: npm error EBADDEVENGINES (node 26.12.1 vs required ^26.13.1).
- `pnpm install --frozen-lockfile` without a runtime flag: ERR_PNPM_BAD_RUNTIME_VERSION "This project requires Node.js ^26.13.1. Your current Node.js is v26.12.1"; `pnpm --config.engine-strict=false install` also still failed the runtime check. The working fix is `--runtime-on-fail=ignore`.
- `git diff origin/master...HEAD`: fatal: origin/master...HEAD: no merge base (use `gh pr diff <N>` instead).

## What worked

1. Load the skill (Skill review-ij-perf) and read references/review-protocol.md. Check PR state: `gh pr view <N> --json state,isDraft,title,body,headRefOid,baseRefOid,commits,files`, plus `gh api repos/JetBrains/ij-perf-report-aggregator/pulls/<N>/reviews` (use --jq length to count) and `.../pulls/<N>/comments`.
2. Read the PR diff: `gh pr diff <N>`. Read `git log --oneline -3` for the head commit.
3. Decide baseline per the protocol: if this workflow already reviewed the current head SHA (its own review with commit_id = head), stop without posting. Otherwise review the full effective diff.
4. Read the changed files in full (e.g. `cat -n <file>`) and the helpers they call (grep for the config/props names across dashboard/new-dashboard/src). Look at the history of a changed file or a commit's patch with `gh api "repos/JetBrains/ij-perf-report-aggregator/commits?path=<file>&per_page=40"` or `gh api repos/JetBrains/ij-perf-report-aggregator/commits/<sha> --jq '.files[] | .patch'`.
5. Install tooling without global install, from /tmp: `cd /tmp && npm i --prefix /tmp/pn pnpm`. Then from the repo root: `P="/tmp/pn/node_modules/.bin/pnpm --runtime-on-fail=ignore"; $P install --frozen-lockfile; $P vue-tsc --noEmit -p dashboard/new-dashboard; $P lint; $P test`. Also run `$P exec vitest run <new test file>` for the new test and `oxfmt --check` on the changed files. Expected: tsc exit 0, oxlint clean, all tests passing.
6. Check existing inline comments with `gh api repos/JetBrains/ij-perf-report-aggregator/pulls/<N>/comments --jq '.[] | {path,line,html_url}'`.
7. Submit the review: write a JSON file (e.g. /tmp/review.json) with commit_id = head SHA, event (APPROVE or COMMENT), body, and inline comments (path, line, side RIGHT, body). Post with `gh api -X POST repos/JetBrains/ij-perf-report-aggregator/pulls/<N>/reviews --input /tmp/review.json --jq '{id,state,commit_id,html_url}'`. Do not run `gh` from /tmp for this: run it from the repo directory, because gh inside /tmp reports "not a GitHub repo (origin=<none>)". The review skill requires the body to be exactly the sentence it specifies, with no Air signature. Delete the temp JSON afterwards.
8. Write the summary to $AIR_ARTIFACTS_DIR/Summary.md (mkdir -p first).
9. Confirm with `gh pr view <N> --json headRefOid,state` and `gh api .../pulls/<N>/reviews` that the review state is APPROVED/COMMENTED on the head SHA.

Rules: in the final message to the user, state that pnpm needed --runtime-on-fail=ignore and that checks passed; state what could not be verified (e.g. deployment-repo config that is not in the checkout).

## Cost

About 35 tool calls on the procedure. About 8 were failed attempts to install and run pnpm (command not found, EACCES, EBADDEVENGINES, ERR_PNPM_BAD_RUNTIME_VERSION) before the --runtime-on-fail=ignore route worked; one gh call from /tmp failed with 'not a GitHub repo' and had to be rerun from the repo directory.
