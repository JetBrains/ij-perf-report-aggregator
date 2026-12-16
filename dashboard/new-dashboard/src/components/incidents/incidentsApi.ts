// The quality incidents of Detective through IJ Perf's gateway (/api/v1/incidents*, Quality-Incidents-MVP.openapi.yaml).
import { ServerWithCompressConfigurator } from "../../configurators/ServerWithCompressConfigurator"

export type IncidentStatus = "NEW" | "ACTIVE" | "VERIFYING" | "RESOLVED"
export type Health = "FAILING" | "INTERMITTENT" | "QUIET" | "RECOVERED" | "GONE" | "UNKNOWN"
export type Severity = "UNRATED" | "S1" | "S2" | "S3" | "S4"
export type Resolution = "FIXED" | "RECOVERED" | "OBSOLETE" | "NOT_A_DEFECT" | "DUPLICATE" | "ACCEPTED_RISK"
type LinkRole = "PRIMARY" | "AFFECTED" | "SUPPORTING" | "CONTROL"
export type Queue = "OPEN" | "MINE" | "TEAM" | "UNASSIGNED" | "ATTENTION" | "VERIFYING" | "RESOLVED"

export interface Series {
  instance: string
  db: string
  table: string
  project: string
  metric: string
  branch: string
  machine: string
  mode: string
  buildType: string
  unit: string
  better: "LOWER" | "HIGHER" | "UNKNOWN"
  statistic: string
}

interface Run {
  ci: string
  buildId: string
  runKey: string
  buildNumber?: string
  installerBuildId?: string
  observedAt: string
  url?: string
}

interface Estimate {
  value: number
  n: number
}

export interface Observation {
  observationId: string
  source: "DETECTOR" | "MANUAL"
  point: { series: Series; run: Run }
  kind: "REGRESSION" | "IMPROVEMENT" | "NEUTRAL" | "UNKNOWN"
  boundary: "EXACT" | "WINDOW" | "UNKNOWN"
  before?: Estimate
  after: Estimate
  previousRun?: Run
  chartUrl: string
}

export interface PerfSignal {
  type: "PERF_POINT"
  signalId: string
}

export interface Summary {
  key: string
  title: string
  kind: "PERF_REGRESSION" | "TEST_FAILURE"
  status: IncidentStatus
  health: Health
  severity: Severity
  version: number
  url: string
  ownerTeam?: string
  triageAssignee?: string
  stage?: string
  resolution?: Resolution
  resolutionReason?: string
  duplicateOf?: string
  nextAction?: string
  lastSeen?: string
  healthCheckedAt?: string
}

interface Link {
  linkId: string
  signal: PerfSignal | { type: "FAILURE" }
  role: LinkRole
  observation?: Observation
  health?: Health
  requiredForRecovery?: boolean
  firstSeen?: string
  lastSeen?: string
}

interface IssueLink {
  issueKey: string
  role: "PRIMARY" | "RELATED"
  url: string
  stale: boolean
  state?: string
}

interface EvidenceRecord {
  kind: string
  linkId: string
  basis: string
  sourceUrl?: string
  commit?: { repo: string; sha: string; role: string; verdict: string; url?: string }
  outcome?: string
}

interface Evidence {
  id: string
  record: EvidenceRecord
  at: string
  actor: string
}

interface ScopeCheck {
  linkId: string
  state: "PENDING" | "PASSED" | "FAILED" | "UNKNOWN"
  eligible: number
  required: number
  limit?: number
  reason?: string
  checkedAt?: string
  verifiedAt?: string
  runUrls?: string[]
  firstRecovered?: Run
}

interface Investigation {
  id: string
  state: string
  url: string
  result?: string
}

export interface Incident {
  summary: Summary
  links: Link[]
  issues?: IssueLink[]
  evidence?: Evidence[]
  investigations?: Investigation[]
  checks?: ScopeCheck[]
  impact?: { tests: number; branches: number; environments: number }
  allowedActions?: string[]
  actionHints?: { action: string; reason: string }[]
  proposedResolution?: Resolution
}

export interface Activity {
  id: string
  at: string
  actor: string
  action: string
  reason?: string
  details?: Record<string, string>
}

export interface Marker {
  seriesIndex: number
  run: Run
  key: string
  status: IncidentStatus
  health: Health
  role: LinkRole
  markerKind: "OBSERVATION" | "CONTEXT" | "RECOVERY"
  severity?: Severity
  resolution?: Resolution
}

export interface Candidate {
  incident: Summary
  basis: string[]
  differences: string[]
}

export interface Receipt {
  observationId: string
  signalId: string
}

/** The point of a chart, as POST /api/incidents/observe and /point take it; IJ Perf reads its values itself. */
export interface ChartPoint {
  db: string
  table: string
  project: string
  metric: string
  branch: string
  machine: string
  mode: string
  buildId: number
  previousBuildId?: number
  chartUrl: string
}

