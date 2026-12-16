import type { Incident, Resolution, Severity } from "./incidentsApi"

/**
 * The actions of an incident card. Most are the incident's allowedActions by name; the contract's RECORD_EVIDENCE is
 * three: a suspected cause, the fix, and a note.
 */
export type IncidentAction = "TAKE" | "ASSIGN" | "EDIT" | "LINK_ISSUE" | "CAUSE" | "FIX" | "NOTE" | "REQUEST_VERIFICATION" | "RESOLVE" | "REOPEN" | "INVESTIGATE" | "DELETE"

export const ACTION_LABELS: Record<IncidentAction, string> = {
  TAKE: "Take it",
  ASSIGN: "Assign",
  EDIT: "Edit",
  LINK_ISSUE: "Link issue",
  CAUSE: "Add suspected cause",
  FIX: "Record fix",
  NOTE: "Add note",
  REQUEST_VERIFICATION: "Request verification",
  RESOLVE: "Resolve",
  REOPEN: "Reopen",
  INVESTIGATE: "Investigate in Detective",
  DELETE: "Delete incident",
}

function contractAction(action: IncidentAction): string {
  return action === "CAUSE" || action === "FIX" || action === "NOTE" ? "RECORD_EVIDENCE" : action
}

/**
 * The actions of the card the incident allows: a few in the toolbar, the rest under "More". Verification is in the
 * toolbar once a fix is recorded, as it is the next step then.
 */
export function offeredActions(incident: Incident): { toolbar: IncidentAction[]; more: IncidentAction[] } {
  const allowed = new Set(incident.allowedActions)
  const can = (action: IncidentAction) => allowed.has(contractAction(action))
  const verifyNext = fixEvidenceId(incident) != undefined && incident.summary.status !== "VERIFYING"
  const toolbar = (["CAUSE", "FIX", "LINK_ISSUE", ...(verifyNext ? (["REQUEST_VERIFICATION"] as const) : []), "RESOLVE", "REOPEN"] as IncidentAction[]).filter((action) =>
    can(action)
  )
  const more = (["TAKE", "ASSIGN", "EDIT", "NOTE", "INVESTIGATE", "REQUEST_VERIFICATION", "DELETE"] as IncidentAction[]).filter(
    (action) => can(action) && !toolbar.includes(action)
  )
  return { toolbar, more }
}

/** The next step of an incident: Detective's first hint with the action that does it, when the card has that action. */
export function nextStep(incident: Incident): { reason: string; action?: IncidentAction; label?: string } | null {
  const hint = incident.actionHints?.[0]
  const reason = hint?.reason ?? incident.summary.nextAction
  if (reason == undefined) return null
  const action = hint == undefined ? undefined : uiAction(hint.action)
  if (action == undefined || !new Set(incident.allowedActions).has(contractAction(action))) return { reason }
  return { reason, action, label: stepLabel(action, reason) }
}

function uiAction(name: string): IncidentAction | undefined {
  if (name === "RECORD_EVIDENCE") return "FIX"
  return name in ACTION_LABELS ? (name as IncidentAction) : undefined
}

function stepLabel(action: IncidentAction, reason: string): string {
  if (action === "EDIT" && /owner/i.test(reason)) return "Set owner team"
  if (action === "EDIT" && /severity/i.test(reason)) return "Rate severity"
  return ACTION_LABELS[action]
}

/** What a person filled in for an action; each action reads its own fields. */
export interface ActionForm {
  reason: string
  userId: string
  title: string
  severity: Severity
  ownerTeam: string
  issueKey: string
  issueRole: "PRIMARY" | "RELATED"
  evidenceKind: "FIX" | "REVERT" | "CAUSE" | "NOTE"
  sha: string
  repo: string
  sourceUrl: string
  resolution: Resolution
  duplicateOf: string
  reviewAt: string
}

export function emptyForm(incident: Incident): ActionForm {
  return {
    reason: "",
    userId: "",
    title: incident.summary.title,
    severity: incident.summary.severity,
    ownerTeam: incident.summary.ownerTeam ?? "",
    issueKey: "",
    issueRole: "PRIMARY",
    evidenceKind: "FIX",
    sha: "",
    repo: "ultimate",
    sourceUrl: "",
    resolution: incident.proposedResolution ?? "FIXED",
    duplicateOf: "",
    reviewAt: "",
  }
}

/** The fix or revert recorded last, the evidence of a verification and of a FIXED resolution. */
function fixEvidenceId(incident: Incident): string | undefined {
  return incident.evidence?.findLast((e) => e.record.commit?.role === "FIX" || e.record.commit?.role === "REVERT")?.id
}

function primaryLinkId(incident: Incident): string {
  return (incident.links.find((link) => link.role === "PRIMARY") ?? incident.links[0]).linkId
}

