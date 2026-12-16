import type { Health, IncidentStatus, Marker, Resolution, Severity } from "./incidentsApi"

/** How far back the sidebar looks for the incidents of a series. */
export const WINDOW_DAYS = 90

export interface MarkerRow {
  key: string
  status: IncidentStatus
  health: Health
  severity?: Severity
  resolution?: Resolution
  note: string
}

const ROLE_LABELS: Record<Marker["role"], string> = {
  PRIMARY: "primary",
  AFFECTED: "affected",
  SUPPORTING: "supporting",
  CONTROL: "control",
}

/**
 * One row per incident of the markers of a series, the incidents marked at buildId first. The note says what the
 * incident saw on this series: the shift, as which role, and where it recovered.
 */
export function markerRows(markers: Marker[], buildId: number | undefined): MarkerRow[] {
  const byKey = new Map<string, Marker[]>()
  for (const marker of markers) {
    byKey.set(marker.key, [...(byKey.get(marker.key) ?? []), marker])
  }
  const here = (marker: Marker) => buildId != undefined && marker.run.buildId === String(buildId)
  const rows = [...byKey.values()].map((group) => {
    const first = group[0]
    const notes = group.map((marker) => {
      const where = here(marker) ? "at this point" : `on ${marker.run.observedAt.slice(0, 10)} (build ${marker.run.buildId})`
      return marker.markerKind === "RECOVERY" ? `recovered ${where}` : `${ROLE_LABELS[marker.role]} shift ${where}`
    })
    return {
      row: { key: first.key, status: first.status, health: first.health, severity: first.severity, resolution: first.resolution, note: capitalize(notes.join(", ")) },
      atPoint: group.some((marker) => here(marker)),
    }
  })
  return rows.toSorted((a, b) => Number(b.atPoint) - Number(a.atPoint)).map(({ row }) => row)
}

function capitalize(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1)
}
