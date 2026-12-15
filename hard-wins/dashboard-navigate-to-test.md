---
status: accepted
sources:
  - claude:5477a5e7-3809-4690-9180-0758cce23abb
  - dashboard/new-dashboard/src/components/common/sideBar/TestActions.vue@branch:idecli-dashboard
  - dashboard/new-dashboard/src/routes.ts@branch:idecli-dashboard
added: 2026-12-15
---

# Dashboard "Navigate to test" action after removing a route

## Situation

In ij-perf-report-aggregator's dashboard, the sidebar "Navigate to test" action is offered on any page except testsDev, tests and explore. It opens the route built by getNavigateToTestUrl. After the IDE CLI tests route (`/idecli/tests`) was removed, that URL matched no route and there is no catch-all, so the new tab was blank.

## Tried

- Removing the `/idecli/tests` route in routes.ts left the "Navigate to test" action on `/idecli/dashboard` and `/idecli/hooks` still pointing at `/idecli/tests`.

## What worked

Not fixed in the session; the reviewer left a non-blocking comment suggesting restoring the route without a tab, or hiding the action on pages without a tests route.

## Cost

A review finding that the earlier suggested fix introduced a dead link; the approval was posted with this issue left open.