/** The request of an action: the path under the incident ("" is the edit) and its body, or the reason it is incomplete. */
export function actionRequest(action: IncidentAction, form: ActionForm, incident: Incident): { path: string; body: unknown } | { missing: string } {
  const reason = form.reason.trim()
  const withReason = reason ? { reason } : {}
  switch (action) {
    case "TAKE":
      return { path: "/assignment", body: { action: "TAKE", ...withReason } }
    case "ASSIGN":
      if (form.userId.trim() === "") return { missing: "Whom to assign" }
      return { path: "/assignment", body: { action: "ASSIGN", userId: form.userId.trim(), ...withReason } }
    case "EDIT": {
      if (reason === "") return { missing: "A reason for the change" }
      const changes: Record<string, string> = {}
      if (form.title.trim() && form.title.trim() !== incident.summary.title) changes["title"] = form.title.trim()
      if (form.severity !== incident.summary.severity) changes["severity"] = form.severity
      if (form.ownerTeam.trim() && form.ownerTeam.trim() !== incident.summary.ownerTeam) changes["ownerTeam"] = form.ownerTeam.trim()
      if (Object.keys(changes).length === 0) return { missing: "A change" }
      return { path: "", body: { ...changes, reason } }
    }
    case "LINK_ISSUE":
      if (!/^[A-Z][A-Z0-9_]*-[1-9][0-9]*$/.test(form.issueKey.trim())) return { missing: "An issue key like IJPL-123" }
      return { path: "/issues", body: { issueKey: form.issueKey.trim(), role: form.issueRole, ...withReason } }
    case "CAUSE":
      return evidenceRequest({ ...form, evidenceKind: "CAUSE" }, incident)
    case "FIX":
      return evidenceRequest({ ...form, evidenceKind: form.evidenceKind === "REVERT" ? "REVERT" : "FIX" }, incident)
    case "NOTE":
      return evidenceRequest({ ...form, evidenceKind: "NOTE" }, incident)
    case "REQUEST_VERIFICATION": {
      if (reason === "") return { missing: "A reason" }
      const fix = fixEvidenceId(incident)
      return { path: "/transitions", body: { to: "VERIFYING", reason, ...(fix ? { fixEvidenceId: fix } : {}) } }
    }
    case "RESOLVE":
      return resolveRequest(form, incident)
    case "REOPEN":
      if (reason === "") return { missing: "A reason" }
      return { path: "/transitions", body: { to: "ACTIVE", reason } }
    case "INVESTIGATE":
      return { path: "/investigations", body: { operation: "INVESTIGATE", linkId: primaryLinkId(incident) } }
    case "DELETE":
      if (reason === "") return { missing: "Why the incident should go" }
      return { path: "/delete", body: { reason } }
    default:
      return { missing: `Unknown action ${String(action)}` }
  }
}

function evidenceRequest(form: ActionForm, incident: Incident): { path: string; body: unknown } | { missing: string } {
  const basis = form.reason.trim()
  if (basis === "") return { missing: form.evidenceKind === "CAUSE" ? "Why the commit is suspected" : form.evidenceKind === "NOTE" ? "The note" : "What the fix does" }
  const sourceUrl = form.sourceUrl.trim() ? { sourceUrl: form.sourceUrl.trim() } : {}
  const linkId = primaryLinkId(incident)
  if (form.evidenceKind === "NOTE") {
    return { path: "/evidence", body: { kind: "NOTE", linkId, basis, ...sourceUrl } }
  }
  const sha = form.sha.trim().toLowerCase()
  if (!/^[0-9a-f]{40}$/.test(sha)) return { missing: "The full 40-character commit SHA" }
  return {
    path: "/evidence",
    body: { kind: "COMMIT", linkId, basis, ...sourceUrl, commit: { repo: form.repo.trim() || "ultimate", sha, role: form.evidenceKind, verdict: "SUSPECTED" } },
  }
}

function resolveRequest(form: ActionForm, incident: Incident): { path: string; body: unknown } | { missing: string } {
  const reason = form.reason.trim()
  if (reason === "") return { missing: "A reason" }
  const body: Record<string, unknown> = { to: "RESOLVED", resolution: form.resolution, reason }
  if (form.resolution === "FIXED") {
    const fix = fixEvidenceId(incident)
    if (fix == undefined) return { missing: "Record the fix first" }
    body["evidenceIds"] = [fix]
  }
  if (form.resolution === "OBSOLETE") {
    const last = incident.evidence?.at(-1)?.id
    if (last == undefined) return { missing: "Record the evidence of the retirement first" }
    body["evidenceIds"] = [last]
  }
  if (form.resolution === "DUPLICATE") {
    if (!/^QI-[1-9][0-9]*$/.test(form.duplicateOf.trim())) return { missing: "The canonical incident, like QI-3" }
    body["duplicateOf"] = form.duplicateOf.trim()
  }
  if (form.resolution === "ACCEPTED_RISK") {
    if (form.reviewAt === "") return { missing: "A review date" }
    body["reviewAt"] = new Date(form.reviewAt).toISOString()
  }
  return { path: "/transitions", body }
}

/** What removing a chart point from an incident does: detach the point's links, delete the incident it opened, or nothing. */
export type RemovalPlan = { kind: "detach"; linkIds: string[] } | { kind: "delete" } | { kind: "close" } | { kind: "none" }

/**
 * The removal of the point (project, metric, build) from the incident. A point that only joined is detached; the point
 * an incident was opened from takes the incident with it, so it is deleted when Detective allows it and closed otherwise.
 */
export function removalPlan(incident: Incident, point: { project: string; metric: string; buildId: number }): RemovalPlan {
  const ofPoint = incident.links.filter((link) => {
    const o = link.observation
    return o != undefined && o.point.run.buildId === String(point.buildId) && o.point.series.project === point.project && o.point.series.metric === point.metric
  })
  if (ofPoint.length === 0) return { kind: "none" }
  const detachable = ofPoint.filter((link) => link.role !== "PRIMARY")
  if (detachable.length === ofPoint.length) return { kind: "detach", linkIds: detachable.map((link) => link.linkId) }
  return incident.allowedActions?.includes("DELETE") ? { kind: "delete" } : { kind: "close" }
}
