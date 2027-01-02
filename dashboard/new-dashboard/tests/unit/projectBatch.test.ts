import { afterEach, describe, expect, it, vi } from "vitest"
import { shallowRef } from "vue"
import { DataQuery } from "../../src/components/common/dataQuery"
import { DataQueryExecutor, DataQueryResult } from "../../src/components/common/DataQueryExecutor"
import { batchProjects, splitProjects } from "../../src/components/common/projectBatch"
import { DimensionConfigurator } from "../../src/configurators/DimensionConfigurator"
import { PredefinedMeasureConfigurator } from "../../src/configurators/MeasureConfigurator"
import { TestServerConfigurator } from "../dummy/TestServerConfigurator"

const config = { time: { n: "t", sql: "toUnixTimestamp(generated_time)*1000" }, metric: { n: "measures", subName: "name" } }

function query(project: string) {
  const q = new DataQuery()
  q.db = "perfintDev"
  q.table = "kotlin"
  q.order = "t"
  q.fields = [config.time, "value", config.metric, "project", "tc_build_id"]
  q.addFilter({ f: "branch", v: "master" })
  q.addFilter({ f: "project", v: project })
  q.addFilter({ f: "measures.name", v: ["mean", "deviation"], s: true })
  return q
}

const metrics = ["mean", "deviation"]

function response(rows: (string | number)[][]) {
  if (rows.length === 0) return metrics.map(() => [])
  return metrics.map((metric) => {
    const selected = rows.filter((row) => row[2] === metric)
    return rows[0].map((_, column) => selected.map((row) => row[column]))
  })
}

describe("project batches with split metrics", () => {
  afterEach(() => vi.unstubAllGlobals())

  it("requires explicit opt-in and ignores object key insertion order", () => {
    const a = query("a")
    const b = query("b")
    b.filters?.splice(0, 1, { v: "master", f: "branch" })
    expect(batchProjects([a, b])).toStrictEqual([{ query: a }, { query: b }])
    const [batch] = batchProjects([a, b], config)
    expect(batch.query.filters?.[1]).toStrictEqual({ f: "project", v: ["a", "b"] })
    expect(a.filters?.[1].v).toBe("a")
    expect(b.filters?.[1].v).toBe("b")
  })

  it("matches separate queries for every combination of missing projects and metrics", () => {
    const projects = ["b", "missing", "a"]
    const [batch] = batchProjects(
      projects.map((name) => query(name)),
      config
    )
    // Each bit controls one project/metric pair. Go allocates all columns
    // on the first row for a query, even if a particular split has no rows.
    for (let mask = 0; mask < 64; mask++) {
      const rows = projects
        .flatMap((project, i) => metrics.map((metric, j) => [10, i * j, metric, project, 20 + i]))
        .filter((_, i) => (mask & (1 << i)) !== 0)
        .toReversed()
      const separate = projects.flatMap((project) => response(rows.filter((row) => row[3] === project)))
      expect(splitProjects(batch, response(rows))).toStrictEqual(separate)
    }
  })

  it("keeps incompatible selectors, projections and query modes separate", () => {
    const changes: ((q: DataQuery) => void)[] = [
      (q) => {
        q.db = "other"
      },
      (q) => {
        q.table = "other"
      },
      (q) => {
        q.filters?.splice(0, 1, { f: "branch", v: "release" })
      },
      (q) => {
        q.filters?.splice(2, 1, { f: "measures.name", s: true, v: ["deviation", "mean"] })
      },
      (q) => {
        q.fields = q.fields.toReversed()
      },
    ]
    for (const change of changes) {
      const b = query("b")
      change(b)
      expect(batchProjects([query("a"), b], config)).toHaveLength(2)
    }
    const unsupported: ((q: DataQuery) => void)[] = [
      (q) => {
        q.order = "branch"
      },
      (q) => {
        q.aggregator = "avg"
      },
      (q) => {
        q.dimensions = [config.time]
      },
      (q) => {
        q.flat = true
      },
      (q) => {
        q.fields.splice(3, 1)
      },
      (q) => {
        q.fields.splice(2, 1)
      },
      (q) => {
        q.addField({ n: "rank", sql: "row_number() over ()" })
      },
      (q) => {
        q.addFilter({ f: "project", v: "duplicate" })
      },
      (q) => {
        q.addFilter({ f: "branch", s: true, v: ["a", "b"] })
      },
      (q) => {
        q.filters?.splice(1, 1, { f: "project", o: "like", v: q.filters[1].v })
      },
    ]
    for (const change of unsupported) {
      const queries = [query("a"), query("b")]
      for (const q of queries) change(q)
      expect(batchProjects(queries, config)).toHaveLength(2)
    }
  })

  it("bounds the project list and never coalesces a repeated position", () => {
    const batches = batchProjects(
      Array.from({ length: 41 }, (_, i) => query(String(i))),
      config
    )
    expect(batches.map((b) => b.split?.projects.length)).toStrictEqual([20, 20, undefined])
    const repeated = batchProjects(
      ["a", "b", "a", "c"].map((name) => query(name)),
      config
    )
    expect(repeated.map((b) => b.split?.projects)).toStrictEqual([
      ["a", "b"],
      ["a", "c"],
    ])
  })

  it("rejects absent or ragged columns instead of discarding rows", () => {
    const [batch] = batchProjects([query("a"), query("b")], config)
    const valid = [[10], [0], ["mean"], ["a"], [21]]
    const empty = valid.map(() => [])
    expect(splitProjects(batch, [valid])).toBeNull()
    expect(splitProjects(batch, [valid, []])).toBeNull()
    expect(splitProjects(batch, [valid.slice(0, 3), empty])).toBeNull()
    expect(splitProjects(batch, [[[10], [], ["mean"], ["a"], [21]], empty])).toBeNull()
  })

  it("rejects unknown projects, misplaced metrics and out-of-order timestamps", () => {
    const [batch] = batchProjects([query("a"), query("b")], config)
    const valid = [[10], [0], ["mean"], ["a"], [21]]
    const empty = valid.map(() => [])
    expect(splitProjects(batch, [[[10], [0], ["mean"], ["other"], [21]], empty])).toBeNull()
    expect(splitProjects(batch, [empty, valid])).toBeNull()
    expect(
      splitProjects(batch, [
        [
          [10, 9],
          [0, 1],
          ["mean", "mean"],
          ["a", "a"],
          [21, 20],
        ],
        empty,
      ])
    ).toBeNull()
  })

  it.each([
    { scenario: "valid", expected: [["a", "b"]] },
    { scenario: "missing column", expected: [["a", "b"], "a", "b"] },
    { scenario: "equal timestamps", expected: [["a", "b"], "a", "b"] },
  ])("executes the original reads only when necessary ($scenario)", async ({ scenario, expected }) => {
    const { requests, results, separate } = await execute(scenario)
    expect(results).toStrictEqual([separate])
    expect(requests).toStrictEqual(expected)
  })
})

