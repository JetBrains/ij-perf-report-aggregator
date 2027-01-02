import { deepEqual } from "fast-equals"
import type { DataQueryResult } from "./DataQueryExecutor"
import type { DataQuery, ProjectBatchConfig } from "./dataQuery"

// Bound the size of each scan and the work a slow project can hold up.
const MAX_PROJECTS_PER_BATCH = 20
const PROJECT_FIELD = "project"

interface Batch {
  query: DataQuery
  split?: {
    originals: DataQuery[]
    projects: string[]
    metrics: string[]
    projectColumn: number
    metricColumn: number
  }
}

// /api/q supports one split field. Only combine raw rows when the server
// already splits by metric and both keys are present in the projected columns.
function candidate(query: DataQuery, config: ProjectBatchConfig) {
  const { fields, filters, ...options } = query
  if (!filters || query.aggregator || query.dimensions || query.flat || query.order !== config.time.n) return null
  if (!deepEqual(fields[0], config.time) || fields.slice(1).some((f) => typeof f !== "string" && f.sql != null)) return null

  const projectColumn = fields.indexOf(PROJECT_FIELD)
  const metricColumn = fields.findIndex((field) => deepEqual(field, config.metric))
  if (projectColumn === -1 || metricColumn === -1) return null

  const projects = filters.filter((filter) => filter.f === PROJECT_FIELD)
  const [project] = projects
  if (projects.length !== 1 || typeof project.v !== "string" || project.o != null || project.q != null || project.s) return null

  const splits = filters.filter((filter) => filter.s)
  const [split] = splits
  if (splits.length !== 1 || split.f !== `${config.metric.n}.${config.metric.subName}` || !Array.isArray(split.v)) return null
  if (split.v.length < 2 || new Set(split.v).size !== split.v.length || split.q != null || split.o != null) return null

  // Compare all other properties structurally. Filter, field and metric order
  // are significant, but the insertion order of object properties is not.
  const shape = { options, fields, filters: filters.map((f) => (f === project ? { ...f, v: undefined } : f)) }
  return { shape, project: project.v, projectColumn, metricColumn, metrics: split.v }
}

export function batchProjects(queries: DataQuery[], config?: ProjectBatchConfig): Batch[] {
  if (!config || queries.length < 2) return queries.map((query) => ({ query }))

  const batches: Batch[] = []
  const candidates = queries.map((query) => candidate(query, config))
  for (let start = 0; start < queries.length;) {
    const first = candidates[start]
    const query = queries[start]
    if (!first) {
      batches.push({ query })
      start++
      continue
    }

    const projects = [first.project]
    while (projects.length < MAX_PROJECTS_PER_BATCH) {
      const next = candidates[start + projects.length]
      if (!next || projects.includes(next.project) || !deepEqual(first.shape, next.shape)) break
      projects.push(next.project)
    }

    if (projects.length === 1) {
      batches.push({ query })
    } else {
      const combined = structuredClone(query)
      combined.filters = combined.filters?.map((f) => (f.f === PROJECT_FIELD ? { ...f, v: projects } : f))
      const { metrics, projectColumn, metricColumn } = first
      const originals = queries.slice(start, start + projects.length)
      batches.push({ query: combined, split: { originals, projects, metrics, projectColumn, metricColumn } })
    }
    start += projects.length
  }
  return batches
}

// Return null to request the original queries when the combined response cannot
// be mapped unambiguously. Never turn a missing column into an empty chart.
export function splitProjects({ query, split }: Batch, data: DataQueryResult): DataQueryResult | null {
  if (!split) return data
  const { projects, metrics, projectColumn, metricColumn } = split
  if (!Array.isArray(data) || data.length !== metrics.length) return null
  // Go allocates columns for every split on the first row. Bare [] is
  // valid only when the entire query is empty.
  if (data.every((series) => Array.isArray(series) && series.length === 0)) return projects.flatMap(() => metrics.map(() => []))
  const positions = new Map(projects.map((name, i) => [name, i]))
  const result = projects.map(() => metrics.map(() => query.fields.map((): (string | number)[] => [])))
  for (const [metric, series] of data.entries()) {
    if (!Array.isArray(series)) return null
    const keys = series[projectColumn]
    if (series.length !== query.fields.length || !Array.isArray(keys) || series.some((column) => !Array.isArray(column) || column.length !== keys.length)) return null
    for (const [row, project] of keys.entries()) {
      const index = typeof project === "string" ? positions.get(project) : undefined
      if (index === undefined || series[metricColumn][row] !== metrics[metric]) return null
      const target = result[index][metric]
      // ORDER BY time does not define the order of ties within one project.
      // Keep the original query's ordering instead of guessing a tie-breaker.
      const timestamp = series[0][row]
      const previous = target[0].at(-1)
      if (typeof timestamp !== "number" || !Number.isFinite(timestamp) || (typeof previous === "number" && timestamp <= previous)) return null
      for (let i = 0; i < series.length; i++) target[i].push(series[i][row])
    }
  }
  // Reproduce the same empty response for projects with no matching rows.
  return result.flatMap((group) => (group.some((series) => series[0].length) ? group : group.map(() => [])))
}