/** A marker of Detective on a chart line, located by project and metric (POST /api/incidents/markers). */
export interface ChartMarker {
  project: string
  metric: string
  buildId: string
  buildNumber?: string
  observedAt: string
  key: string
  status: IncidentStatus
  health: Health
  role: LinkRole
  markerKind: Marker["markerKind"]
  severity?: Severity
  resolution?: Resolution
}

/** A refusal of the incidents API: the contract's Error with its HTTP status. */
export class IncidentApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly failedGuards: string[] = [],
    readonly existingIncident?: string,
    readonly currentVersion?: number
  ) {
    super(message)
    this.name = "IncidentApiError"
  }

  /** What to tell a person: the guards that failed, or the message. */
  describe(): string {
    if (this.failedGuards.length > 0) {
      return this.failedGuards.map((guard) => GUARD_LABELS[guard] ?? guard.replaceAll("_", " ")).join("; ")
    }
    if (this.existingIncident) {
      return `${this.message} (${this.existingIncident})`
    }
    return this.message
  }
}

const GUARD_LABELS: Record<string, string> = {
  has_evidence: "Recorded evidence keeps the incident: close it instead",
  has_issues: "A linked issue keeps the incident: close it instead",
  has_investigations: "An investigation keeps the incident: close it instead",
  status_not_verifying: "Request verification first",
  checks_not_passed: "The recovery checks have not passed yet",
  owner_team_missing: "Set the owner team first",
  review_at_not_in_future: "The review date must be in the future",
  risk_acceptance_not_permitted: "You may not accept a risk",
  unknown_evidence: "Unknown evidence",
  incident_resolved: "The incident is resolved",
  primary_link: "The primary signal cannot be detached",
  signal_kind_mismatch: "The signal is of another kind",
}

/** A version of an incident with its ETag, the If-Match of the next write. */
export interface Versioned<T> {
  value: T
  etag: string
}

type Fetch = typeof fetch

export class IncidentsClient {
  constructor(
    private readonly baseUrl: string = ServerWithCompressConfigurator.DEFAULT_SERVER_URL,
    private readonly fetchImpl: Fetch = (input, init) => fetch(input, init),
    private readonly newKey: () => string = () => crypto.randomUUID()
  ) {}

  list(params: { queue?: Queue; q?: string; status?: IncidentStatus; cursor?: string } = {}): Promise<{ items: Summary[]; nextCursor?: string }> {
    const query = new URLSearchParams()
    for (const [name, value] of Object.entries(params)) {
      if (value) query.set(name, value)
    }
    const suffix = query.size > 0 ? `?${query.toString()}` : ""
    return this.read(`/api/v1/incidents${suffix}`)
  }

  async get(key: string): Promise<Versioned<Incident>> {
    const response = await this.send("GET", `/api/v1/incidents/${encodeURIComponent(key)}`)
    return { value: (await response.json()) as Incident, etag: response.headers.get("ETag") ?? "" }
  }

  history(key: string, cursor?: string): Promise<{ items: Activity[]; nextCursor?: string }> {
    const suffix = cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""
    return this.read(`/api/v1/incidents/${encodeURIComponent(key)}/history${suffix}`)
  }

  markers(series: Series[], fromTime: string, toTime: string): Promise<{ items: Marker[] }> {
    return this.post(`/api/v1/incidents/markers`, { series, fromTime, toTime })
  }

  candidates(signal: PerfSignal): Promise<{ items: Candidate[] }> {
    return this.post(`/api/v1/incidents/candidates`, signal)
  }

  /** Registers the point as a MANUAL observation; its signal can open or join an incident. */
  observe(point: ChartPoint): Promise<Receipt> {
    return this.post(`/api/incidents/observe`, point)
  }

  /** The incident markers of a chart's lines; IJ Perf resolves their series. */
  chartMarkers(request: { db: string; table: string; projects: string[]; metrics: string[]; days: number }): Promise<{ items: ChartMarker[] }> {
    return this.post(`/api/incidents/markers`, request)
  }

  /** The observation of the point without storing it: its series as Detective names it. */
  point(point: ChartPoint): Promise<Observation> {
    return this.post(`/api/incidents/point`, point)
  }

  async create(body: { title: string; kind: "PERF_REGRESSION"; primary: PerfSignal; severity?: Severity; ownerTeam?: string }): Promise<Versioned<Incident>> {
    const response = await this.send("POST", `/api/v1/incidents`, body)
    return { value: (await response.json()) as Incident, etag: response.headers.get("ETag") ?? "" }
  }

  /** Deletes an incident opened by mistake: its points are free again, its history stays in Detective. */
  async deleteIncident(key: string, reason: string, etag: string): Promise<void> {
    await this.send("POST", `/api/v1/incidents/${encodeURIComponent(key)}/delete`, { reason }, etag)
  }

