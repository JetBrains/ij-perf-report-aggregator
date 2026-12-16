[![JetBrains incubator project](https://jb.gg/badges/incubator-flat-square.svg)](https://confluence.jetbrains.com/display/ALL/JetBrains+on+GitHub)
![](https://camo.githubusercontent.com/be6f8b50b2400e8b0dc74e58dd9a68803fe6698f5f30d843a7504888879f8392/68747470733a2f2f6a622e67672f6261646765732f696e63756261746f722d706c61737469632e737667)
[![lint-and-test](https://github.com/JetBrains/ij-perf-report-aggregator/actions/workflows/lint-and-test.yml/badge.svg)](https://github.com/JetBrains/ij-perf-report-aggregator/actions/workflows/lint-and-test.yml)

## IJ Perf

Tool to collect performance reports in various formats from TeamCity, insert into ClickHouse, send notifications about degradations and visualize the results.

- `clickhouse-backup` - backup clickhouse data.
- `clickhouse-restore` - restore clickhouse data.
- `backend` - server, provide access to ClickHouse and Postgres via HTTP API
- `tc-collector` - collect performance reports from [TeamCity artifacts](https://www.jetbrains.com/help/teamcity/build-artifact.html) and insert to ClickHouse.
- `degradation-detector` service that checks for performance degradations and sends notifications.

### Dashboard Editing

Directory `dashboard` contains Vue.js application built using [PrimeVue](https://primevue.org/) UI Library.

- `pnpm i` to install dependencies
- `pnpm vite serve` to start a dev server with hot module replacement.
- `pnpm vite serve --host` to start a dev server with hot module replacement on 0.0.0.0.
- `pnpm build` to build for production and `pnpm vite preview` to preview the production build.
- You can change server to the local one in `ServerWithCompressConfigurator.ts`
  - To test your changes against production server, replace the url to `https://ij-perf-api.labs.jb.gg`. Make sure you have access to the internal network.

To change dashboard, edit your dashboard page in `dashboard/new-dashboard/src/components`

### Edit TeamCity configurations for collection

Repository with a list of TeamCity configurations that are collected
[ij-report-aggregator-deployment/report-aggregator/](https://code.jetbrains.team/p/ij-report-aggregator-deployment/repositories/report-aggregator)

### Quality incidents (Detective)

IJ Perf is the producer and the gateway of Detective's quality incidents (contract: Detective's
`server/resources/incidents/openapi.yaml`). Everything is off until configured.

- `degradation-analyzer` reports each new degradation as an observation: `DETECTIVE_INCIDENTS_URL`,
  `DETECTIVE_INCIDENTS_PRODUCER_TOKEN`, `INCIDENT_INSTANCE` (default `ijperf`), `INCIDENT_CI_ID` (default `teamcity`).
- `backend` proxies `/api/v1/incidents*` to Detective for the signed-in person (gateway token and a 2-minute HS256
  `X-Actor-Assertion`): `DETECTIVE_INCIDENTS_URL`, `DETECTIVE_INCIDENTS_GATEWAY_TOKEN`, `INCIDENT_ASSERTION_SECRET`
  (32+ bytes, shared with Detective), `INCIDENT_ASSERTION_ISSUER` (default `ijperf`), `INCIDENT_ACCEPT_RISK_USERS`
  (emails that may resolve as accepted risk). With the producer token it also stores a chart point as a MANUAL
  observation (`POST /api/incidents/observe`, `/api/incidents/point`), reading the values from ClickHouse.
- Detective's recovery checks read `POST /api/v1/perf/measurements/query` with a token of `INCIDENT_RECOVERY_TOKENS`.
- Detective's outbox events arrive at `POST /api/incidents/events`, signed with `INCIDENT_WEBHOOK_SECRET`
  (`X-Detective-Signature: sha256=<hex HMAC of the body>`). An `incident.investigation_requested` of a point runs as
  one LLM analysis of the degradation (table `incident_analyses`, `db-schema/meta/incident_analyses.sql`); IJ Perf
  reports it RUNNING, then DONE with the analysis' comment and suspected commits, or FAILED, through
  `PUT /api/v1/sources/ijperf/investigations/{id}` with the producer token. A bisect is not started from an event:
  it needs the test patterns and commits the chart's Bisect dialog picks. `INCIDENT_DASHBOARD_URL` (default
  `https://ij-perf.labs.jb.gg`) is the base of the analysis links.
- The point sidebar removes a point from an incident: a point that only joined is detached; the incident a point was
  opened from is deleted (Detective's `POST /api/v1/incidents/{key}/delete`, allowed until it has evidence, an issue or
  an investigation; soft, Detective keeps its history), otherwise the dialog sends you to close it in its card.
- Charts show the incidents of their points as pins (`POST /api/incidents/markers`): violet where an incident saw the
  shift, teal where its recovery check passed, grey once resolved.
- Observations name the machine by its hardware group, so the detector, chart points and recovery reads agree.
- Dashboard: the point sidebar lists the incidents of the series and adds the point to an incident; `/incidents` is
  the queue and `/incidents/:key` the card. Locally `INCIDENT_LOCAL_USER` stands for the signed-in person (never in a
  deployment), and `VITE_IJPERF_SERVER_URL=http://localhost:9044 pnpm vite serve` points the dashboard at a local backend.
