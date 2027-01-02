import { describe, expect, it } from "vitest"
import { DataQuery } from "../../src/components/common/dataQuery"
import { batchProjects, splitProjects } from "../../src/components/common/projectBatch"

function query(project: string, branch = "master") {
  const q = new DataQuery()
  q.db = "perfintDev"
  q.table = "kotlin"
  q.order = "t"
  q.fields = ["t", "value", "project", "tc_build_id"]
  q.addFilter({ f: "branch", v: branch })
  q.addFilter({ f: "project", v: project })
  q.addFilter({ f: "measures.name", v: ["mean", "deviation"], s: true })
  return q
}

describe("project batches with split metrics", () => {
  it("preserves split positions, repeated timestamps, zeros, build IDs and missing results", () => {
    const queries = ["b", "missing", "a"].map((name) => query(name))
    const batches = batchProjects(queries)
    expect(batches).toHaveLength(1)
    expect(batches[0].query.filters?.[1]).toStrictEqual({ f: "project", v: ["b", "missing", "a"] })
    expect(queries[1].filters?.[1].v).toBe("missing")
    expect(
      splitProjects(batches[0], [
        [
          [10, 10, 10, 20],
          [0, 2, 3, 4],
          ["a", "b", "a", "b"],
          [21, 22, 23, 24],
        ],
        [[10], [0], ["a"], [21]],
      ])
    ).toStrictEqual([
      [
        [10, 20],
        [2, 4],
        ["b", "b"],
        [22, 24],
      ],
      [[], [], [], []],
      [],
      [],
      [
        [10, 10],
        [0, 3],
        ["a", "a"],
        [21, 23],
      ],
      [[10], [0], ["a"], [21]],
    ])
    expect(splitProjects(batches[0], [[], []])).toStrictEqual([[], [], [], [], [], []])
  })

  it("never crosses other filters, metric lists, databases, or positional boundaries", () => {
    const otherDb = query("x")
    otherDb.db = "perfint"
    const otherMetric = query("x")
    otherMetric.filters = [
      { f: "project", v: "x" },
      { f: "measures.name", s: true, v: ["total", "mean"] },
    ]
    const noProject = query("x")
    noProject.fields = ["t", "value"]
    const ordered = [query("a"), query("a"), query("b", "other"), otherDb, query("a"), otherMetric, noProject, query("b")]
    const batches = batchProjects(ordered)
    expect(batches.map((b) => b.query)).toStrictEqual(ordered)
    expect(splitProjects(batches[0], [[[1]]])).toStrictEqual([[[1]]])
  })

  it("bounds the project list and rejects an unknown project", () => {
    const batches = batchProjects(Array.from({ length: 41 }, (_, i) => query(String(i))))
    expect(batches.map((b) => b.projects?.length)).toStrictEqual([20, 20, 1])
    expect(() => splitProjects(batches[0], [[[10], [5], ["other"], [21]]])).toThrow("Unexpected project")
  })
})
