import type { DataQueryResult } from "./DataQueryExecutor"
import type { DataQuery } from "./dataQuery"

interface Batch {
  query: DataQuery
  projects?: string[]
}

// /api/q supports a single split field. When that split is already used by
// metrics (e.g. mean + deviation), read adjacent projects together and use
// the existing tooltip column to restore the original project-major order.
export function batchProjects(queries: DataQuery[]): Batch[] {
  const batches: Batch[] = []
  let previous: string | undefined
  for (const query of queries) {
    const filters = query.filters ?? []
    const project = filters.find((filter) => filter.f === "project")
    if (
      !project ||
      typeof project.v !== "string" ||
      project.q !== undefined ||
      project.o !== undefined ||
      project.s ||
      !filters.some((filter) => filter.f === "measures.name" && filter.s) ||
      filters.some((filter) => filter.s && filter.f !== "measures.name") ||
      !query.fields.includes("project") ||
      query.order !== "t" ||
      query.aggregator ||
      query.dimensions ||
      query.flat
    ) {
      previous = undefined
      batches.push({ query })
      continue
    }

    const key = JSON.stringify({ ...query, filters: filters.map((f) => (f === project ? { f: "project" } : f)) })
    const batch = batches.at(-1)
    if (key === previous && batch?.projects && batch.projects.length < 20 && !batch.projects.includes(project.v)) {
      batch.projects.push(project.v)
      if (batch.projects.length === 2) {
        batch.query = structuredClone(query)
        batch.query.filters = filters.map((f) => (f === project ? { f: "project", v: batch.projects } : f))
      }
    } else {
      previous = key
      batches.push({ query, projects: [project.v] })
    }
  }
  return batches
}

export function splitProjects({ query, projects }: Batch, data: DataQueryResult): DataQueryResult {
  if (!projects || projects.length === 1) return data
  const column = query.fields.indexOf("project")
  const positions = new Map(projects.map((name, i) => [name, i]))
  const result = projects.map(() => data.map((series) => series.map((): (string | number)[] => [])))
  for (const [metric, series] of data.entries()) {
    for (const [row, project] of (series[column] ?? []).entries()) {
      const index = positions.get(project as string)
      if (index === undefined) throw new Error("Unexpected project in query result")
      const target = result[index][metric]
      for (let i = 0; i < series.length; i++) target[i].push(series[i][row])
    }
  }
  // A query with no matching rows at all returns [] for each split.
  return result.flatMap((group) => (group.some((series) => series[0]?.length) ? group : group.map(() => [])))
}
