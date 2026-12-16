import type { Health, IncidentStatus, Marker, Resolution, Severity } from "./incidentsApi"

export interface MarkerRow {
  key: string
  status: IncidentStatus
  health: Health
  severity?: Severity
  resolution?: Resolution
  note: string
}

const ROLE_LABELS: Record<Marker["role"], string> = {
  PRIMARY: "Primary",
  AFFECTED: "Affected",
  SUPPORTING: "Supporting",
  CONTROL: "Control",
}

/**
 * One row per incident marked at the point's build: where the incident saw its shift (as which role) or where its
 * recovery check passed. Markers of other runs of the series do not belong to the point; the same note of two
 * signals on one run shows once.
 */
export function markerRows(markers: Marker[], buildId: number | undefined): MarkerRow[] {
  if (buildId == undefined) return []
  const byKey = new Map<string, Marker[]>()
  for (const marker of markers.filter((m) => m.run.buildId === String(buildId))) {
    byKey.set(marker.key, [...(byKey.get(marker.key) ?? []), marker])
  }
  return [...byKey.values()].map((group) => {
    const first = group[0]
    const notes = new Set(group.map((marker) => (marker.markerKind === "RECOVERY" ? "Recovered here" : `${ROLE_LABELS[marker.role]} shift here`)))
    return { key: first.key, status: first.status, health: first.health, severity: first.severity, resolution: first.resolution, note: [...notes].join(", ") }
  })
}
