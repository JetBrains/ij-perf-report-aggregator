import { Activity, Incident, RESOLUTION_LABELS, Resolution } from "./incidentsApi"

const SERVICE_ACTORS: Record<string, string> = {
  "detective-recovery": "Detective",
  ijperf: "IJ Perf",
  "youtrack-sync": "YouTrack",
}

/** Who did it: a service by its name, a person by the name part of the email. */
export function actorName(actor: string): string {
  return SERVICE_ACTORS[actor] ?? actor.replace(/@.*$/, "")
}

const STATE_WORDS: Record<string, string> = {
  RESERVED: "requested",
  RUNNING: "started",
  DONE: "finished",
  FAILED: "failed",
  LINKED: "linked to Detective's investigation",
}

/** The point of a link, "project · metric (build N)", when the incident still has the link. */
function pointOf(incident: Incident, linkId: string | undefined): string | null {
  const o = incident.links.find((link) => link.linkId === linkId)?.observation
  return o == undefined ? null : `${o.point.series.project} · ${o.point.series.metric} (build ${o.point.run.buildId})`
}

function investigationKind(incident: Incident, investigationId: string | undefined): string {
  const investigation = incident.investigations?.find((i) => i.id === investigationId)
  return investigation == undefined ? "investigation" : investigationRow(investigation).kind
}

/** One history entry in words: what happened, without the API's codes and ids. */
export function activityText(activity: Activity, incident: Incident): string {
  const d = (activity.details ?? {}) as Record<string, string | string[] | undefined>
  const text = (key: string) => (typeof d[key] === "string" ? d[key] : undefined)
  const point = pointOf(incident, text("linkId"))
  const role = text("role")?.toLowerCase()
  switch (activity.action) {
    case "CREATED":
      return point ? `opened the incident from ${point}` : "opened the incident"
    case "SIGNAL_LINKED":
      return `added ${point ?? "a point"}${role ? ` (${role})` : ""}`
    case "SIGNAL_DETACHED":
      return `removed ${point ?? "a point"}`
    case "ASSIGNMENT_TAKE":
      return "took the incident"
    case "ASSIGNMENT_ASSIGN":
      return `assigned it to ${actorName(text("to") ?? "someone")}`
    case "ASSIGNMENT_HANDOVER":
      return `handed it over to ${actorName(text("to") ?? "someone")}`
    case "ASSIGNMENT_DECLINE":
      return "declined the incident"
    case "EDITED":
      return "edited the incident"
    case "EVIDENCE_RECORDED":
      return text("kind") === "NOTE" ? "added a note" : "recorded a commit"
    case "VERIFICATION_REQUESTED":
      return "requested verification of the fix"
    case "CHECK_PASSED":
      return `recovery check passed${point ? ` for ${point}` : ""}`
    case "CHECK_FAILED":
      return `recovery check failed${point ? ` for ${point}` : ""}`
    case "RESOLVED": {
      const resolution = text("resolution") as Resolution | undefined
      return resolution ? `resolved it as ${RESOLUTION_LABELS[resolution].toLowerCase()}` : "resolved the incident"
    }
    case "REOPENED":
      return "reopened the incident"
    case "INVESTIGATION_RESERVED":
      return text("operation") === "BISECT" ? "asked for a bisect" : "asked for an investigation"
    case "INVESTIGATION_UPDATED":
      return `${investigationKind(incident, text("investigationId"))} ${STATE_WORDS[text("to") ?? ""] ?? (text("to") ?? "updated").toLowerCase()}`
    case "ISSUE_LINKED":
      return `linked ${text("issueKey") ?? "an issue"}`
    case "ISSUE_DETACHED":
      return `unlinked ${text("issueKey") ?? "an issue"}`
    case "ISSUE_UPDATED":
      return `${text("issueKey") ?? "an issue"} changed in YouTrack`
    case "ISSUE_RESOLVED":
      return `${text("issueKey") ?? "the main issue"} is resolved`
    case "DELETED":
      return "deleted the incident"
    default:
      return activity.action.toLowerCase().replaceAll("_", " ")
  }
}

/** A short time of an entry: the time today, else the date and time. */
export function shortTime(iso: string, now: Date = new Date()): string {
  const at = new Date(iso)
  const time = at.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })
  if (at.toDateString() === now.toDateString()) return time
  return `${at.toLocaleDateString("en-GB", { day: "numeric", month: "short" })}, ${time}`
}

/** What an investigation is and how it stands. */
export function investigationRow(investigation: NonNullable<Incident["investigations"]>[number]): { kind: string; state: string; tone: string } {
  const llm = investigation.url.includes("/analyses") || (investigation.result ?? "").includes("LLM analysis")
  const kind = investigation.state === "LINKED" ? "Detective investigation" : llm ? "LLM analysis" : "Investigation"
  const states: Record<string, [string, string]> = {
    RESERVED: ["Requested", "bg-gray-100 text-gray-700 dark:bg-gray-800 dark:text-gray-300"],
    RUNNING: ["Running", "bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200"],
    DONE: ["Done", "bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-200"],
    FAILED: ["Failed", "bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200"],
    LINKED: ["Linked", "bg-gray-100 text-gray-700 dark:bg-gray-800 dark:text-gray-300"],
  }
  const [state, tone] = states[investigation.state] ?? [investigation.state.toLowerCase(), states["RESERVED"][1]]
  return { kind, state, tone }
}