  /** A write on an incident at the version of etag: path is the operation under the incident, "" for an edit. */
  async write(key: string, path: string, body: unknown, etag: string): Promise<Versioned<Incident>> {
    const method = path === "" ? "PATCH" : "POST"
    const response = await this.send(method, `/api/v1/incidents/${encodeURIComponent(key)}${path}`, body, etag)
    return { value: (await response.json()) as Incident, etag: response.headers.get("ETag") ?? "" }
  }

  private async read<T>(path: string): Promise<T> {
    const response = await this.send("GET", path)
    return (await response.json()) as T
  }

  private async post<T>(path: string, body: unknown): Promise<T> {
    const response = await this.send("POST", path, body)
    return (await response.json()) as T
  }

  private async send(method: string, path: string, body?: unknown, etag?: string): Promise<Response> {
    const headers: Record<string, string> = {}
    if (body !== undefined) headers["Content-Type"] = "application/json"
    if (method !== "GET") headers["Idempotency-Key"] = this.newKey()
    if (etag) headers["If-Match"] = etag
    const response = await this.fetchImpl(`${this.baseUrl}${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    })
    if (!response.ok) {
      throw await toError(response)
    }
    return response
  }
}

async function toError(response: Response): Promise<IncidentApiError> {
  const text = await response.text()
  try {
    const error = JSON.parse(text) as { code?: string; message?: string; failedGuards?: string[]; existingIncident?: string; currentVersion?: number }
    return new IncidentApiError(
      response.status,
      error.code ?? "error",
      error.message ?? response.statusText,
      error.failedGuards ?? [],
      error.existingIncident,
      error.currentVersion
    )
  } catch {
    return new IncidentApiError(response.status, "error", text || response.statusText)
  }
}

/** A reason of Detective's matching without the internal link ids it names, e.g. "(link-3)". */
export function plainBasis(text: string): string {
  return text.replaceAll(/\s*\(link-\d+\)/g, "").trim()
}

export function errorText(error: unknown): string {
  if (error instanceof IncidentApiError) return error.describe()
  return error instanceof Error ? error.message : String(error)
}

export const STATUS_LABELS: Record<IncidentStatus, string> = {
  NEW: "New",
  ACTIVE: "Active",
  VERIFYING: "Verifying",
  RESOLVED: "Resolved",
}

export const SEVERITY_LABELS: Record<Severity, string> = {
  UNRATED: "Unrated",
  S1: "S1 · Critical",
  S2: "S2 · High",
  S3: "S3 · Moderate",
  S4: "S4 · Low",
}

export const RESOLUTION_LABELS: Record<Resolution, string> = {
  FIXED: "Fixed",
  RECOVERED: "Recovered",
  OBSOLETE: "Obsolete",
  NOT_A_DEFECT: "Not a defect",
  DUPLICATE: "Duplicate",
  ACCEPTED_RISK: "Accepted risk",
}

export const HEALTH_LABELS: Record<Health, string> = {
  FAILING: "Failing",
  INTERMITTENT: "Intermittent",
  QUIET: "Quiet",
  RECOVERED: "Recovered",
  GONE: "Gone",
  UNKNOWN: "Unknown",
}

export const QUEUE_LABELS: Record<Queue, string> = {
  OPEN: "All open",
  MINE: "Mine",
  TEAM: "My team",
  UNASSIGNED: "Unassigned",
  ATTENTION: "Needs attention",
  VERIFYING: "Verify fix",
  RESOLVED: "Resolved",
}

/** Tailwind classes of a status badge; the label always carries the meaning, the color only adds to it. */
export function statusClass(summary: Pick<Summary, "status" | "health">): string {
  if (summary.status === "RESOLVED") return "bg-gray-100 text-gray-700 dark:bg-gray-800 dark:text-gray-300"
  if (summary.status === "VERIFYING") return "bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200"
  return summary.health === "RECOVERED" ? "bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-200" : "bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200"
}

/**
 * The change of an observation: after − before, and 100 × (after − before) / before for a positive base. Without a
 * usable base only the absolute change; without a before value nothing.
 */
export function formatDelta(before: number | undefined, after: number, unit: string): string | null {
  if (before === undefined) return null
  const delta = after - before
  const sign = delta > 0 ? "+" : ""
  const absolute = `${sign}${formatValue(delta, unit)}`
  if (before <= 0) return absolute
  return `${absolute} (${sign}${((100 * delta) / before).toFixed(1)}%)`
}

export function formatValue(value: number, unit: string): string {
  const rounded = Math.abs(value) >= 100 ? Math.round(value).toString() : value.toFixed(1).replace(/\.0$/, "")
  return unit ? `${rounded} ${unit}` : rounded
}

/** The pages of IJ Perf. */
export const incidentLink = (key: string) => `/incidents/${encodeURIComponent(key)}`
export const INCIDENTS_ROUTE = "/incidents"
