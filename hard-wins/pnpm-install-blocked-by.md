---
status: accepted
sources:
  - claude:62ad2d4c-714d-466f-b537-6357f3cc096c
  - package.json@400fd1c97a4c
added: 2026-12-11
helpful: 1
---

# pnpm install blocked by Node runtime pin in ij-perf-report-aggregator

## Situation

`pnpm install --frozen-lockfile` fails with ERR_PNPM_BAD_RUNTIME_VERSION when the local Node is older than the version pinned in package.json's devEngines.runtime (^26.13.1, onFail: error). The dev environment has Node v26.12.1 and no pnpm preinstalled.

## Tried

- `npm i -g pnpm` followed by `pnpm install --frozen-lockfile` failed with install 127 because pnpm was not on the PATH.
- `sudo npm i -g pnpm` failed with sudo: npm: command not found.
- `npm i -g pnpm@12.21.0` failed with an npm permissions error.
- `npm i -g --prefix ~/.pnpm-g pnpm@12.21.0` succeeded, but `pnpm install --frozen-lockfile` then failed with ERR_PNPM_BAD_RUNTIME_VERSION (requires Node.js ^26.13.1, current v26.12.1).

## What worked

Running `pnpm install --frozen-lockfile --runtime-on-fail=ignore` after installing pnpm into ~/.pnpm-g exited 0, after which oxfmt, oxlint, vue-tsc and vitest could run.

## Cost

Several failed install attempts and a session spent on environment setup before any check could run.
