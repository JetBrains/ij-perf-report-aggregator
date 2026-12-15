# Memory

## Index
- [[ci/junie-workflow-pinning]] The `junie.yml` GitHub workflow calls the reusable workflow `ej-issue.yml` from another repository, pinned to a commit SHA.
- [[testing/dashboard-tooling-environment]] pnpm is not preinstalled in the ij-perf-report-aggregator dev environment; the required Node.js version, the repo's pnpm pin, and the dashboard type-check and lint commands.
- [[data-query/query-encoding]] Queries sent to `/api/q/` are zstd-compressed with a shared dictionary and base64 RawURL encoded; the decoder and the dashboard loader.
- [[data-query/api-endpoints]] Which API host the dashboard's `/api/q/` requests go to, and how the production API answers unauthenticated requests (OAuth redirect).
- [[dashboard/machine-selection]] Machine selection precedence in the dashboard: persisted state beats DashboardPage `initial-machine`; drilldown agent names are normalized to hardware-class groups.
- [[dashboard/navigate-to-test]] In ij-perf-report-aggregator, the "Navigate to test" sidebar action on dashboard pages without a tests route (such as `/
- [[dashboard/route-definitions]] In ij-perf-report-aggregator, the dashboard routes are defined in `dashboard/new-dashboard/src/routes.ts`: the route pre