function row(name: string, project: string, value: number) {
  return [[10], [value], [name], ["d"], [project]]
}

async function execute(scenario: string) {
  vi.restoreAllMocks()
  const server = new TestServerConfigurator("perfintDev", "kotlin")
  const projects = new DimensionConfigurator("project", true)
  projects.selected.value = ["a", "b"]
  const measures = new PredefinedMeasureConfigurator(shallowRef(["first", "second"]), shallowRef(false), "line", "auto", {}, null, "item")
  const projection = {
    createObservable: () => null,
    configureQuery(q: DataQuery) {
      q.addField("project")
      return true
    },
  }
  const a: DataQueryResult = [row("first", "a", 0), row("second", "a", 1)]
  const b = [row("first", "b", 2), row("second", "b", 3)]
  const combined = a.map((series, i) => series.map((column, j) => [...column, ...b[i][j]]))
  if (scenario === "missing column") combined[0].pop()
  if (scenario === "equal timestamps") {
    a[0] = a[0].map((column) => [...column, ...column])
    a[0][1][1] = 42
    combined[0] = combined[0].map((column, i) => [a[0][i][1], ...column])
  }
  const requests: unknown[] = []
  vi.stubGlobal(
    "fetch",
    vi.fn<typeof fetch>((input) => {
      const url = input instanceof Request ? input.url : input.toString()
      const [request] = JSON.parse(url.split("/api/q/")[1]) as DataQuery[]
      const project = request.filters?.find((f) => f.f === "project")?.v
      requests.push(project)
      return Promise.resolve(Response.json(Array.isArray(project) ? combined : project === "a" ? a : b))
    })
  )
  const results: DataQueryResult[] = []
  const stop = new DataQueryExecutor([server, projects, measures, projection], 0).subscribe((data) => {
    if (data) results.push(data)
  })
  try {
    await vi.waitFor(() => {
      expect(results).toHaveLength(1)
    })
    return { requests, results, separate: [...a, ...b] }
  } finally {
    stop()
  }
}
