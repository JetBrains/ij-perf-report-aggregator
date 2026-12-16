import { describe, expect, it } from "vitest"
import { DBType, InfoData } from "../../src/components/common/sideBar/InfoSidebar"
import { AccidentsConfigurator, rangeDays } from "../../src/configurators/accidents/AccidentsConfigurator"
import { activityText, actorName, investigationRow, shortTime } from "../../src/components/incidents/activityText"
import { chartPointOf } from "../../src/components/incidents/chartPoint"
import { actionRequest, emptyForm, nextStep, offeredActions, removalPlan } from "../../src/components/incidents/incidentActions"
import { formatDelta, Incident, IncidentApiError, IncidentsClient, Marker, plainBasis } from "../../src/components/incidents/incidentsApi"
import { markerRows } from "../../src/components/incidents/markerRows"

interface Call {
  url: string
  init: RequestInit
}

function clientAnswering(status: number, body: unknown, etag = `"4"`): { client: IncidentsClient; calls: Call[] } {
  const calls: Call[] = []
  const fetchImpl = (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: url as string, init: init ?? {} })
    return Promise.resolve(Response.json(body, { status, headers: { ETag: etag } }))
  }
  return { client: new IncidentsClient("http://ijperf", fetchImpl, () => "key-1"), calls }
}

function incident(overrides: Partial<Incident> = {}): Incident {
  return {
    summary: {
      key: "QI-1",
      title: "Open slowed",
      kind: "PERF_REGRESSION",
      status: "ACTIVE",
      health: "FAILING",
      severity: "UNRATED",
      version: 4,
      url: "http://detective/incidents/1",
    },
    links: [{ linkId: "link-1", role: "PRIMARY", signal: { type: "PERF_POINT", signalId: "p1" } }],
    allowedActions: ["RESOLVE", "TAKE", "LINK_SIGNAL"],
    ...overrides,
  }
}

describe("incidents client", () => {
  it("sends a write with its version and a fresh idempotency key", async () => {
    const { client, calls } = clientAnswering(200, incident())
    const result = await client.write("QI-1", "/transitions", { to: "VERIFYING", reason: "Fix merged" }, `"3"`)

    expect(result.etag).toBe(`"4"`)
    expect(calls[0].url).toBe("http://ijperf/api/v1/incidents/QI-1/transitions")
    expect(calls[0].init.method).toBe("POST")
    expect(calls[0].init.headers).toStrictEqual({ "Content-Type": "application/json", "Idempotency-Key": "key-1", "If-Match": `"3"` })
  })

  it("edits with PATCH and reads without a key", async () => {
    const { client, calls } = clientAnswering(200, incident())
    await client.write("QI-1", "", { title: "x", reason: "y" }, `"3"`)
    await client.get("QI-1")
    expect(calls[0].init.method).toBe("PATCH")
    expect(calls[1].init.headers).toStrictEqual({})
  })

  it("turns a refusal into the guards a person can act on", async () => {
    const { client } = clientAnswering(422, { code: "rule_violation", message: "guards", failedGuards: ["checks_not_passed", "new_guard"] })
    const error = await client.write("QI-1", "/transitions", {}, `"3"`).catch((e: unknown) => e)
    expect(error).toBeInstanceOf(IncidentApiError)
    expect((error as IncidentApiError).describe()).toBe("The recovery checks have not passed yet; new guard")
  })

  it("lists a queue with its search", async () => {
    const { client, calls } = clientAnswering(200, { items: [] })
    await client.list({ queue: "VERIFYING", q: "1234" })
    expect(calls[0].url).toBe("http://ijperf/api/v1/incidents?queue=VERIFYING&q=1234")
  })
})

describe("the reasons of a candidate", () => {
  it("drop the internal link ids", () => {
    expect(plainBasis("Same series and an overlapping shift window (link-3)")).toBe("Same series and an overlapping shift window")
  })
})

describe("the change of an observation", () => {
  it("shows the absolute and the relative change for a positive base", () => {
    expect(formatDelta(12000, 14400, "ms")).toBe("+2400 ms (+20.0%)")
    expect(formatDelta(200, 190, "ms")).toBe("-10 ms (-5.0%)")
  })

  it("shows only the absolute change without a positive base, and nothing without a base", () => {
    expect(formatDelta(0, 5, "")).toBe("+5")
    expect(formatDelta(undefined, 5, "ms")).toBeNull()
  })
})

const marker = (key: string, buildId: string, kind: Marker["markerKind"] = "OBSERVATION"): Marker => ({
  seriesIndex: 0,
  key,
  status: "ACTIVE",
  health: "FAILING",
  role: "PRIMARY",
  markerKind: kind,
  run: { ci: "teamcity", buildId, runKey: buildId, observedAt: "2026-12-07T10:00:00Z" },
})

describe("incident rows of the markers of a series", () => {
  it("lists only the incidents marked at the point, one note per kind", () => {
    const rows = markerRows([marker("QI-1", "10"), marker("QI-2", "13"), marker("QI-2", "13"), marker("QI-3", "13", "RECOVERY")], 13)
    expect(rows.map((row) => row.key)).toStrictEqual(["QI-2", "QI-3"])
    expect(rows[0].note).toBe("Primary shift here")
    expect(rows[1].note).toBe("Recovered here")
    expect(markerRows([marker("QI-1", "10")], 13)).toStrictEqual([])
  })
})

