import type { InfoData } from "../common/sideBar/InfoSidebar"
import type { ChartPoint } from "./incidentsApi"

/** The chart point of the sidebar: a single series of a test table with a metric, a build, a branch and a machine. */
export function chartPointOf(data: InfoData | null, db: string | undefined, table: string | undefined, chartUrl: string): ChartPoint | null {
  const metric = data?.series.length === 1 ? data.series[0].metricName : undefined
  if (data == null || db == null || table == null || metric == undefined || data.branch == undefined || data.machineName === "" || !(data.buildId > 0)) {
    return null
  }
  return {
    db,
    table,
    project: data.projectName,
    metric,
    branch: data.branch,
    machine: data.machineName,
    mode: data.mode ?? "",
    buildId: data.buildId,
    previousBuildId: data.buildIdPrevious,
    chartUrl,
  }
}
