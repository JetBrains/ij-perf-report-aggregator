import { Chart } from "../../components/charts/DashboardCharts"
import { combineLatest } from "../rxjs"
import { TimeRangeConfigurator } from "../TimeRangeConfigurator"
import { dbTypeStore } from "../../shared/dbTypes"
import { AccidentsConfigurator, IncidentTable } from "./AccidentsConfigurator"

export class AccidentsConfiguratorForDashboard extends AccidentsConfigurator {
  constructor(
    private readonly serverUrl: string,
    charts: Chart[] | null,
    timeRangeConfigurator: TimeRangeConfigurator,
    incidentTable: IncidentTable | null = null
  ) {
    super()
    this.dbType = dbTypeStore().dbType
    this.incidentTable = incidentTable
    const tests = this.getProjectAndProjectWithMetrics(charts)
    const lines = {
      projects: [...new Set(charts?.flatMap((chart) => chart.projects))],
      metrics: [...new Set(charts?.flatMap((chart) => (Array.isArray(chart.definition.measure) ? chart.definition.measure : [chart.definition.measure])))],
    }
    combineLatest([timeRangeConfigurator.createObservable()]).subscribe(([[timeRange, customRange]]) => {
      this.loadAccidents(tests, timeRange, customRange, lines)
    })
  }

  protected getAccidentUrl(): string {
    return this.serverUrl + "/api/meta/"
  }

  private getProjectAndProjectWithMetrics(charts: Chart[] | null): string[] {
    const projectsWithMetrics =
      charts?.flatMap((chart) => {
        const measures = Array.isArray(chart.definition.measure) ? chart.definition.measure : [chart.definition.measure]
        return chart.projects.flatMap((project) => {
          return measures.map((measure) => project + "/" + measure)
        })
      }) ?? []
    const projects = new Set(charts?.map((it) => it.projects).flat(Number.POSITIVE_INFINITY) as string[])
    return [...projectsWithMetrics, ...projects]
  }
}