describe("the chart point of the sidebar", () => {
  const data = {
    series: [{ metricName: "openProject", value: "130 ms", label: "p", color: "red", rawValue: 130 }],
    projectName: "petclinic",
    branch: "master",
    machineName: "intellij-linux-performance-aws-i-0abc",
    mode: "",
    buildId: 13,
    buildIdPrevious: 12,
  } as unknown as InfoData

  it("names the series, the build and the build before it", () => {
    expect(chartPointOf(data, "perfintDev", "idea", "http://x/")).toStrictEqual({
      db: "perfintDev",
      table: "idea",
      project: "petclinic",
      metric: "openProject",
      branch: "master",
      machine: "intellij-linux-performance-aws-i-0abc",
      mode: "",
      buildId: 13,
      previousBuildId: 12,
      chartUrl: "http://x/",
    })
  })

  it("has no point for several series or without a table", () => {
    expect(chartPointOf({ ...data, series: [...data.series, ...data.series] }, "perfintDev", "idea", "http://x/")).toBeNull()
    expect(chartPointOf(data, undefined, undefined, "http://x/")).toBeNull()
  })
})

describe("incident actions", () => {
  it("offers the allowed actions it knows: a few in the toolbar, the rest under More", () => {
    expect(offeredActions(incident({ allowedActions: ["RESOLVE", "TAKE", "RECORD_EVIDENCE", "LINK_SIGNAL"] }))).toStrictEqual({
      toolbar: ["CAUSE", "FIX", "RESOLVE"],
      more: ["TAKE", "NOTE"],
    })
  })

  it("names the next step with the action that does it", () => {
    const withHint = incident({ allowedActions: ["EDIT"], actionHints: [{ action: "EDIT", reason: "No owner team" }] })
    expect(nextStep(withHint)).toStrictEqual({ reason: "No owner team", action: "EDIT", label: "Set owner team" })
    expect(nextStep(incident({ allowedActions: [], actionHints: [{ action: "EDIT", reason: "No owner team" }] }))).toStrictEqual({ reason: "No owner team" })
  })

  it("resolves as fixed with the last fix", () => {
    const withFix = incident({
      evidence: [
        {
          id: "ev-1",
          at: "",
          actor: "a",
          record: { kind: "COMMIT", linkId: "link-1", basis: "b", commit: { repo: "ultimate", sha: "a".repeat(40), role: "FIX", verdict: "SUSPECTED" } },
        },
        { id: "ev-2", at: "", actor: "a", record: { kind: "NOTE", linkId: "link-1", basis: "n" } },
      ],
    })
    const form = { ...emptyForm(withFix), resolution: "FIXED" as const, reason: "Recovered" }
    expect(actionRequest("RESOLVE", form, withFix)).toStrictEqual({
      path: "/transitions",
      body: { to: "RESOLVED", resolution: "FIXED", reason: "Recovered", evidenceIds: ["ev-1"] },
    })
    expect(actionRequest("RESOLVE", form, incident())).toStrictEqual({ missing: "Record the fix first" })
  })

  it("records a fix commit on the primary signal and checks the SHA", () => {
    const form = { ...emptyForm(incident()), reason: "The fix merged", sha: "B".repeat(40) }
    expect(actionRequest("FIX", form, incident())).toStrictEqual({
      path: "/evidence",
      body: { kind: "COMMIT", linkId: "link-1", basis: "The fix merged", commit: { repo: "ultimate", sha: "b".repeat(40), role: "FIX", verdict: "SUSPECTED" } },
    })
    expect(actionRequest("FIX", { ...form, sha: "abc" }, incident())).toStrictEqual({ missing: "The full 40-character commit SHA" })
    expect((actionRequest("CAUSE", form, incident()) as { body: { commit: { role: string } } }).body.commit.role).toBe("CAUSE")
  })

  it("edits only what changed, with a reason", () => {
    const form = { ...emptyForm(incident()), severity: "S2" as const, reason: "Startup" }
    expect(actionRequest("EDIT", form, incident())).toStrictEqual({ path: "", body: { severity: "S2", reason: "Startup" } })
    expect(actionRequest("EDIT", { ...emptyForm(incident()), reason: "x" }, incident())).toStrictEqual({ missing: "A change" })
  })
})

class TestAccidents extends AccidentsConfigurator {
  constructor(dbType: DBType) {
    super()
    this.dbType = dbType
  }

  protected getAccidentUrl(): string {
    return ""
  }
}

describe("incident markers on chart points", () => {
  const marker = {
    project: "petclinic",
    metric: "openProject",
    buildId: "13",
    buildNumber: "253.101",
    observedAt: "",
    key: "QI-1",
    status: "ACTIVE",
    health: "FAILING",
    role: "PRIMARY",
    markerKind: "OBSERVATION",
  } as const

  it("finds the marker of a point by project, metric and build", () => {
    const accidents = new TestAccidents(DBType.INTELLIJ_DEV)
    accidents.incidentMarkers.value = new Map([["petclinic/openProject_13", [marker]]])
    const point = ["0", "0", "openProject", "0", "0", "13", "petclinic"]
    expect(accidents.getIncidentMarkers(point)).toStrictEqual([marker])
    expect(accidents.getIncidentMarkers(["0", "0", "openProject", "0", "0", "14", "petclinic"])).toStrictEqual([])
    expect(accidents.getIncidentMarkers(null)).toStrictEqual([])
  })

  it("covers a time range in days, at most 400", () => {
    expect(rangeDays("1M", "")).toBe(31)
    expect(rangeDays("all", "")).toBe(400)
  })
})

const linkAt = (linkId: string, role: "PRIMARY" | "AFFECTED", buildId: string) => ({
  linkId,
  role,
  signal: { type: "PERF_POINT" as const, signalId: linkId },
  observation: {
    observationId: linkId,
    source: "MANUAL" as const,
    kind: "REGRESSION" as const,
    boundary: "EXACT" as const,
    after: { value: 1, n: 1 },
    chartUrl: "",
    point: {
      series: {
        instance: "",
        db: "",
        table: "",
        project: "petclinic",
        metric: "openProject",
        branch: "",
        machine: "",
        mode: "",
        buildType: "",
        unit: "ms",
        better: "LOWER" as const,
        statistic: "",
      },
      run: { ci: "teamcity", buildId, runKey: buildId, observedAt: "" },
    },
  },
})

describe("removing a chart point from an incident", () => {
  const point = { project: "petclinic", metric: "openProject", buildId: 13 }

  it("detaches a point that only joined", () => {
    expect(removalPlan(incident({ links: [linkAt("link-1", "PRIMARY", "10"), linkAt("link-2", "AFFECTED", "13")] }), point)).toStrictEqual({ kind: "detach", linkIds: ["link-2"] })
  })

  it("deletes the incident the point opened when Detective allows it, else closes it", () => {
    expect(removalPlan(incident({ links: [linkAt("link-1", "PRIMARY", "13")], allowedActions: ["DELETE"] }), point)).toStrictEqual({ kind: "delete" })
    expect(removalPlan(incident({ links: [linkAt("link-1", "PRIMARY", "13")], allowedActions: ["RESOLVE"] }), point)).toStrictEqual({ kind: "close" })
    expect(removalPlan(incident({ links: [linkAt("link-1", "PRIMARY", "10")] }), point)).toStrictEqual({ kind: "none" })
  })

  it("needs a reason to delete", () => {
    expect(actionRequest("DELETE", emptyForm(incident()), incident())).toStrictEqual({ missing: "Why the incident should go" })
    expect(actionRequest("DELETE", { ...emptyForm(incident()), reason: "Noise" }, incident())).toStrictEqual({ path: "/delete", body: { reason: "Noise" } })
  })
})

function entry(action: string, details: Record<string, string> = {}) {
  return { id: "a", at: "2026-12-16T10:00:00Z", actor: "alice@example.com", action, details }
}

describe("the history of an incident in words", () => {
  const withPoint = incident({ links: [linkAt("link-2", "AFFECTED", "13")], investigations: [{ id: "inv-1", state: "DONE", url: "https://ijperf/analyses?analysis=1" }] })

  it("names the points, the services and the outcomes", () => {
    expect(activityText(entry("SIGNAL_LINKED", { linkId: "link-2", role: "AFFECTED" }), withPoint)).toBe("added petclinic · openProject (build 13) (affected)")
    expect(activityText(entry("SIGNAL_DETACHED", { linkId: "link-9" }), withPoint)).toBe("removed a point")
    expect(activityText(entry("ASSIGNMENT_TAKE"), withPoint)).toBe("took the incident")
    expect(activityText(entry("INVESTIGATION_UPDATED", { investigationId: "inv-1", to: "DONE" }), withPoint)).toBe("LLM analysis finished")
    expect(activityText(entry("RESOLVED", { resolution: "FIXED" }), withPoint)).toBe("resolved it as fixed")
  })

  it("names services and people", () => {
    expect(actorName("ijperf")).toBe("IJ Perf")
    expect(actorName("alice@example.com")).toBe("alice")
  })

  it("tells what an investigation is and how it stands", () => {
    expect(investigationRow({ id: "inv-1", state: "DONE", url: "https://ijperf/analyses?analysis=1" })).toMatchObject({ kind: "LLM analysis", state: "Done" })
    expect(investigationRow({ id: "inv-2", state: "LINKED", url: "https://detective/investigations/7" })).toMatchObject({ kind: "Detective investigation", state: "Linked" })
  })

  it("shortens the time of today's entries", () => {
    expect(shortTime("2026-12-16T10:05:00", new Date("2026-12-16T12:00:00"))).toBe("10:05")
    expect(shortTime("2026-12-14T10:05:00", new Date("2026-12-16T12:00:00"))).toBe("14 Dec, 10:05")
  })
})
